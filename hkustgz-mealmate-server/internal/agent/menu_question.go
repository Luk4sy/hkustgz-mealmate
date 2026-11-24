package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/menu"
)

var (
	greeting         = regexp.MustCompile(`(?i)^(你好呀?|您好|嗨|哈喽|hello|hi|早上好|晚上好)$`)
	capabilities     = regexp.MustCompile(`^(你(?:都)?(?:能|可以)(?:帮我)?(?:做|查|干)?(?:些)?什么|你是谁|你有什么功能|怎么用)$`)
	whereToFind      = regexp.MustCompile(`^(?:学校里?|校内|校园里?|食堂里?)?\s*(?:哪家(?:店|餐厅|食堂|档口)?|哪个(?:店|餐厅|食堂|档口)|哪里|哪儿)\s*(?:可以买到|可以吃到|能买到|能吃到|有卖|有|卖)(.*)$`)
	dishFirst        = regexp.MustCompile(`^(.+?)(?:在)?(?:哪家(?:店|餐厅|食堂)?|哪里|哪儿)(?:可以买到|可以吃到|能买到|能吃到|有卖|有|卖)$`)
	campusHasDish    = regexp.MustCompile(`^(?:学校里?|校内|校园里?|食堂里?)(?:有没有|有)(.+)$`)
	dishName         = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N} +·（）()/\-]{0,59}$`)
	openingCondition = regexp.MustCompile(`开着|开没开|开不开|开门|关门|营业|打烊|开到几点|几点开|几点关`)
	// A question about a stall can mention an intended meal in its subject.
	// Match the question ending so a dish request can still mention opening hours.
	mealVenue      = regexp.MustCompile(`档口|餐厅|食堂|饭店|面馆|早餐|早饭|午餐|午饭|晚餐|晚饭|[这那]家店`)
	hoursQuestion  = regexp.MustCompile(`(?:(?:几点|什么时候|何时)(?:开始|结束|还)?(?:营业|开门|关门|打烊)|(?:营业|开门|关门|打烊)(?:到|是)?(?:几点|什么时候)|营业时间(?:是什么|是几点)?|(?:营业|开门|关门|打烊|开着)吗)[呢呀啊]?$`)
	stockCondition = regexp.MustCompile(`库存|现货|有货|没货|缺货|断货|售罄|售完|卖完|卖光|卖没|还剩`)
	// A serving word or a recommendation verb introduces an object; only a
	// recognized dish makes it an independent meal request.
	dishRequest    = regexp.MustCompile(`^(?:请)?(?:我想|帮我|给我)?(?:来一?(?:份|碗|盘|杯)|推荐(?:一下)?(?:一?(?:份|碗|道|盘|杯))?)\s*([\p{L}\p{N}＋+·（）()/ -]+)$`)
	mediaMeasure   = regexp.MustCompile(`^(?:一|两|几|[0-9]+)(?:本|部|首|篇)`)
	extraCondition = regexp.MustCompile(`预算|以内|以下|以上|不超过|最多|便宜|过敏|忌口|不含|不要|不吃|不放|不加|别放|别加|现在`)
	mealLanguage   = regexp.MustCompile(`吃|餐|饭|面条|拉面|炒面|汤面|拌面|碗面|牛肉面|^面$|菜|食|饿|喝|忌口|过敏|不放|不加|不要|别放|别加|预算|便宜|换一批|第二|第2|早上|中午|晚上|^什么$`)
)

const scopeText = "我主要帮你查校园菜单和选餐。你可以问我学校哪家有某道菜。"

const capabilityText = "我是 MealMate，可以帮你查校园菜单上的菜名、餐厅和价格，也可以按用餐时段和预算帮你选餐。"

// routingText removes conversational framing only. The original request is
// retained for history, model input and validation of budgets and exclusions.
func routingText(raw string) string {
	text := strings.TrimSpace(strings.TrimRight(strings.TrimSpace(raw), "。.!！?？…"))
	if i := strings.IndexAny(text, ",，"); i >= 0 && greeting.MatchString(strings.TrimSpace(text[:i])) {
		text = strings.TrimSpace(strings.TrimLeft(text[i:], ",，"))
	}
	for _, prefix := range []string{"请问一下", "请问"} {
		if rest, ok := strings.CutPrefix(text, prefix); ok {
			return strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(rest), ",，"))
		}
	}
	return text
}

func (a *answer) respondToQuestion(ctx context.Context, db *sql.DB, in Request, text string) (bool, error) {
	a.Kind = "answer"
	if greeting.MatchString(text) || capabilities.MatchString(text) {
		a.say(in, capabilityText)
		return true, nil
	}
	switch text {
	case "推荐", "推荐一下", "我想吃点东西", "想吃点东西", "我饿了", "肚子饿了", "不知道吃什么":
		a.Kind = "clarification"
		a.say(in, "你想找哪一餐？")
		return true, nil
	}
	match := whereToFind.FindStringSubmatch(text)
	if match == nil {
		match = dishFirst.FindStringSubmatch(text)
	}
	if match == nil {
		match = campusHasDish.FindStringSubmatch(text)
	}
	if match != nil {
		return true, a.describeDish(ctx, db, in, strings.TrimSpace(match[1]))
	}
	if hoursQuestion.MatchString(text) && mealVenue.MatchString(text) {
		a.Kind = "clarification"
		a.say(in, "你想查哪个档口的营业时间？请告诉我餐厅或档口名称。")
		return true, nil
	}
	if request := dishRequest.FindStringSubmatch(text); request != nil {
		if mealRequest.MatchString(text) {
			return false, nil
		}
		object := strings.TrimSpace(request[1])
		if mediaMeasure.MatchString(object) {
			a.say(in, scopeText)
			return true, nil
		}
		// Preserve the original constraint-validation path for qualified requests.
		if !budgetClause.MatchString(object) && !extraCondition.MatchString(object) && !mealClause.MatchString(object) && !unsupportedFollowup.MatchString(object) {
			known := foodWord(object) != ""
			if !known && object != "" {
				items, err := menu.LookupDish(ctx, db, object, object, false, 1)
				if err != nil {
					return true, err
				}
				known = len(items) > 0
			}
			if known {
				in.MealSearchChange.Set(nil)
				a.Kind = "clarification"
				a.say(in, fmt.Sprintf("你想哪一餐吃「%s」？", object))
				return true, nil
			}
		}
	}
	if !mealLanguage.MatchString(text) && !budgetClause.MatchString(text) && !mealClause.MatchString(text) {
		a.say(in, scopeText)
		return true, nil
	}
	return false, nil
}

func (a *answer) describeDish(ctx context.Context, db *sql.DB, in Request, fullName string) error {
	if fullName == "" {
		a.Kind = "clarification"
		a.say(in, "你想查哪道菜的菜单记录？")
		return nil
	}
	name := strings.TrimSpace(strings.TrimRight(fullName, "吗么呢呀"))
	if name == "" {
		name = fullName
	}
	asksHours := openingCondition.MatchString(name)
	asksStock := stockCondition.MatchString(name)
	allowPartial := dishName.MatchString(name) && !asksStock && !asksHours && !extraCondition.MatchString(name) && !budgetClause.MatchString(name)
	const limit = 6
	emit(in, Progress, "正在查校园菜单里的菜名、餐厅和规格价格。")
	items, err := menu.LookupDish(ctx, db, fullName, name, allowPartial, limit+1)
	if err != nil {
		return err
	}
	if len(items) == 0 {
		if !allowPartial {
			a.Kind = "clarification"
			switch {
			case asksStock:
				a.say(in, "我能查到菜单记录，但没有实时库存信息。要先看看哪些餐厅列出了这道菜吗？")
			case asksHours:
				a.say(in, "你还问到了营业情况。要先看哪些餐厅的菜单上有这道菜吗？")
			default:
				a.say(in, "你想查哪道菜的菜单记录？如果要按预算或忌口选餐，请把用餐条件一起告诉我。")
			}
			return nil
		}
		a.noResults(in, fmt.Sprintf("校园菜单里没有查到「%s」。", name))
		return nil
	}
	var text strings.Builder
	fmt.Fprintf(&text, "校园菜单里查到了「%s」：", name)
	seen := map[string]bool{}
	for _, d := range items[:min(limit, len(items))] {
		var prices []string
		groups := [][]json.RawMessage{d.RestaurantSources, d.FoodSources}
		for _, v := range d.Variants {
			price := "价格未记录"
			if v.PriceYuan != nil {
				price = fmt.Sprintf("%.2f 元", *v.PriceYuan)
			}
			if v.Name != nil {
				price = *v.Name + " " + price
			}
			prices = append(prices, price)
			groups = append(groups, v.Sources)
		}
		fmt.Fprintf(&text, "\n%s · %s（%s）", d.RestaurantName, d.Name, strings.Join(prices, "、"))
		if _, err := a.addSources(seen, groups...); err != nil {
			return err
		}
	}
	if len(items) > limit {
		fmt.Fprintf(&text, "\n以上列出前 %d 条；可以用更具体的菜名缩小范围。", limit)
	}
	a.say(in, text.String())
	return nil
}
