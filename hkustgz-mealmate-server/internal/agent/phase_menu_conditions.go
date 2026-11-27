package agent

import (
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/conversation"
)

const phaseSingleMeal = "目前可以帮一位同学选一餐。你想先给自己选什么？"

var (
	phaseOneDish     = regexp.MustCompile(`(?:挑|选|推荐)(?:一[个道份]|一道)`)
	phaseGroup       = regexp.MustCompile(`俩人|多人|各一|每人|总预算|一起吃|配一顿|(?:我们|大家)(?:一起|都)(?:想|要)?吃`)
	phaseOrder       = regexp.MustCompile(`饿|想吃|吃(?:什么|啥|点)|想来|来一[碗份]|选[餐菜]|点餐|(?:推荐|选|挑|换)(?:.{0,5})(?:吃|菜|饭|面|一道)|帮我(?:决定|选)|^随便推荐`)
	phaseFood        = regexp.MustCompile(`^(?:我(?:今天)?|想|今天|现在|这餐|这顿|就|那|请|(?:给|帮)我)*(?:想吃|想要吃|吃|想来|来|换成|改吃|改成)(?:一?[份碗盘个]|点儿?|些)?([\p{Han}]+?)?(?:就行|吧|呢|啊|了|。|！|!|？|\?)*$`)
	phaseSocial      = regexp.MustCompile(`^(?:(?:我(?:已经)?(?:有点)?饿了?|有点饿)[，,。！？!? ]*|你(?:来)?帮我(?:选|挑)(?:一个|一道|一份))$`)
	phaseBudgetCue   = regexp.MustCompile(`预算|上限|至少|不低于|起步|最低|封顶|以内|以下|之内|最多|超过|至多|少于|便宜|手头|顶多|控制在|控制到|别超|不超|太贵|[\p{Nd}零一二两三四五六七八九十][元块]|￥|¥`)
	phaseBudgetLower = regexp.MustCompile(`至少|不低于|起步|最低|[元块](?:以上|起|不够)`)
	phaseNonCeiling  = regexp.MustCompile(`不到|低于|少于|小于|左右|上下|负|[-−+~～<>＝=]`)
	phaseKeepBudget  = regexp.MustCompile(`(?:本餐|这顿|这餐|这次)?(?:预算(?:不变|照旧|还是原来的|和刚才一样|跟刚才一样)|钱还是刚才那么多)`)
	phaseClearBudget = regexp.MustCompile(`^(?:(?:我|这餐|这顿|这次|本餐)?(?:不限预算|预算不限|取消预算上限|不设预算上限))(?:吧|了)?$`)
)

func newMenuIssue(code, field, message string, expected, actual *string) toolIssue {
	issue := toolIssue{Code: code, Field: nullableString(field), Message: message}
	if expected != nil || actual != nil {
		issue.Expected, _ = json.Marshal(expected)
		issue.Actual, _ = json.Marshal(actual)
	}
	return issue
}

func nullableString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func budgetString(b *float64) *string {
	if b == nil {
		return nil
	}
	return nullableString(strconv.FormatFloat(*b, 'f', -1, 64))
}

func phaseKeyword(s string) string {
	if s == "面食" {
		return "面"
	}
	if word := foodWord(s); word != "" {
		return word
	}
	return strings.TrimSpace(s)
}

func notSingleMeal(p *conversation.ServingPlan) bool {
	return p != nil && (p.Mode == "group" || p.Mode == "combo")
}

func phaseGroupRequest(text string) bool {
	if phaseGroup.MatchString(text) {
		return true
	}
	m := diners.FindStringSubmatch(text)
	if m == nil {
		return false
	}
	n, ok := spokenYuan(m[1])
	return !ok || n != 1
}

func phaseEvidence(text string) (spokenConditions, *toolIssue, bool) {
	var f spokenConditions
	var lowerBound *float64
	mealIntent := !mealFactQuestion.MatchString(text) && (phaseOrder.MatchString(text) || phaseOneDish.MatchString(text))
	issue := func(code, field, question string) (spokenConditions, *toolIssue, bool) {
		i := newMenuIssue(code, field, question, nil, nil)
		return f, &i, true
	}
	for _, part := range speechPart.FindAllString(text, -1) {
		part = strings.TrimSpace(part)
		if part == "" || phaseSocial.MatchString(part) || dialogFillers.MatchString(part) {
			continue
		}
		if phaseClearBudget.MatchString(part) {
			f.clearBudget, mealIntent = true, true
			continue
		}
		if phaseKeepBudget.MatchString(part) {
			part = strings.TrimSpace(phaseKeepBudget.ReplaceAllString(part, ""))
			mealIntent = true
		}
		part = priceLimitPrefix.ReplaceAllString(part, "${1}${2}")
		part = exclusionPrefix.ReplaceAllString(part, "${1}${2}")
		rest, exclusions := splitSpokenExclusions(part)
		for clause := range exclusions {
			if !slices.Contains(f.exclusions, clause) {
				f.exclusions = append(f.exclusions, clause)
			}
			mealIntent = true
		}
		if strings.Contains(rest, "不要超过") {
			rest = strings.ReplaceAll(rest, "不要超过", "不超过")
		}
		if uncertainRestriction.MatchString(rest) || dietaryQualifier.MatchString(rest) {
			return issue("dietary_requirement_unclear", "exclusions", "这餐需要避开哪些食材？")
		}
		if strings.Contains(rest, "挑一个") || strings.Contains(rest, "选一个") {
			mealIntent = true
		}
		if mealFactQuestion.MatchString(rest) || deferredMeal.MatchString(rest) {
			continue
		}
		for _, slot := range mealClause.FindAllString(rest, -1) {
			m := mealName(slot)
			if f.meal != "" && f.meal != m {
				return issue("meal_conflict", "meal", "你想按哪个用餐时段查？")
			}
			f.meal, mealIntent = m, true
		}
		if phaseBudgetCue.MatchString(rest) || separatedDigits.MatchString(rest) {
			matches := dialogBudget.FindAllStringSubmatchIndex(rest, -1)
			if len(matches) == 0 || separatedDigits.MatchString(rest) {
				return issue("budget_unclear", "max_budget_yuan", "这餐最多打算花多少钱？")
			}
			previousEnd := 0
			for _, b := range matches {
				lower := phaseBudgetLower.MatchString(rest[previousEnd:b[2]])
				switch {
				case strings.HasPrefix(rest[b[1]:], "以上"), strings.HasPrefix(rest[b[1]:], "起"), strings.HasPrefix(rest[b[1]:], "不够"):
					lower = true
				}
				previousEnd = b[1]
				v, ok := spokenYuan(rest[b[2]:b[3]])
				if !ok {
					return issue("budget_unclear", "max_budget_yuan", "这餐最多打算花多少钱？")
				}
				if lower {
					if lowerBound == nil || *lowerBound < v {
						lowerBound = &v
					}
					continue
				}
				if f.budget != nil && *f.budget != v {
					return issue("budget_conflict", "max_budget_yuan", "这餐要按哪个预算上限来查？")
				}
				f.budget, mealIntent = &v, true
			}
			residue := dialogBudget.ReplaceAllString(rest, "")
			if phaseNonCeiling.MatchString(phaseBudgetLower.ReplaceAllString(residue, "")) ||
				phaseBudgetCue.MatchString(phaseBudgetLower.ReplaceAllString(residue, "")) || strings.ContainsAny(residue, "0123456789.") {
				return issue("budget_unclear", "max_budget_yuan", "这餐最多打算花多少钱？")
			}
		}
		if old, ok := verifiedSpeech(part); ok {
			if old.preference != "" {
				f.preference = old.preference
			}
			if old.keyword != "" {
				if f.keyword != "" && f.keyword != old.keyword {
					return issue("dish_unclear", "keyword", "你这餐更想吃哪一种？")
				}
				f.keyword = old.keyword
				mealIntent = true
			}
			continue
		}
		rest = strings.TrimSpace(mealClause.ReplaceAllString(dialogBudget.ReplaceAllString(rest, ""), ""))
		if food := phaseFood.FindStringSubmatch(routingText(rest)); len(food) == 2 {
			key := phaseKeyword(food[1])
			if key == "" || key == "什么" || key == "啥" || key == "东西" {
				continue
			}
			if f.keyword != "" && f.keyword != key || strings.ContainsAny(key, "或和还") {
				return issue("dish_unclear", "keyword", "你这餐更想吃哪一种？")
			}
			f.keyword, mealIntent = key, true
		}
	}
	if f.clearBudget && f.budget != nil || lowerBound != nil && f.budget != nil && *lowerBound > *f.budget {
		return issue("budget_conflict", "max_budget_yuan", "这餐要按哪个预算上限来查？")
	}
	if lowerBound != nil {
		return issue("budget_unclear", "max_budget_yuan", "你希望设一个什么样的预算上限？")
	}
	slices.Sort(f.exclusions)
	return f, nil, mealIntent
}

func (d dialogContext) bindPhaseSearch(t *mealTurn, args menuArgs) (*toolIssue, error) {
	proposed, err := args.queryCriteria(d.now, phaseKeyword)
	if err != nil {
		return nil, err
	}
	block := func(code, field, text string) (*toolIssue, error) {
		i := newMenuIssue(code, field, text, nil, nil)
		return &i, nil
	}
	if phaseGroupRequest(d.current) {
		return block("single_meal_only", "", phaseSingleMeal)
	}
	var state conversation.MealSearch
	if d.isNextBatch() {
		// Legacy binding retains the same verified filters and seen-food rules.
		if err := d.bindSearch(t, args); err != nil {
			if _, ok := err.(*menuOutcome); ok {
				return block("batch_conditions_unclear", "", confirmBatchConditions)
			}
			return nil, err
		}
		if notSingleMeal(t.plan) {
			return block("single_meal_only", "", phaseSingleMeal)
		}
		t.plan = nil
		return nil, nil
	}
	text, unknown, _ := d.remainingSpeech()
	if _, _, mixed := d.mixedMealLimits(text); mixed {
		return block("mixed_fact_and_meal", "", "你想先查这道菜的信息，还是用新条件选餐？")
	}
	if otherDay.MatchString(text) {
		return block("date_out_of_scope", "meal", "目前可以核对今天的菜单。你想查今天的哪一餐？")
	}
	f, issue, mealIntent := phaseEvidence(text)
	if issue != nil {
		return issue, nil
	}
	if !mealIntent {
		return block("meal_intent_unclear", "", "你想让我帮你按校园菜单选一餐吗？")
	}
	if len(unknown) != 0 {
		return block("unresolved_meal_condition", "", pendingQuestion(unknown).text)
	}
	state = d.merge(f, t.in.RequestID)
	if notSingleMeal(state.Plan) {
		if state.Origins["budget"] != t.in.RequestID && state.Budget != nil && !f.clearBudget {
			return block("shared_budget_not_inherited", "max_budget_yuan", "之前记录的是多人预算。这次你自己的用餐预算是多少？")
		}
		// Old group preferences are historical, not a single-person order.
		state.Plan = nil
		if f.meal == "" {
			state.Meal, state.At = "", d.now
		}
		state.Keyword, state.Preference = f.keyword, f.preference
		state.ExcludedRestaurants = nil
	}
	if referenceSpeech.MatchString(text) && d.state == nil && d.pending == nil && f.keyword == "" {
		return block("meal_reference_missing", "", "你想接着找哪一餐？")
	}
	if f.clearBudget {
		state.Budget = nil
	}
	equal := func(got, want *string) bool { return got == nil || want != nil && *got == *want }
	if args.Budget != nil {
		if state.Budget == nil || *proposed.budget != *state.Budget {
			i := newMenuIssue("budget_conflict", "max_budget_yuan", "本餐预算上限还需确认。你想按多少元来查？", budgetString(state.Budget), args.Budget)
			return &i, nil
		}
	}
	if !equal(args.Meal, nullableString(state.Meal)) {
		i := newMenuIssue("meal_conflict", "meal", "你想按哪个用餐时段查？", nullableString(state.Meal), args.Meal)
		return &i, nil
	}
	if args.Keyword != nil && phaseKeyword(*args.Keyword) != state.Keyword {
		i := newMenuIssue("keyword_conflict", "keyword", "你这餐想找哪道菜，或想吃哪一类？", nullableString(state.Keyword), args.Keyword)
		return &i, nil
	}
	if args.Preference != "" && args.Preference != state.Preference {
		return block("preference_conflict", "preference", "这餐有什么口味偏好？")
	}
	exclusions := map[string]bool{}
	for _, given := range args.Exclusions {
		if exclusions[given] || !slices.Contains(state.Exclusions, given) {
			return block("exclusions_conflict", "exclusions", "这餐要避开哪些食材？")
		}
		exclusions[given] = true
	}
	t.criteria = criteria{at: state.At, meal: state.Meal, keyword: state.Keyword, budget: state.Budget}
	t.exclusions, t.preference, t.excludedRestaurants = state.Exclusions, state.Preference, state.ExcludedRestaurants
	t.fixed = true
	return nil, nil
}

func phaseTime(at time.Time) string {
	return at.In(campusTime).Format(time.RFC3339)
}
