package agent

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/conversation"
)

var (
	factContinuation       = regexp.MustCompile(`^(?:那|好(?:的)?[，, ]*)?(?:我们)?(?:请|帮我)?(?:继续(?:查|找|看)?|找一下|查一下|看一下|找找|查查|看看)(?:吧|呢|一下)?$`)
	menuAvailabilitySuffix = regexp.MustCompile(`(?:现在)?(?:还)?(?:开着|营业|有货|有库存|有现货|没货|卖完|售罄)(?:吗|么|呢)?$`)
	specificDishPrice      = regexp.MustCompile(`^(?:请问|我想查)?(.+?)(?:现在|目前|的)?(?:多少钱|几元|几块钱?|什么价|价格是多少)(?:呢|吗)?$`)
	mealDateOnly           = regexp.MustCompile(`^(?:(?:那|还是|就|改成|改到|换成|换到)\s*)?(今天|明天|后天|明早|明晚)(?:吧|呢)?$`)
	oneMealOrder           = regexp.MustCompile(`(?:请|给我|帮我)?(?:选|挑|推荐)一(?:份|道|个)(?:吧)?$`)
)

// A refused legacy call is returned to the model as data, not as a candidate list.
type legacySearchRefusal struct {
	Status  string `json:"status"`
	Message string `json:"message"`
}

type legacyFact struct {
	Name, Question, RequestID string
	MenuOnly                  bool
}

func dishFact(text, requestID string) (legacyFact, bool) {
	q := routingText(text)
	var m []string
	for _, pattern := range []*regexp.Regexp{whereToFind, dishFirst, campusHasDish} {
		m = pattern.FindStringSubmatch(q)
		if m != nil {
			break
		}
	}
	if m == nil {
		m = specificDishPrice.FindStringSubmatch(q)
		if m == nil || !dishName.MatchString(m[1]) || strings.Contains(m[1], "的") {
			return legacyFact{}, false
		}
	}
	if ordinalFact.MatchString(q) || cardReference.MatchString(q) || cardPriceQuestion.MatchString(q) || displayedFood.MatchString(q) {
		return legacyFact{}, false
	}
	subject := strings.TrimSpace(m[1])
	name := strings.TrimSpace(menuAvailabilitySuffix.ReplaceAllString(subject, ""))
	name = strings.TrimRight(name, "吗么呢")
	if !dishName.MatchString(strings.ReplaceAll(name, "＋", "+")) || unsupportedFact.MatchString(q) ||
		budgetClause.MatchString(q) || uncertainRestriction.MatchString(q) || otherDay.MatchString(q) {
		// The form is a fact question, but its object or additional conditions
		// cannot safely be used for a plain catalog lookup.
		return legacyFact{}, true
	}
	return legacyFact{Name: name, Question: q, RequestID: requestID, MenuOnly: name != strings.TrimRight(subject, "吗么呢")}, true
}

func unfinishedFacts(history []conversation.DialogTurn) []legacyFact {
	var pending []legacyFact
	for _, turn := range history {
		if !turn.CompleteUserText {
			continue
		}
		if fact, ok := dishFact(turn.User, turn.RequestID); ok && fact.Name != "" {
			i := slices.IndexFunc(pending, func(p legacyFact) bool { return p.Name == fact.Name })
			if turn.Kind == "clarification" {
				if i < 0 {
					pending = append(pending, fact)
				}
			} else if i >= 0 && (turn.Kind == "answer" || turn.Kind == "no_results") {
				pending = slices.Delete(pending, i, i+1)
			}
		} else if turn.Kind == "recommendation" {
			pending = nil
		} else if factContinuation.MatchString(routingText(turn.User)) && len(pending) == 1 &&
			(turn.Kind == "no_results" || turn.Kind == "answer" && (turn.HasSources || strings.Contains(turn.Reply, "的菜单记录为") ||
				strings.Contains(turn.Reply, "已下架。") || strings.Contains(turn.Reply, "无法确认在售规格。"))) {
			// Legacy unsourced prose claiming an empty query does not close a
			// pending task. Only a stored catalog answer or confirmed empty does.
			pending = nil
		}
	}
	return pending
}

type legacyMealDate struct {
	at                time.Time
	meal, text, token string
	requestID         string
}

func datedMeal(text, requestID string, now time.Time, prior legacyMealDate) legacyMealDate {
	q := routingText(socialPreface.ReplaceAllString(text, ""))
	if hoursQuestion.MatchString(q) || mealFactQuestion.MatchString(q) || deferredMeal.MatchString(q) {
		return legacyMealDate{}
	}
	if m := mealDateOnly.FindStringSubmatch(q); m != nil && !prior.at.IsZero() {
		if m[1] == prior.token {
			return prior
		}
		at, ok := hoursDate(m[1], now)
		if !ok {
			return legacyMealDate{}
		}
		return legacyMealDate{at: at, meal: prior.meal, text: strings.Replace(prior.text, prior.token, m[1], 1), token: m[1], requestID: prior.requestID}
	}
	tokens := dateFact.FindAllString(q, -1)
	if len(tokens) != 1 {
		return legacyMealDate{}
	}
	mealOnly := mealClause.MatchString(q) && strings.TrimSpace(mealClause.ReplaceAllString(strings.Replace(q, tokens[0], "", 1), "")) == ""
	if !mealOnly && !strings.Contains(q, "吃") && !strings.Contains(q, "选") && !strings.Contains(q, "推荐") {
		return legacyMealDate{}
	}
	at, ok := hoursDate(q, now)
	if !ok {
		return legacyMealDate{}
	}
	meal := ""
	for _, slot := range mealClause.FindAllString(q, -1) {
		value := mealName(slot)
		if meal != "" && meal != value {
			return legacyMealDate{}
		}
		meal = value
	}
	return legacyMealDate{at: at, text: q, meal: meal, token: tokens[0], requestID: requestID}
}

type legacyIntent struct {
	fact         legacyFact
	date         legacyMealDate
	question     string
	rewriteToday string
}

func (d dialogContext) legacyIntent(requestID string) legacyIntent {
	var prior legacyMealDate
	for _, turn := range d.history {
		if turn.CompleteUserText {
			created, err := time.Parse(time.RFC3339Nano, turn.CreatedAt)
			if err == nil {
				if dated := datedMeal(turn.User, turn.RequestID, created, prior); !dated.at.IsZero() {
					if dated.at.Format(time.DateOnly) > created.In(campusTime).Format(time.DateOnly) {
						prior = dated
					} else {
						prior = legacyMealDate{}
					}
				} else if turn.Kind == "recommendation" {
					prior = legacyMealDate{}
				}
			}
		}
	}
	if dated := datedMeal(d.current, requestID, d.now, prior); !dated.at.IsZero() {
		day, today := dated.at.Format(time.DateOnly), d.now.In(campusTime).Format(time.DateOnly)
		if day > today || day == today && dated.token != "今天" && mealDateOnly.MatchString(routingText(d.current)) {
			label := map[string]string{"breakfast": "早餐", "lunch": "午饭", "dinner": "晚饭"}[dated.meal]
			return legacyIntent{date: dated, question: fmt.Sprintf("你问的是 %d月%d日%s。我可以查当前收录的菜单和餐厅的营业记录，但无法确认那天实际供应哪些菜。", dated.at.Month(), dated.at.Day(), label)}
		}
		if day == today && dated.token == "今天" && mealDateOnly.MatchString(routingText(d.current)) {
			return legacyIntent{date: dated, rewriteToday: dated.text}
		}
	}
	if fact, ok := dishFact(d.current, requestID); ok {
		if fact.Name == "" {
			return legacyIntent{question: "你想查哪道菜的菜单记录？"}
		}
		if fact.MenuOnly && openingCondition.MatchString(fact.Question) {
			return legacyIntent{question: "你还问到了营业情况。要先看哪些餐厅的菜单上有这道菜吗？"}
		}
		return legacyIntent{fact: fact}
	}
	if !factContinuation.MatchString(routingText(d.current)) {
		return legacyIntent{}
	}
	pending := unfinishedFacts(d.history)
	switch len(pending) {
	case 0:
		return legacyIntent{question: "你想查哪道菜或哪家餐厅？"}
	case 1:
		f := pending[0]
		// The user accepted a plain menu query after the stock or opening
		// limitation was explained. Never infer that stock or opening is known.
		if f.MenuOnly {
			f.Question = "学校哪家有" + f.Name + "？"
		}
		return legacyIntent{fact: f}
	default:
		names := make([]string, 0, len(pending))
		for _, f := range pending {
			names = append(names, f.Name)
		}
		return legacyIntent{question: "你想继续查" + strings.Join(names, "、") + "中的哪一道？"}
	}
}

func (d *modelTurn) resolveLegacyIntent(ctx context.Context, intent legacyIntent, selected string) (answer, error) {
	in := d.meal.in
	if intent.question != "" {
		slog.DebugContext(ctx, "mealmate.legacy_route", "request_id", in.RequestID, "selected_tool", selected, "executed_tool", "", "origin_request_id", intent.date.requestID, "status", "clarification")
		return factReply("clarification", intent.question), nil
	}
	emit(in, Progress, "正在核对校园菜单记录。")
	in.Text = intent.fact.Question
	a, err := dialogFacts(ctx, d.meal.db, in, factArgs{Kind: "dish", Name: intent.fact.Name}, d.meal.now)
	status := a.Kind
	if err != nil {
		status = "error"
	}
	slog.DebugContext(ctx, "mealmate.legacy_route", "request_id", in.RequestID, "selected_tool", selected, "executed_tool", "lookup_fact", "origin_request_id", intent.fact.RequestID, "status", status)
	return a, err
}

func (i legacyIntent) guarded() bool { return i.question != "" || i.fact.Name != "" }
