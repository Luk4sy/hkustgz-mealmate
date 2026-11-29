package agent

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/conversation"
	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/menu"
)

type completedPlan struct{ answer answer }

func (p *completedPlan) Error() string { return p.answer.Kind }

// Consume only positive, explicit plan markers. All remaining words still
// pass through the shared budget, keyword and restriction validator.
var diners = regexp.MustCompile(`(?:我们)?([一二两三四五六七八九十]+|[0-9]+)个?人`)
var servingWish = regexp.MustCompile(`一(?:个|人)想吃(牛肉面|面|饭|米饭|烧烤)`)

func parseServingPlan(text string) (string, *conversation.ServingPlan) {
	p := conversation.ServingPlan{}
	if m := diners.FindStringSubmatch(text); m != nil {
		n, ok := spokenYuan(m[1])
		if !ok || n < 1 || n > float64(math.MaxInt32) {
			return text, nil
		}
		p.Mode = "group"
		p.Count = int(n)
		text = strings.Replace(text, m[0], " ", 1)
		text = servingWish.ReplaceAllStringFunc(text, func(s string) string {
			p.Foods = append(p.Foods, foodWord(servingWish.FindStringSubmatch(s)[1]))
			return " "
		})
	} else {
		for _, v := range []struct {
			phrase, mode string
			count        int
		}{{"帮我配一顿", "combo", 2}, {"配一顿", "combo", 2}, {"帮我挑一个", "one", 1}, {"随便推荐", "variety", 3}} {
			if strings.Contains(text, v.phrase) {
				p.Mode, p.Count = v.mode, v.count
				text = strings.Replace(text, v.phrase, " ", 1)
				break
			}
		}
	}
	if p.Mode == "" {
		return text, nil
	}
	if p.Mode == "group" || p.Mode == "combo" {
		for _, s := range []string{"同一家店", "同一家", "同店"} {
			if strings.Contains(text, s) {
				p.SameStore = true
				text = strings.Replace(text, s, " ", 1)
				break
			}
		}
		text = strings.NewReplacer("总共", " ", "一共", " ", "总预算", "预算").Replace(text)
	}
	return text, &p
}

func mealServings(items []menu.Detail) []candidate {
	result := make([]candidate, 0, len(items))
	for _, item := range items {
		var best *menu.Variant
		for i := range item.Variants {
			v := &item.Variants[i]
			if v.ID != "" && (best == nil || v.PriceYuan != nil && (best.PriceYuan == nil || *v.PriceYuan < *best.PriceYuan)) {
				best = v
			}
		}
		if best != nil {
			result = append(result, candidate{item, *best})
		}
	}
	return result
}

func rankedServings(c []candidate, n int) []candidate {
	if len(c) == 0 {
		return nil
	}
	out := []candidate{c[0]}
	stores := map[string]bool{c[0].food.RestaurantID: true}
	used := map[string]bool{c[0].food.ID: true}
	for _, distinct := range []bool{true, false} {
		for _, v := range c {
			if len(out) >= n {
				return out
			}
			if used[v.food.ID] || distinct && stores[v.food.RestaurantID] {
				continue
			}
			out = append(out, v)
			used[v.food.ID] = true
			stores[v.food.RestaurantID] = true
		}
	}
	return out
}

type pricedMeal struct {
	items []candidate
	total int64
}

func cheapestMeal(c []candidate, p *conversation.ServingPlan, budget *float64) (pricedMeal, bool, error) {
	cap := int64(math.MaxInt64)
	if budget != nil {
		var err error
		cap, err = menu.PriceFen(*budget)
		if err != nil {
			return pricedMeal{}, false, err
		}
	}
	c = slices.DeleteFunc(slices.Clone(c), func(v candidate) bool { return v.variant.PriceYuan == nil })
	slices.SortStableFunc(c, func(a, b candidate) int {
		if *a.variant.PriceYuan < *b.variant.PriceYuan {
			return -1
		}
		if *a.variant.PriceYuan > *b.variant.PriceYuan {
			return 1
		}
		return 0
	})
	if len(p.Foods) > p.Count {
		return pricedMeal{}, false, nil
	}
	groups := [][]candidate{c}
	if p.SameStore {
		groups = nil
		byStore := map[string]int{}
		for _, v := range c {
			k := v.food.RestaurantID
			i, ok := byStore[k]
			if !ok {
				i = len(groups)
				byStore[k] = i
				groups = append(groups, nil)
			}
			groups[i] = append(groups[i], v)
		}
	}
	var best pricedMeal
	found := false
	for _, group := range groups {
		// Prefer different dishes when possible. Shared meals may repeat an
		// eligible serving when distinct dishes would exceed the total budget.
		for _, repeat := range []bool{false, true} {
			if repeat && p.Mode != "group" {
				break
			}
			var m pricedMeal
			used := map[string]bool{}
			for i := 0; i < p.Count; i++ {
				before := len(m.items)
				for _, v := range group {
					if !repeat && used[v.food.ID] || i < len(p.Foods) && !strings.Contains(v.food.Name, p.Foods[i]) {
						continue
					}
					cost, err := menu.PriceFen(*v.variant.PriceYuan)
					if err != nil {
						return best, false, err
					}
					if cost > cap-m.total {
						break
					}
					m.items = append(m.items, v)
					m.total += cost
					used[v.food.ID] = true
					break
				}
				if before == len(m.items) {
					break
				}
			}
			if len(m.items) == p.Count {
				if !found || m.total < best.total {
					best = m
					found = true
				}
				break
			}
		}
	}
	return best, found, nil
}

func (t *mealTurn) planAnswer(items []menu.Detail) (answer, error) {
	p := t.plan
	a := newAnswer()
	pool := mealServings(items)
	var selected []candidate
	if p.Mode == "group" || p.Mode == "combo" {
		meal, ok, err := cheapestMeal(pool, p, t.criteria.budget)
		if err != nil {
			return a, err
		}
		if ok {
			selected = meal.items
			a.Text = fmt.Sprintf("共 %d 份，按已知规格合计 %.2f 元。", p.Count, float64(meal.total)/100)
			a.awaitCommit = true
		}
	} else {
		selected = rankedServings(pool, p.Count)
		a.Text = fmt.Sprintf("按你的口味和当前条件挑了 %d 道菜。", len(selected))
	}
	if len(selected) == 0 {
		t.saveSearch(nil)
		return factReply("no_results", "按本餐条件和已知菜单价格，暂时配不出合适的选择。"), nil
	}
	a.Kind = "recommendation"
	seen := map[string]bool{}
	index := map[string]int{}
	for _, v := range selected {
		if i, ok := index[v.food.ID]; ok {
			a.Cards[i].Quantity++
			continue
		}
		card, err := a.buildCard(v, "符合本餐条件。", seen)
		if err != nil {
			return a, err
		}
		if p.Mode == "group" || p.Mode == "combo" {
			card.Quantity = 1
		}
		index[v.food.ID] = len(a.Cards)
		a.Cards = append(a.Cards, card)
	}
	if p.Mode == "variety" && len(selected) < p.Count {
		a.Partial = true
		a.Warnings = append(a.Warnings, fmt.Sprintf("当前只有 %d 道符合条件。", len(selected)))
	}
	t.saveSearch(a.Cards)
	return a, nil
}

func (t mealTurn) budgetAlternatives(ctx context.Context) (answer, error) {
	a := factReply("no_results", t.emptyMessage())
	seen := map[string]bool{}
	cap, err := menu.PriceFen(*t.criteria.budget)
	if err != nil {
		return a, err
	}
	// Relax just one dimension per labelled alternative. The same personal
	// filters run on both reads, and neither alternative reaches model selection.
	for _, over := range []bool{false, true} {
		alt := t
		if over {
			alt.criteria.budget = nil
		} else {
			alt.criteria.keyword = ""
		}
		list, err := alt.read(ctx)
		if err != nil {
			return a, err
		}
		var best *candidate
		for _, v := range mealServings(list.Items) {
			if v.variant.PriceYuan == nil {
				continue
			}
			f, err := menu.PriceFen(*v.variant.PriceYuan)
			if err != nil {
				return a, err
			}
			if over && f <= cap {
				continue
			}
			if best == nil || *v.variant.PriceYuan < *best.variant.PriceYuan {
				copy := v
				best = &copy
			}
		}
		if best == nil {
			continue
		}
		label := "预算内的其他菜式"
		if over {
			f, _ := menu.PriceFen(*best.variant.PriceYuan)
			label = fmt.Sprintf("同菜式最低已知价，超出预算 %.2f 元", float64(f-cap)/100)
		}
		c, err := a.buildCard(*best, label, seen)
		if err != nil {
			return a, err
		}
		c.Annotations = []string{label}
		a.Alternatives = append(a.Alternatives, c)
	}
	return a, nil
}
