package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/menu"
)

// Limit this first single-turn path to requests whose hard constraints the
// server can independently enforce. Never drop an unrecognized exclusion.
var mealRequest = regexp.MustCompile(`^(?:今天)?(早餐|早饭|中午|午餐|午饭|晚餐|晚饭)?(?:预算)?(?:([0-9]+(?:\.[0-9]{1,2})?)元(以内|以下)?)?(?:推荐|想吃|吃点|吃)?(什么|米饭|面条|面|饭)?(?:吃什么|推荐一下|推荐)?$`)

var separatedDigits = regexp.MustCompile(`[0-9.][[:space:]\p{Z},，]+[0-9.]`)
var campusTime = time.FixedZone("Asia/Shanghai", 8*3600)

type criteria struct {
	keyword string
	at      time.Time
	budget  *float64
}

func parseMeal(text string, now time.Time) (criteria, bool) {
	if separatedDigits.MatchString(text) {
		return criteria{}, false
	}
	compact := strings.Join(strings.Fields(strings.Trim(strings.TrimSpace(text), "。！？?！")), "")
	compact = strings.NewReplacer("，", "", ",", "").Replace(compact)
	m := mealRequest.FindStringSubmatch(compact)
	if compact == "" || m == nil || (m[1] == "" && m[2] == "" && m[4] == "") {
		return criteria{}, false
	}
	c := criteria{at: now}
	local := now.In(campusTime)
	if m[1] != "" {
		hour := 12
		switch m[1] {
		case "早餐", "早饭":
			hour = 8
		case "晚餐", "晚饭":
			hour = 18
		}
		c.at = time.Date(local.Year(), local.Month(), local.Day(), hour, 0, 0, 0, local.Location())
	}
	if m[2] != "" {
		v, ok := menu.ParseBudgetYuan(m[2])
		if !ok {
			return criteria{}, false
		}
		c.budget = &v
	}
	c.keyword = m[4]
	switch c.keyword {
	case "什么":
		c.keyword = ""
	case "米饭":
		c.keyword = "饭"
	case "面条":
		c.keyword = "面"
	}
	return c, true
}

type option struct {
	ID         string   `json:"variant_id"`
	Name       string   `json:"food_name"`
	Restaurant string   `json:"restaurant_name"`
	Price      *float64 `json:"price_yuan"`
}

type card struct {
	CardID       string   `json:"card_id"`
	FoodID       string   `json:"food_id"`
	VariantID    string   `json:"variant_id"`
	RestaurantID string   `json:"restaurant_id"`
	Name         string   `json:"food_name"`
	Variant      *string  `json:"variant_name"`
	Price        *float64 `json:"price_yuan"`
	Currency     string   `json:"currency"`
	Restaurant   string   `json:"restaurant_name"`
	Location     *string  `json:"location"`
	Image        *string  `json:"image_url"`
	Reason       string   `json:"reason"`
	Annotations  []string `json:"annotations"`
	SourceIDs    []string `json:"source_ids"`
}

type answer struct {
	Kind         string            `json:"kind"`
	Text         string            `json:"text"`
	Cards        []card            `json:"cards"`
	Alternatives []card            `json:"alternatives"`
	Partial      bool              `json:"partial"`
	Warnings     []string          `json:"warnings"`
	Sources      []json.RawMessage `json:"sources"`
}

func emit(in Request, name, text string) {
	if in.Emit != nil {
		in.Emit(Update{name, text})
	}
}
func (a *answer) say(in Request, text string) {
	a.Text += text
	emit(in, TextDelta, text)
}

func (a *answer) noResults(in Request, reason string) {
	a.Kind = "no_results"
	a.Warnings = append(a.Warnings, reason)
	a.say(in, reason)
}

type candidate struct {
	food    menu.Detail
	variant menu.Variant
}

func optionsFor(items []menu.Detail) ([]option, map[string]candidate) {
	options := []option{}
	byID := map[string]candidate{}
	for _, d := range items {
		// Offer one actual serving per dish, preferring the lowest known price.
		var best *menu.Variant
		for i := range d.Variants {
			v := &d.Variants[i]
			if v.ID != "" && (best == nil || v.PriceYuan != nil && (best.PriceYuan == nil || *v.PriceYuan < *best.PriceYuan)) {
				best = v
			}
		}
		if best == nil {
			continue
		}
		byID[best.ID] = candidate{d, *best}
		options = append(options, option{best.ID, d.Name, d.RestaurantName, best.PriceYuan})
		if len(options) == 36 {
			break
		}
	}
	return options, byID
}

// A selector may only return IDs obtained from the server-owned menu tool.
type selector func(context.Context, string, func() []option) ([]string, error)

func NewLocalMenu(db *sql.DB) Runner {
	return recommendation(db, time.Now, func(_ context.Context, _ string, search func() []option) ([]string, error) {
		options := search()
		ids := []string{}
		for _, o := range options[:min(len(options), recommendationTarget)] {
			ids = append(ids, o.ID)
		}
		return ids, nil
	})
}

const recommendationTarget = 3

// Validate every returned ID against the tool response from this attempt.
func (selectIDs selector) choose(ctx context.Context, in Request, preferences string, options []option, offered map[string]candidate) ([]candidate, error) {
	usedTool := false
	ids, err := selectIDs(ctx, in.Text+"\n长期口味偏好："+preferences, func() []option {
		usedTool = true
		emit(in, Progress, "已读取符合条件的菜单候选。")
		return options
	})
	if err != nil {
		return nil, err
	}
	if !usedTool || ids == nil || len(ids) > recommendationTarget {
		return nil, errors.New("invalid menu selection")
	}
	selected := make([]candidate, 0, len(ids))
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		item, ok := offered[id]
		if !ok || seen[id] {
			return nil, errors.New("selection outside offered candidates")
		}
		seen[id] = true
		selected = append(selected, item)
	}
	return selected, nil
}

func selectCurrent(ctx context.Context, in Request, read func() (menu.PersonalCandidates, error), selectIDs selector) ([]candidate, menu.CandidateStatus, error) {
	list, err := read()
	if err != nil || list.Status != menu.CandidatesReady {
		return nil, list.Status, err
	}
	options, offered := optionsFor(list.Items)
	for attempt := 0; attempt < 2 && len(options) > 0; attempt++ {
		if attempt == 1 {
			emit(in, Progress, "正在按最新候选重新选菜。")
		}
		selected, err := selectIDs.choose(ctx, in, list.PreferencesText, options, offered)
		if err != nil {
			return nil, "", err
		}
		emit(in, Progress, "正在复核所选规格、价格和当前反馈。")
		list, err = read()
		if err != nil || list.Status != menu.CandidatesReady {
			return nil, list.Status, err
		}
		options, offered = optionsFor(list.Items)
		verified := make([]candidate, 0, len(selected))
		for _, old := range selected {
			item, ok := offered[old.variant.ID]
			if ok && item.food.ID == old.food.ID {
				verified = append(verified, item)
			}
		}
		if len(verified) == min(recommendationTarget, len(options)) {
			return verified, list.Status, nil
		}
	}
	if len(options) == 0 {
		return nil, list.Status, nil
	}
	return nil, "", errors.New("menu selection incomplete after reselection")
}

func recommendation(db *sql.DB, clock func() time.Time, selectIDs selector) Runner {
	return func(ctx context.Context, in Request) (json.RawMessage, error) {
		a := answer{Cards: []card{}, Alternatives: []card{}, Warnings: []string{}, Sources: []json.RawMessage{}}
		if secondCardLocation.MatchString(strings.TrimSpace(in.Text)) {
			if err := a.locateSecondCard(ctx, db, in); err != nil {
				return nil, err
			}
			return json.Marshal(a)
		}
		c, ok := parseMeal(in.Text, clock())
		if !ok {
			a.Kind = "clarification"
			a.say(in, "当前支持单餐菜单查询，例如“午饭 15 元以内吃什么”。这条请求的条件还无法全部核对。")
			return json.Marshal(a)
		}
		read := func() (menu.PersonalCandidates, error) {
			return menu.SearchOpenForUser(ctx, db, in.UserID, c.keyword, c.at, c.budget)
		}
		emit(in, Progress, "正在按账号资料、营业时段和预算查询菜单。")
		selected, status, err := selectCurrent(ctx, in, read, selectIDs)
		if err != nil {
			return nil, err
		}
		switch status {
		case menu.ProfileRequired:
			a.Kind = "clarification"
			a.say(in, "请先填写饮食喜好和忌口，再来选餐。")
			return json.Marshal(a)
		case menu.RestrictionCheckRequired:
			a.noResults(in, "目前缺少逐菜的忌口核对依据，暂时无法推荐。")
			return json.Marshal(a)
		}
		if len(selected) == 0 {
			a.noResults(in, "这个时段没有找到符合条件的菜品。")
			return json.Marshal(a)
		}
		sources := map[string]bool{}
		for _, item := range selected {
			id := item.variant.ID
			d, v := item.food, item.variant
			reason := fmt.Sprintf("符合 %s 的已记录营业时段。", c.at.In(campusTime).Format("15:04"))
			if c.budget != nil {
				reason += fmt.Sprintf("该规格在 %.2f 元预算内。", *c.budget)
			}
			entry := card{CardID: id, FoodID: d.ID, VariantID: id, RestaurantID: d.RestaurantID, Name: d.Name, Variant: v.Name, Price: v.PriceYuan, Currency: "CNY", Restaurant: d.RestaurantName, Location: d.Location, Image: d.ImageURL, Reason: reason, Annotations: []string{}, SourceIDs: []string{}}
			localIDs := map[string]bool{}
			for _, group := range [][]json.RawMessage{d.RestaurantSources, d.FoodSources, v.Sources} {
				for _, raw := range group {
					var src struct {
						ID string `json:"source_id"`
					}
					if err := json.Unmarshal(raw, &src); err != nil {
						return nil, err
					}
					if src.ID == "" || localIDs[src.ID] {
						continue
					}
					localIDs[src.ID] = true
					entry.SourceIDs = append(entry.SourceIDs, src.ID)
					if !sources[src.ID] {
						a.Sources = append(a.Sources, raw)
						sources[src.ID] = true
					}
				}
			}
			a.Cards = append(a.Cards, entry)
		}
		a.Kind = "recommendation"
		a.Partial = len(a.Cards) < recommendationTarget
		if a.Partial {
			a.Warnings = append(a.Warnings, fmt.Sprintf("按本次查询条件、营业时段和你的账号设置，只有 %d 道菜符合条件。", len(a.Cards)))
		}
		a.say(in, fmt.Sprintf("找到 %d 道符合条件的菜。", len(a.Cards)))
		for _, card := range a.Cards {
			price := "价格未知"
			if card.Price != nil {
				price = fmt.Sprintf("%.2f 元", *card.Price)
			}
			a.say(in, fmt.Sprintf("\n%s · %s（%s）", card.Restaurant, card.Name, price))
		}
		return json.Marshal(a)
	}
}
