package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/conversation"
	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/menu"
)

type dialogContext struct {
	resumed                 bool
	legacyNewMeal           bool
	legacySearchText        string
	current                 string
	now                     time.Time
	history                 []conversation.DialogTurn
	state                   *conversation.MealSearch
	pending                 *conversation.PendingMeal
	profile                 menu.PersonalCandidates
	cards                   []card
	cardMessageID           string
	expired, expiredPending bool
}

func loadDialogContext(ctx context.Context, db *sql.DB, in Request, now time.Time) (dialogContext, error) {
	d := dialogContext{current: in.Text, now: now}
	var err error
	d.profile, err = menu.ReadCandidateProfile(ctx, db, in.UserID)
	if err != nil {
		return d, err
	}
	d.history, err = conversation.RecentDialog(ctx, db, in.UserID, in.ConversationID, 6)
	if err != nil {
		return d, err
	}
	d.state, err = conversation.ReadMealSearch(ctx, db, in.UserID, in.ConversationID)
	if err != nil {
		return d, err
	}
	d.pending, err = conversation.ReadPendingMeal(ctx, db, in.UserID, in.ConversationID)
	if err != nil {
		return d, err
	}
	date := now.In(campusTime).Format(time.DateOnly)
	if d.state != nil && d.state.At.In(campusTime).Format(time.DateOnly) != date {
		d.state = nil
		d.expired = true
	}
	if d.pending != nil && d.pending.Conditions.At.In(campusTime).Format(time.DateOnly) != date {
		d.pending = nil
		d.expiredPending = true
	}
	messageID, raw, err := conversation.LatestRecommendationSource(ctx, db, in.UserID, in.ConversationID)
	if err != nil {
		return d, err
	}
	if raw != nil {
		var a struct {
			Cards []card `json:"cards"`
		}
		if err := json.Unmarshal(raw, &a); err != nil {
			return d, err
		}
		d.cards = a.Cards
		d.cardMessageID = messageID
	}
	return d, nil
}

func clipped(s string, limit int) string {
	r := []rune(s)
	if len(r) <= limit {
		return s
	}
	return string(r[:limit]) + "…"
}

// Only bounded display fields are included; the full snapshots and user input
// remain available for tool reads and checks even when prompt history is trimmed.
func (d dialogContext) prompt() string {
	type cardRef struct {
		Name       string `json:"dish"`
		Restaurant string `json:"restaurant"`
	}
	refs := make([]cardRef, 0, min(len(d.cards), recommendationTarget))
	for _, c := range d.cards[:min(len(d.cards), recommendationTarget)] {
		refs = append(refs, cardRef{clipped(c.Name, 100), clipped(c.Restaurant, 100)})
	}
	data := map[string]any{
		"campus_time":                   d.now.In(campusTime).Format(time.RFC3339),
		"recent_cards_in_display_order": refs,
		"preferences":                   clipped(d.profile.PreferencesText, 500), "dietary_restrictions": clipped(d.profile.RestrictionsText, 500),
		"current_user_text": clipped(d.current, 4000),
	}
	if d.state != nil {
		data["confirmed_meal"] = promptConditions(*d.state)
	}
	if d.pending != nil {
		data["pending_meal"] = map[string]any{"conditions": promptConditions(d.pending.Conditions), "question": clipped(d.pending.Question, 400), "unresolved": clipped(d.pending.Unresolved, 200), "request_id": d.pending.RequestID}
	}
	raw, _ := json.Marshal(data)
	return string(raw)
}

func promptConditions(state conversation.MealSearch) map[string]any {
	// Source IDs for ordinary fields fit in the prompt. Exclusion origins can be
	// recovered from storage; very long ingredient lists stay out of the model window.
	origins := map[string]string{}
	for _, key := range []string{"meal", "keyword", "budget", "preference"} {
		if id := state.Origins[key]; id != "" {
			origins[key] = id
		}
	}
	return map[string]any{"at": state.At, "meal": state.Meal, "keyword": state.Keyword, "preference": state.Preference, "max_budget_yuan": state.Budget, "exclusions": clipped(strings.Join(state.Exclusions, "、"), 500), "source_requests": origins}
}

var (
	nextBatchSpeech = regexp.MustCompile(`^(?:那|请|麻烦)?(?:给我|帮我)?(?:再)?(?:换一?批|换一?组|换几个|推荐一批别的|推荐点别的)(?:菜|推荐)?(?:吧|呢|可以吗)?$`)
	// Consumed only after verified conditions have been removed. Residual words
	// such as negation, a second food or an unverified date invalidate the search.
	dialogFillers        = regexp.MustCompile(`^(?:[\s，,。！!?？、；;]|突然|了|算了|那顿|就好|改吃|预算照旧|今天|不知道吃什么|不知道吃啥|有点儿?|现在|这会儿|这顿|这餐|想要|想|要吃|吃点|吃|来|一顿|一碗|碗|一份|份|点儿?|些|东西|什么|给我|帮我|请问|请|我|推荐一下|推荐|一下|就行|就|有没有|有吗|吗|呢|吧|的|可以|能|那|换成|改成|改为|改到|换到|还是|钱还是刚才那么多|预算和刚才一样|预算不变|其他不变|预算还是原来的)*$`)
	dialogBudget         = regexp.MustCompile(`(?:控制在|不要超过)?` + budgetClause.String() + `(?:封顶)?`)
	dialogFood           = regexp.MustCompile(`牛肉面|烧烤|米饭|面食|面条|面|饭`)
	referenceSpeech      = regexp.MustCompile(`刚才|还是|照旧|不变|换成|改成|改到|改为|再贵|再便宜`)
	unclearPrice         = regexp.MustCompile(`(?:再)?(?:贵|便宜)(?:一?点|些)|贵一点也行`)
	otherDay             = regexp.MustCompile(`明[天早晚]|后天|昨天|昨晚|下周|下星期|周末|周[一二三四五六日天]|星期[一二三四五六日天]|[0-9]+月[0-9]+[号日]`)
	deferredMeal         = regexp.MustCompile(`再说|先不(?:管|谈|说|考虑|决定)|以后再|改天再|暂时不(?:管|谈|说|考虑|决定)`)
	mealFactQuestion     = regexp.MustCompile(`多少钱|什么价|售价|价格|规格|在哪|哪里|哪儿|有货|库存|卖完|营业|开门|关门|打烊`)
	futureOrder          = regexp.MustCompile(`^(?:我(?:想|准备|打算)?)?(?:(?:早餐|早饭|午饭|午餐|晚饭|晚餐)(?:我)?(?:想)?(?:留到|改到)?)?(?:明天|后天|明早|明晚)(?:我)?(?:早上|早餐|早饭|中午|午餐|午饭|晚上|晚饭|晚餐)?(?:我)?(?:还是|准备|打算|想要|想|要)?(?:吃|来[一]?[份碗盘杯])`)
	uncertainRestriction = regexp.MustCompile(`过敏|忌口|不吃|不放|不加|别放|别加|不要|不能吃|不含|避开`)
)

func (d dialogContext) isNextBatch() bool {
	return d.resumed || nextBatchSpeech.MatchString(routingText(d.current)) || d.switchStore()
}

func (d dialogContext) explicitNewMeal() bool {
	if d.legacyNewMeal {
		return true
	}
	s := routingText(d.current)
	if deferredMeal.MatchString(s) || mealFactQuestion.MatchString(s) {
		return false
	}
	if futureOrder.MatchString(s) || isDatedMealRequest(s, d.now) {
		return true
	}
	if referenceSpeech.MatchString(s) {
		return false
	}
	// A different stated meal starts fresh even if other wording still needs
	// clarification. A question about a named venue is not a new meal request.
	if d.state != nil {
		if span := mealClause.FindString(s); span != "" && mealName(span) != d.state.Meal && (orderStart.MatchString(s) || startsMealOrder(strings.TrimPrefix(s, "今天"))) {
			return true
		}
	}
	return false
}

type spokenConditions struct {
	clearBudget               bool
	plan                      *conversation.ServingPlan
	meal, keyword, preference string
	budget                    *float64
	exclusions                []string
}

// Normalize only the framing of a stated ceiling or exclusion; keep the
// actual amount and complete exclusion verb/object as evidence.
var priceLimitPrefix = regexp.MustCompile(`^((?:我|这餐|这顿|本餐|这次)*)(?:的)?价格(不超过|最多|不多于|不能超过|别超过)`)
var exclusionPrefix = regexp.MustCompile(`^((?:我|这餐|这顿|本餐|这次)*)先(` + exclusionVerb + `)`)

var openOrderFrame = regexp.MustCompile(`^(?:帮我|给我|求|来点|点|一些|的|有没有|有啥|有什么|推荐|建议|灵感|拿个主意|安排|一下|吧|呢|啊|[？?。！! ])+$`)

var (
	mealSuggestion = regexp.MustCompile(`(?:(?:不知道)?吃(?:点|些)?(?:啥|什么)|有(?:啥|什么)(?:吃的|好吃的))(?:比较好|合适|好|呢)?`)
	meatOrder      = regexp.MustCompile(`(?:想吃|来|吃)(?:点儿?|些|份)?肉(?:类)?`)
	staplePairing  = regexp.MustCompile(`(?:搭配|配)(米饭|面条|面食)`)
)

func verifiedSpeech(text string) (spokenConditions, bool) {
	var f spokenConditions
	if separatedDigits.MatchString(text) || allergyQuestion.MatchString(text) {
		return f, false
	}
	text = speechPart.ReplaceAllStringFunc(text, func(part string) string {
		part = priceLimitPrefix.ReplaceAllString(strings.TrimSpace(part), "${1}${2}")
		return exclusionPrefix.ReplaceAllString(part, "${1}${2}")
	})
	rest, exclusions := splitSpokenExclusions(text)
	for s := range exclusions {
		f.exclusions = append(f.exclusions, s)
	}
	slices.Sort(f.exclusions)
	rest, f.plan = parseServingPlan(rest)
	rest = strings.Join(strings.Fields(rest), "")
	consume := func(re *regexp.Regexp) string {
		span := re.FindStringIndex(rest)
		if span == nil {
			return ""
		}
		word := rest[span[0]:span[1]]
		rest = rest[:span[0]] + " " + rest[span[1]:]
		return word
	}
	// A user can state the same meal twice in one request. Retain one
	// normalized value, but require clarification for competing meal slots.
	for _, span := range mealClause.FindAllString(rest, -1) {
		meal := mealName(span)
		if f.meal != "" && f.meal != meal {
			return f, false
		}
		f.meal = meal
	}
	rest = mealClause.ReplaceAllString(rest, " ")
	suggestion := consume(mealSuggestion) != ""
	if consume(meatOrder) != "" {
		f.preference = "肉"
	}
	rest = staplePairing.ReplaceAllString(rest, "$1")
	if b := consume(dialogBudget); b != "" {
		v, ok := spokenYuan(dialogBudget.FindStringSubmatch(b)[1])
		if !ok {
			return f, false
		}
		f.budget = &v
	}
	if word := consume(dialogFood); word != "" {
		if word == "面食" {
			word = "面"
		}
		f.keyword = foodWord(word)
	}
	any := suggestion || f.preference != "" || f.plan != nil || f.meal != "" || f.keyword != "" || f.budget != nil || len(f.exclusions) > 0 || strings.Contains(text, "推荐") || strings.Contains(text, "吃什么")
	return f, any && dialogFillers.MatchString(rest)
}

// Copy condition values before applying new speech. Completed state and its
// provenance must remain immutable across tool attempts and failed turns.
func (d dialogContext) base() conversation.MealSearch {
	var s conversation.MealSearch
	if !d.explicitNewMeal() {
		if d.pending != nil {
			s = d.pending.Conditions
		} else if d.state != nil {
			s = *d.state
		}
	}
	s.Seen = nil
	s.Exclusions = slices.Clone(s.Exclusions)
	s.Origins = maps.Clone(s.Origins)
	if s.Origins == nil {
		s.Origins = map[string]string{}
	}
	if s.Meal == "" || s.At.IsZero() {
		s.At = d.now
	}
	return s
}

func (d dialogContext) merge(f spokenConditions, requestID string) conversation.MealSearch {
	s := d.base()
	if f.plan != nil {
		s.Plan = f.plan
	}
	if f.meal != "" {
		day := d.now.In(campusTime)
		s.Meal = f.meal
		s.At = time.Date(day.Year(), day.Month(), day.Day(), mealHours[f.meal], 0, 0, 0, campusTime)
		s.Origins["meal"] = requestID
	}
	if f.budget != nil {
		s.Budget = f.budget
		s.Origins["budget"] = requestID
	}
	if f.preference != "" {
		s.Preference = f.preference
		s.Origins["preference"] = requestID
	}
	if f.keyword != "" {
		s.Keyword = f.keyword
		s.Origins["keyword"] = requestID
	}
	for _, clause := range f.exclusions {
		if !slices.Contains(s.Exclusions, clause) {
			s.Exclusions = append(s.Exclusions, clause)
			s.Origins["exclusion:"+clause] = requestID
		}
	}
	return s
}

func restrictionQuestion(text string) *menuOutcome {
	for _, part := range speechPart.FindAllString(text, -1) {
		if strings.Contains(part, "过敏") {
			return &menuOutcome{"clarification", "你提到“" + strings.TrimSpace(part) + "”。这餐需要排除哪些食材？"}
		}
	}
	return genericClarification
}

func (d dialogContext) pendingChangesMeal() bool {
	if d.pending == nil {
		return false
	}
	p, s := d.pending.Conditions, d.state
	if d.pending.Unresolved != "" || s == nil || p.Meal != s.Meal || p.Keyword != s.Keyword || p.Preference != s.Preference || !slices.Equal(p.Exclusions, s.Exclusions) {
		return true
	}
	if p.Budget == nil || s.Budget == nil {
		return p.Budget != s.Budget
	}
	return *p.Budget != *s.Budget
}

// A clarification can supply independently checkable clauses and an unknown
// condition in the same message. Preserve the whole unknown clause (including
// question marks) rather than treating a partially recognized token as fact.
var conditionSeparator = regexp.MustCompile(`[，,；;\n]`)

// Keep question marks attached to their own clause. A price mentioned in a
// question about a card is not evidence of a new spending limit.
var factAndMealClauses = regexp.MustCompile(`[^，,。！？!?；;\r\n]+[？?]?`)
var mealLimitCue = regexp.MustCompile(`(?:^我?|这餐|这顿|本餐|这次)(?:预算|最多|别超过|不超过|少于|至多|少油|少盐|不吃|不放|不加|别放|别加|不要|不能吃|忌口|避开|对.+过敏)`)

var spendingLimit = regexp.MustCompile(`预算|不超过|不能超过|别超过|不多于|上限|最多|封顶`)

func (d dialogContext) mixedMealLimits(text string) (spokenConditions, []string, bool) {
	var clauses, ambiguous []string
	var hasFact, hasLimit bool
	for _, part := range factAndMealClauses.FindAllString(text, -1) {
		part = strings.TrimSpace(part)
		question := strings.HasSuffix(part, "?") || strings.HasSuffix(part, "？") || strings.HasSuffix(part, "吗")
		// A price ceiling can contain the noun “价格” without asking for a price.
		// Keep subsequent factual questions in the same clause visible.
		factText := priceLimitPrefix.ReplaceAllString(part, "${1}${2}")
		// Keep a named-card question separate from an adjacent restriction.
		// A declaration such as “不吃土豆饭” is still a meal condition.
		namedQuestion := d.namesCard(part) && (question || strings.HasSuffix(part, "呢"))
		if asksAboutEating.MatchString(part) || namedQuestion || displayedFood.MatchString(part) || mealFactQuestion.MatchString(factText) || factComparison.MatchString(part) || hoursQuestion.MatchString(routingText(part)) || strings.Contains(part, "几块") || strings.Contains(part, "几元") {
			hasFact = true
			// When the two intents share a clause, keep the user's words for
			// clarification instead of guessing where the constraint ends.
			if mealLimitCue.MatchString(part) || spendingLimit.MatchString(part) || uncertainRestriction.MatchString(part) ||
				!question && budgetClause.MatchString(part) {
				ambiguous = append(ambiguous, part)
			}
			continue
		}
		if otherDay.MatchString(part) || deferredMeal.MatchString(part) {
			continue
		}
		if uncertainRestriction.MatchString(part) || mealLimitCue.MatchString(part) || budgetClause.MatchString(part) && !question {
			hasLimit = true
			if question {
				ambiguous = append(ambiguous, part)
				continue
			}
		}
		if question {
			continue
		}
		clauses = append(clauses, part)
	}
	if !hasFact || (!hasLimit && len(ambiguous) == 0) {
		return spokenConditions{}, nil, false
	}
	f, unresolved := partialSpeech(strings.Join(clauses, "，"))
	return f, append(unresolved, ambiguous...), true
}

// A pending row is only changed by evidence in the user's own clauses.
var dietaryQualifier = regexp.MustCompile(`少[油盐糖辣]|[低高无][油盐糖脂嘌乳麸]|清真|素食|清淡|油腻|口味|食材|配料|排除|避开|不耐受|只吃|仅限|必须|禁食|[大小]份|减脂`)

// Unknown conversational wording is not itself a constraint. Preserve
// uncertainty about quantities, dietary limits and explicitly framed demands.
func possibleLimit(part string) bool {
	return spendingLimit.MatchString(part) || budgetClause.MatchString(part) ||
		uncertainRestriction.MatchString(part) || dietaryQualifier.MatchString(part) ||
		separatedDigits.MatchString(part) || strings.ContainsAny(part, "不别忌限禁免避勿钱元块")
}

func partialSpeech(text string) (spokenConditions, []string) {
	if separatedDigits.MatchString(text) {
		return spokenConditions{}, []string{text}
	}
	var verified, unknown []string
	for _, part := range conditionSeparator.Split(text, -1) {
		part = strings.TrimSpace(part)
		if part == "" || dialogFillers.MatchString(part) {
			continue
		}
		if _, ok := verifiedSpeech(part); ok {
			verified = append(verified, part)
		} else if possibleLimit(part) {
			unknown = append(unknown, part)
		} else if spans := mealClause.FindAllString(part, -1); len(spans) == 1 && !otherDay.MatchString(part) && !mealFactQuestion.MatchString(part) {
			verified = append(verified, spans[0])
		}
	}
	if len(verified) > 0 {
		if f, ok := verifiedSpeech(strings.Join(verified, "，")); ok {
			return f, unknown
		}
	}
	if len(verified) == 0 {
		return spokenConditions{}, unknown
	}
	// Conflicting conditions (or an entirely unknown utterance) remain a unit.
	return spokenConditions{}, []string{text}
}

func (d dialogContext) unresolved() []string {
	if d.pending == nil || d.explicitNewMeal() || d.pending.Unresolved == "" {
		return nil
	}
	return strings.Split(d.pending.Unresolved, "\n")
}

// Only an explicit, whole-clause withdrawal can remove an unresolved request.
// Acknowledging one ingredient does not cancel any other pending condition.
// Only discard a complete, standalone social preface. A date or restriction
// attached to the order must remain available to validation.
var socialPreface = regexp.MustCompile(`^(?:我)?(?:今天|明天)?(?:有(?:一?[个场])?)?面试[，,。]\s*`)

func (d dialogContext) remainingSpeech() (string, []string, bool) {
	if d.legacySearchText != "" {
		return d.legacySearchText, nil, false
	}
	unknown := d.unresolved()
	if len(unknown) == 0 {
		return socialPreface.ReplaceAllString(d.current, ""), nil, false
	}
	var rest []string
	withdrew := false
	for _, part := range conditionSeparator.Split(d.current, -1) {
		key, ok := strings.CutPrefix(strings.TrimPrefix(strings.TrimSpace(part), "这餐"), "不用考虑")
		if ok {
			key = strings.Trim(strings.TrimSuffix(key, "。"), " 「」“”")
			i := slices.IndexFunc(unknown, func(old string) bool { return key != "" && key == strings.TrimRight(old, " 。") })
			if i >= 0 {
				unknown = slices.Delete(unknown, i, i+1)
				withdrew = true
				continue
			}
		}
		rest = append(rest, part)
	}
	if !withdrew {
		return d.current, unknown, false
	}
	return strings.Join(rest, "，"), unknown, true
}

func pendingQuestion(unknown []string) *menuOutcome {
	text := strings.Join(unknown, "、")
	if len(unknown) == 1 && strings.Contains(text, "过敏") {
		return restrictionQuestion(text)
	}
	return &menuOutcome{"clarification", "这餐还有“" + clipped(text, 300) + "”需要核对。哪些是必须满足的？如果某项可以放宽，可以说“不用考虑”并写出那一项。"}
}

const confirmBatchConditions = "本餐条件还需要确认。请告诉我要按哪些条件继续选餐。"

func (d dialogContext) bindSearch(t *mealTurn, args menuArgs) error {
	if _, err := args.criteria(d.now); err != nil {
		return err
	}
	if d.isNextBatch() {
		if d.state == nil || d.pendingChangesMeal() {
			return &menuOutcome{"clarification", confirmBatchConditions}
		}
		s := d.state
		t.excludedRestaurants = slices.Clone(s.ExcludedRestaurants)
		if d.switchStore() {
			if modifier, _ := d.switchConditions(); modifier != "" {
				f, ok := verifiedSpeech(modifier)
				if !ok || f.meal != "" || f.keyword != "" {
					return restrictionQuestion(modifier)
				}
				merged := d.merge(f, t.in.RequestID)
				s = &merged
			}
			t.allowRelated = true
			t.preferredDish = d.state.FocusDish
			if t.preferredDish == "" && s.Keyword == "牛肉面" {
				t.preferredDish = s.Keyword
			}
			for _, r := range d.switchAway() {
				if !slices.Contains(t.excludedRestaurants, r) {
					t.excludedRestaurants = append(t.excludedRestaurants, r)
				}
			}
			if len(t.excludedRestaurants) == 0 {
				return genericClarification
			}
		}
		t.preference = s.Preference
		t.plan = s.Plan
		t.criteria = criteria{at: s.At, meal: s.Meal, keyword: s.Keyword, budget: s.Budget}
		t.fixed, t.nextBatch = true, true
		t.seen, t.exclusions = maps.Clone(d.state.Seen), slices.Clone(s.Exclusions)
		return nil
	}
	text, unknown, withdrew := d.remainingSpeech()
	if _, _, mixed := d.mixedMealLimits(text); mixed {
		return genericClarification
	}
	if otherDay.MatchString(text) {
		return &menuOutcome{"clarification", "目前不能确认其他日期实际供应哪些菜。可以查当前收录的菜单或餐厅记录的营业时段。"}
	}
	if unclearPrice.MatchString(text) && !budgetClause.MatchString(text) {
		return &menuOutcome{"clarification", "这餐的新预算上限是多少元？"}
	}
	f, ok := verifiedSpeech(oneMealOrder.ReplaceAllString(routingText(text), ""))
	if !ok && !(withdrew && text == "") {
		// The tool proposes a meal; verify that field independently when the
		// remaining clause is an open recommendation request.
		var orderParts []string
		for _, part := range conditionSeparator.Split(text, -1) {
			if _, valid := verifiedSpeech(part); valid {
				orderParts = append(orderParts, part)
				continue
			}
			spans := mealClause.FindAllString(part, -1)
			if len(spans) != 1 || args.Meal == nil || mealName(spans[0]) != *args.Meal || possibleLimit(part) || !openOrderFrame.MatchString(mealClause.ReplaceAllString(strings.TrimSpace(part), "")) {
				return restrictionQuestion(text)
			}
			orderParts = append(orderParts, spans[0])
		}
		f, ok = verifiedSpeech(strings.Join(orderParts, "，"))
		if !ok {
			return restrictionQuestion(text)
		}
	}
	if d.state == nil && d.pending == nil && referenceSpeech.MatchString(text) {
		return &menuOutcome{"clarification", "请告诉我这餐想吃什么，以及时段和需要沿用的条件。"}
	}
	if len(unknown) > 0 {
		return pendingQuestion(unknown)
	}
	s := d.merge(f, t.in.RequestID)
	c := criteria{at: s.At, meal: s.Meal, keyword: s.Keyword, budget: s.Budget}
	// A model may repeat saved fields or propose only the delta. Every supplied
	// field must match the independently reconstructed effective condition.
	// The canonical single-turn grammar historically permits an empty tool call.
	// In ordinary speech the model must acknowledge the user's explicit ceiling.
	if f.budget != nil && args.Budget == nil {
		if _, canonical := parseMeal(text, d.now); !canonical {
			return genericClarification
		}
	}
	if args.Preference != "" && args.Preference != s.Preference {
		return restrictionQuestion(text)
	}
	proposed := args
	proposed.Exclusions = nil
	if !proposed.matchesFixed(c) {
		return restrictionQuestion(text)
	}
	for _, required := range f.exclusions {
		if !slices.Contains(args.Exclusions, required) {
			return restrictionQuestion(text)
		}
	}
	seen := map[string]bool{}
	for _, given := range args.Exclusions {
		if seen[given] || !slices.Contains(s.Exclusions, given) {
			return restrictionQuestion(text)
		}
		seen[given] = true
	}
	if s.Meal == "" && withdrew && text == "" {
		return &menuOutcome{"clarification", "想找哪一餐的" + s.Keyword + "？"}
	}
	t.fixed = true
	t.preference = s.Preference
	t.plan = s.Plan
	t.excludedRestaurants = s.ExcludedRestaurants
	t.criteria, t.exclusions = c, s.Exclusions
	return nil
}

// finish stages only mutations justified by the observed result. The caller
// publishes them alongside the assistant message in the existing transaction.
func (d dialogContext) finish(t *mealTurn, kind string) {
	m := t.in.MealSearchChange
	if m == nil {
		return
	}
	speech, unknown, withdrew := d.remainingSpeech()
	bound := t.fixed && (kind == "recommendation" || kind == "no_results")
	if bound {
		if t.nextBatch && d.state != nil {
			if modifier, ok := d.switchConditions(); ok && modifier != "" {
				f, _ := verifiedSpeech(modifier)
				m.SetOrigins(d.merge(f, t.in.RequestID).Origins)
			} else {
				m.SetOrigins(d.state.Origins)
			}
		} else if f, ok := verifiedSpeech(oneMealOrder.ReplaceAllString(routingText(speech), "")); ok || withdrew && speech == "" {
			m.SetOrigins(d.merge(f, t.in.RequestID).Origins)
		}
		if d.pending != nil || d.expiredPending {
			m.SetPending(nil)
		}
		return
	}
	newMeal := d.explicitNewMeal()
	if d.expired || newMeal {
		m.Set(nil)
	}
	if d.expiredPending || newMeal {
		m.SetPending(nil)
	}
	f, extra, keep := d.pendingSpeech(speech, kind, withdrew)
	if !keep {
		return
	}
	for _, part := range extra {
		if !slices.Contains(unknown, part) {
			unknown = append(unknown, part)
		}
	}
	m.SetPending(&conversation.PendingMeal{RequestID: t.in.RequestID, Conditions: d.merge(f, t.in.RequestID), Unresolved: strings.Join(unknown, "\n")})
}

func (d dialogContext) pendingSpeech(speech, kind string, withdrew bool) (spokenConditions, []string, bool) {
	if modifier, ok := d.switchConditions(); ok && modifier != "" && kind == "clarification" {
		f, extra := partialSpeech(modifier)
		if len(extra) == 0 && f.budget == nil && len(f.exclusions) == 0 {
			extra = []string{modifier}
		}
		return f, extra, true
	}
	if f, extra, mixed := d.mixedMealLimits(speech); mixed {
		return f, extra, true
	}
	if kind != "clarification" || venueComparison.MatchString(routingText(speech)) || d.asksDietaryFit() || d.isNextBatch() || otherDay.MatchString(d.current) || deferredMeal.MatchString(d.current) || hoursQuestion.MatchString(routingText(d.current)) {
		return spokenConditions{}, nil, false
	}
	if f, ok := verifiedSpeech(speech); ok || withdrew && speech == "" {
		return f, nil, true
	}
	if mealFactQuestion.MatchString(d.current) || unclearPrice.MatchString(d.current) {
		return spokenConditions{}, nil, false
	}
	f, extra := partialSpeech(speech)
	return f, extra, f.meal != "" || f.keyword != "" || f.budget != nil || len(f.exclusions) > 0 || len(extra) > 0
}
