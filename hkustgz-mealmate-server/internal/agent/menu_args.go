package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/menu"
)

// These are the only fields the model controls. Identity and stored restrictions
// come from the authenticated request, never from a tool argument.
type menuArgs struct {
	Preference string   `json:"preference,omitempty" jsonschema:"description=本餐明确的肉类偏好用肉，未提及可省略"`
	Meal       *string  `json:"meal,omitempty" jsonschema:"description=用餐时段 breakfast/lunch/dinner"`
	Keyword    *string  `json:"keyword,omitempty" jsonschema:"description=饭、面或烧烤，仅在原话明确时填写"`
	Budget     *string  `json:"max_budget_yuan,omitempty" jsonschema:"description=明确的预算上限（十进制元字符串）"`
	Exclusions []string `json:"exclusions,omitempty" jsonschema:"description=逐项复制完整忌口短句，每项一次，保留否定词和过敏表述"`
}

func (a *menuArgs) UnmarshalJSON(data []byte) error {
	type fields menuArgs
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return errors.New("expected search_menu object")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	return dec.Decode((*fields)(a))
}

func mealName(s string) string {
	switch s {
	case "早餐", "早饭", "早上":
		return "breakfast"
	case "午餐", "午饭", "中午":
		return "lunch"
	case "晚餐", "晚饭", "晚上":
		return "dinner"
	}
	return ""
}

func foodWord(s string) string {
	switch s {
	case "烧烤", "牛肉面":
		return s
	case "米饭", "饭":
		return "饭"
	case "面条", "面":
		return "面"
	}
	return ""
}

func (a menuArgs) criteria(now time.Time) (criteria, error) {
	return a.queryCriteria(now, foodWord)
}

func (a menuArgs) queryCriteria(now time.Time, keyword func(string) string) (criteria, error) {
	c := criteria{at: now}
	if a.Meal != nil {
		c.meal = *a.Meal
		hour, ok := mealHours[c.meal]
		if !ok {
			return c, errors.New("invalid meal")
		}
		t := now.In(campusTime)
		c.at = time.Date(t.Year(), t.Month(), t.Day(), hour, 0, 0, 0, campusTime)
	}
	if a.Keyword != nil {
		c.keyword = keyword(*a.Keyword)
		if c.keyword == "" {
			return c, errors.New("invalid keyword")
		}
	}
	if a.Budget != nil {
		v, ok := menu.ParseBudgetYuan(*a.Budget)
		if !ok {
			return c, errors.New("invalid maximum budget")
		}
		c.budget = &v
	}
	return c, nil
}

// Check proposed arguments against complete clauses in the original request.
// Unaccounted words (including negation, dates and lower bounds) need clarification.
const (
	exclusionVerb = `(?:别放|不要放|不放|不吃|别加|不加|不要)`
	foodList      = `[\p{Han}]+(?:、[\p{Han}]+)*`
	// Recognized food names, not evidence that a menu item contains an ingredient.
	allergyFood = `(?:花生|对虾|虾|虾仁|螃蟹|蟹|海鲜|鱼|贝类|核桃|腰果|杏仁|坚果|芝麻|大豆|黄豆|豆制品|小麦|面筋|荞麦|芒果|菠萝|草莓|桃子|猕猴桃|牛奶|乳制品|鸡蛋|蛋清|无花果|没有煮熟的鸡蛋)`
	allergyList = allergyFood + `(?:、` + allergyFood + `)*`
)

var (
	mealClause   = regexp.MustCompile(`早餐|早饭|早上|午餐|午饭|中午|晚餐|晚饭|晚上`)
	foodClause   = regexp.MustCompile(`米饭|面条|面|饭`)
	budgetClause = regexp.MustCompile(`(?:预算(?:是)?|手头(?:只有|就|有)?|最多|别超过|不超过|不多于|不能超过|只有)?([0-9]+(?:\.[0-9]{1,2})?|[零一二两三四五六七八九十]+)(?:块钱|块|元)(?:以内|以下)?`)
	// A list separator (、) can be part of the excluded food itself.
	speechPart = regexp.MustCompile(`[^，,。！？!?；;\r\n]+`)
	// “不吃花生、面” is one exclusion; “不吃花生、别加香菜” is two.
	nextExclusion     = regexp.MustCompile(`^我?(?:` + exclusionVerb + `|对` + foodList + `过敏)`)
	explicitExclusion = regexp.MustCompile(`我?(?:` + exclusionVerb + foodList + `|对` + foodList + `过敏)$`)
	affirmedAllergy   = regexp.MustCompile(`^(?:我对|对|我)?` + allergyList + `过敏$`)
	allergyQuestion   = regexp.MustCompile(`过敏\s*[?？]`)
	mealFillers       = regexp.MustCompile(`^(?:[\s，,。！!?？、；;]|今天|请问|请|我|想要|想|可以|能|吃点|吃|来|一碗|碗|一份|份|点|什么|推荐一下|推荐|一下|就行|有没有|有吗|吗|呢|吧|的)*$`)
)

func spokenYuan(s string) (float64, bool) {
	if v, ok := menu.ParseBudgetYuan(s); ok {
		return v, true
	}
	digit := func(s string) (int, bool) {
		if s == "两" {
			return 2, true
		}
		r := []rune(s)
		if len(r) != 1 {
			return 0, false
		}
		for value, number := range []rune("零一二三四五六七八九") {
			if number == r[0] {
				return value, true
			}
		}
		return 0, false
	}
	tens, ones, ok := strings.Cut(s, "十")
	if !ok {
		v, ok := digit(s)
		return float64(v), ok
	}
	n := 1
	if tens != "" {
		n, ok = digit(tens)
		if !ok || n == 0 {
			return 0, false
		}
	}
	u := 0
	if ones != "" {
		u, ok = digit(ones)
		if !ok || u == 0 {
			return 0, false
		}
	}
	return float64(n*10 + u), true
}

// Return the positive request prefix and its complete trailing restriction.
func spokenExclusion(part string) (string, string) {
	part = strings.TrimSpace(part)
	start := 0
	if span := explicitExclusion.FindStringIndex(part); span != nil && !strings.HasSuffix(part[:span[0]], "、") {
		start = span[0]
	} else {
		// A standalone “花生过敏” can also follow a meal, as in “中午花生过敏”.
		if meal := mealClause.FindStringIndex(part); meal != nil && meal[0] == 0 {
			start = meal[1]
		}
		if !strings.HasSuffix(part, "过敏") {
			return part, ""
		}
	}
	clause := part[start:]
	if strings.HasSuffix(clause, "过敏") {
		prefix := strings.TrimSpace(part[:start])
		if !affirmedAllergy.MatchString(clause) || (prefix != "" && !mealRequest.MatchString(prefix)) {
			return part, ""
		}
	}
	if budgetClause.MatchString(clause) {
		return part, ""
	}
	return part[:start], clause
}

// Read boundaries from the request. A 、 separates restrictions only after a
// complete left clause; the 对 in a food name such as 对虾 is not a boundary.
func splitSpokenExclusions(text string) (string, map[string]bool) {
	exclusions := make(map[string]bool)
	rest := speechPart.ReplaceAllStringFunc(text, func(part string) string {
		var remaining strings.Builder
		start := 0
		for i, ch := range part {
			if ch != '、' {
				continue
			}
			next := i + len("、")
			if !nextExclusion.MatchString(strings.TrimSpace(part[next:])) {
				continue
			}
			prefix, clause := spokenExclusion(part[start:i])
			if clause != "" {
				exclusions[clause] = true
				remaining.WriteString(prefix + "，")
				start = next
			}
		}
		prefix, clause := spokenExclusion(part[start:])
		remaining.WriteString(prefix)
		if clause != "" {
			exclusions[clause] = true
			remaining.WriteString("，")
		}
		return remaining.String()
	})
	return rest, exclusions
}

func (a menuArgs) matchesSpeech(text string, c criteria) bool {
	if separatedDigits.MatchString(text) || allergyQuestion.MatchString(text) {
		return false
	}
	rest, exclusions := splitSpokenExclusions(text)
	if len(exclusions) != len(a.Exclusions) {
		return false
	}
	for _, clause := range a.Exclusions {
		if !exclusions[clause] {
			return false
		}
		delete(exclusions, clause)
	}
	rest = strings.Join(strings.Fields(rest), "")
	// Consume at most one of each. Repeated or conflicting constraints stay in rest.
	consume := func(re *regexp.Regexp, match func(string) bool) bool {
		loc := re.FindStringIndex(rest)
		if loc == nil || !match(rest[loc[0]:loc[1]]) {
			return false
		}
		rest = rest[:loc[0]] + " " + rest[loc[1]:]
		return true
	}
	if a.Meal != nil && !consume(mealClause, func(s string) bool { return mealName(s) == *a.Meal }) {
		return false
	}
	if c.keyword != "" && !consume(foodClause, func(s string) bool { return foodWord(s) == c.keyword }) {
		return false
	}
	if c.budget != nil && !consume(budgetClause, func(s string) bool {
		v, ok := spokenYuan(budgetClause.FindStringSubmatch(s)[1])
		return ok && v == *c.budget
	}) {
		return false
	}
	return (a.Meal != nil || c.keyword != "" || c.budget != nil || len(a.Exclusions) > 0 || strings.Contains(text, "吃什么")) && mealFillers.MatchString(rest)
}

// The rule path accepts {} because Go already fixed the conditions. Any
// explicitly supplied field must agree, including a meal at the current hour.
func (a menuArgs) matchesFixed(fixed criteria) bool {
	if a.Meal != nil && *a.Meal != fixed.meal {
		return false
	}
	if a.Keyword != nil && foodWord(*a.Keyword) != fixed.keyword {
		return false
	}
	if a.Budget != nil {
		v, ok := menu.ParseBudgetYuan(*a.Budget)
		if !ok || fixed.budget == nil || v != *fixed.budget {
			return false
		}
	}
	return len(a.Exclusions) == 0
}
