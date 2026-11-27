package agent

import (
	"context"
	"database/sql"
	"errors"
	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/conversation"
	"slices"
	"strings"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/menu"
)

type menuTool func(menuArgs) ([]option, error)
type selectionPrompt struct {
	text        string
	savedSearch bool
}

type selector func(context.Context, selectionPrompt, menuTool) ([]string, error)

// A business outcome ends selection even if the model subsequently proposes IDs.
type menuOutcome struct{ kind, text string }

func (o *menuOutcome) Error() string { return o.text }

var genericClarification = &menuOutcome{"clarification", "我还不能确认要按哪些条件查。你想先查菜单，还是让我帮你选一餐？"}

func profileOutcome(list menu.PersonalCandidates) error {
	switch list.Status {
	case menu.ProfileRequired:
		return &menuOutcome{"clarification", "请先填写饮食喜好和忌口，再来选餐。"}
	case menu.RestrictionCheckRequired:
		return &menuOutcome{"no_results", "目前缺少逐菜的忌口核对依据，暂时无法推荐。"}
	}
	return nil
}

// All state is scoped to one accepted turn. Each attempt can only select
// from its own last successful tool response.
type mealTurn struct {
	preference          string
	resumed             bool
	db                  *sql.DB
	in                  Request
	now                 time.Time
	plan                *conversation.ServingPlan
	dialogue            bool
	closed              []menu.Detail
	fixed               bool
	bound               bool
	criteria            criteria
	nextBatch           bool
	excludedRestaurants []string
	preferredDish       string
	allowRelated        bool
	related             bool
	seen                map[string]bool
	exclusions          []string
}

// Match positive menu labels only. These labels never establish dietary safety.
func lacksMeatLabel(d menu.Detail) bool {
	for _, marker := range []string{"素肉", "仿肉", "无肉", "植物肉", "肉桂", "肉松味", "果肉"} {
		if strings.Contains(d.Name, marker) {
			return true
		}
	}
	for _, marker := range []string{"肉", "鸡腿", "鸡排", "鸡丁", "鸡块", "肥牛", "排骨", "猪排", "鸭腿"} {
		if strings.Contains(d.Name, marker) {
			return false
		}
	}
	return true
}

func (t *mealTurn) read(ctx context.Context) (menu.PersonalCandidates, error) {
	t.closed = nil
	if len(t.exclusions) > 0 {
		return menu.PersonalCandidates{}, &menuOutcome{"no_results", "本轮要求“" + strings.Join(t.exclusions, "、") + "”，目前缺少逐菜核对依据。"}
	}
	search := menu.SearchOpenForUser
	if t.dialogue {
		search = menu.SearchForDialogue
	}
	keyword := t.criteria.keyword
	if t.allowRelated && keyword == "牛肉面" {
		keyword = "面"
	}
	list, err := search(ctx, t.db, t.in.UserID, keyword, t.criteria.at, t.criteria.budget)
	if err == nil {
		err = profileOutcome(list)
	}
	if err == nil && t.preference == "肉" {
		list.Items = slices.DeleteFunc(list.Items, lacksMeatLabel)
		list.Closed = slices.DeleteFunc(list.Closed, lacksMeatLabel)
	}
	if err == nil && len(t.seen) > 0 {
		list.Items = slices.DeleteFunc(list.Items, func(d menu.Detail) bool { return t.seen[d.ID] })
	}
	if err == nil && len(t.excludedRestaurants) > 0 {
		list.Items = slices.DeleteFunc(list.Items, func(d menu.Detail) bool { return slices.Contains(t.excludedRestaurants, d.RestaurantID) })
		if t.preferredDish != "" {
			exact := make([]menu.Detail, 0)
			for _, d := range list.Items {
				if d.Name == t.preferredDish || (t.preferredDish == t.criteria.keyword && strings.Contains(d.Name, t.preferredDish)) {
					exact = append(exact, d)
				}
			}
			t.related = len(exact) == 0 && len(list.Items) > 0
			if len(exact) > 0 {
				list.Items = exact
			}
		}
	}
	if err == nil && t.dialogue && !t.nextBatch && t.criteria.meal == "" {
		t.closed = list.Closed
	}
	return list, err
}

func (t *mealTurn) query(ctx context.Context, args menuArgs) (menu.PersonalCandidates, error) {
	c, err := args.criteria(t.now)
	if err != nil {
		return menu.PersonalCandidates{}, err
	}
	if t.fixed {
		if !args.matchesFixed(t.criteria) {
			return menu.PersonalCandidates{}, genericClarification
		}
	} else {
		if !args.matchesSpeech(t.in.Text, c) {
			// Quote the user's wording, never a diagnosis or a model-generated food.
			for _, part := range speechPart.FindAllString(t.in.Text, -1) {
				if !strings.Contains(part, "过敏") {
					continue
				}
				_, clause := spokenExclusion(part)
				if clause == "" || !slices.Contains(args.Exclusions, clause) || allergyQuestion.MatchString(t.in.Text) {
					return menu.PersonalCandidates{}, &menuOutcome{"clarification", "你提到“" + strings.TrimSpace(part) + "”。这餐需要排除哪些食材？"}
				}
			}
			return menu.PersonalCandidates{}, genericClarification
		}
		if t.bound && !args.matchesFixed(t.criteria) {
			return menu.PersonalCandidates{}, genericClarification
		}
		if !t.bound {
			t.in.MealSearchChange.Set(nil)
			t.criteria = c
			t.bound = true
			t.exclusions = args.Exclusions
		}
	}
	return t.read(ctx)
}

func (t *mealTurn) selectCurrent(ctx context.Context, pick selector) ([]candidate, error) {
	var list menu.PersonalCandidates
	var err error
	if t.fixed {
		list, err = t.read(ctx)
	} else {
		list, err = menu.ReadCandidateProfile(ctx, t.db, t.in.UserID)
		if err == nil {
			err = profileOutcome(list)
		}
	}
	if err != nil {
		return nil, err
	}
	if t.fixed && len(list.Items) == 0 {
		return nil, nil
	}
	prompt := t.in.Text
	if t.nextBatch {
		prompt = "请从这次找餐剩余的候选中选菜。"
	}
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 {
			if err := t.in.Budget.reserve(ctx, budgetReselect); err != nil {
				return nil, err
			}
			emit(t.in, Progress, "正在按最新候选重新选菜。")
		}
		var offered map[string]candidate
		var toolErr error
		ids, err := pick(ctx, selectionPrompt{text: prompt + "\n长期口味偏好：" + list.PreferencesText, savedSearch: t.nextBatch}, func(args menuArgs) ([]option, error) {
			if toolErr != nil {
				return nil, toolErr
			}
			if toolErr = t.in.Budget.reserve(ctx, budgetTool); toolErr != nil {
				return nil, toolErr
			}
			var current menu.PersonalCandidates
			current, toolErr = t.query(ctx, args)
			if toolErr != nil {
				return nil, toolErr
			}
			var options []option
			options, offered = optionsFor(current.Items)
			emit(t.in, Progress, "已读取符合条件的菜单候选。")
			if len(options) == 0 {
				toolErr = &menuOutcome{"no_results", t.emptyMessage()}
				return nil, toolErr
			}
			return options, nil
		})
		if toolErr != nil {
			return nil, toolErr
		}
		if err != nil {
			return nil, err
		}
		selected, retry, err := t.verifySelection(ctx, offered, ids)
		if err != nil || !retry {
			return selected, err
		}
	}
	return nil, errors.New("menu selection incomplete after reselection")
}

func (t *mealTurn) recommendationLimit() int {
	if t.dialogue && oneMealOrder.MatchString(routingText(t.in.Text)) {
		return 1
	}
	return recommendationTarget
}

func (t *mealTurn) verifySelection(ctx context.Context, offered map[string]candidate, ids []string) ([]candidate, bool, error) {
	if offered == nil || ids == nil || len(ids) > recommendationTarget {
		return nil, false, errors.New("invalid menu selection")
	}
	emit(t.in, Progress, "正在复核所选规格、价格和当前反馈。")
	list, err := t.read(ctx)
	if err != nil {
		return nil, false, err
	}
	_, live := optionsFor(list.Items)
	selected := make([]candidate, 0, len(ids))
	for _, id := range ids {
		original, ok := offered[id]
		if !ok {
			return nil, false, errors.New("duplicate or unoffered selection")
		}
		delete(offered, id)
		if item, ok := live[id]; ok && item.food.ID == original.food.ID {
			selected = append(selected, item)
		}
	}
	target := t.recommendationLimit()
	// A single serving uses the first still-valid item in model order.
	// The loop above verifies every proposed ID before taking that prefix.
	selected = selected[:min(target, len(selected))]
	if len(selected) == min(target, len(live)) {
		return selected, false, nil
	}
	return nil, true, nil
}
