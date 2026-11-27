package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/conversation"
	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/menu"
)

func (b *phaseBTurn) renderFinal(ctx context.Context, db conversation.VerificationReader, now time.Time, p phaseBProposal, snapshot phaseBMenuSnapshot, selected []candidate) (answer, error) {
	reply := newAnswer()
	sources := map[string]bool{}
	var text []string
	switch p.Action {
	case "recommend", "no_results":
		if err := renderPhaseBMenu(&reply, sources, snapshot, selected); err != nil {
			return answer{}, err
		}
		text = append(text, reply.Text)
	case "answer":
		reply.Kind = "answer"
		for _, id := range p.PhraseIDs {
			text = append(text, phaseBPhrases[id])
		}
	case "clarify":
		reply.Kind = "clarification"
		if p.TemplateID != nil {
			text = append(text, phaseBTemplates[*p.TemplateID])
		} else {
			text = append(text, b.issue.Message)
		}
	}
	for _, id := range p.FactIDs {
		args := b.facts[id]
		fact, problem, err := b.readFact(ctx, db, now, &args)
		if err != nil {
			return answer{}, err
		}
		if problem.Status != "" {
			return answer{}, &phaseBFinalCorrection{phaseBReceipt: problem, staleFact: id}
		}
		paragraph, err := renderPhaseBFact(&reply, sources, args, fact)
		if err != nil {
			return answer{}, err
		}
		text = append(text, paragraph)
	}
	reply.Text = strings.Join(text, " ")
	if reply.Text == "" {
		return answer{}, errors.New("final verification produced no reply")
	}
	return reply, nil
}

func renderPhaseBMenu(reply *answer, sources map[string]bool, snapshot phaseBMenuSnapshot, selected []candidate) error {
	q := snapshot.receipt.Data
	reply.Warnings = append(reply.Warnings, snapshot.receipt.Warnings...)
	if len(selected) == 0 {
		reply.Kind = "no_results"
		reply.Text = "按这次的条件和已记录的营业安排，未找到符合条件的菜。"
		reply.Warnings = append(reply.Warnings, reply.Text)
	} else {
		reply.Kind = "recommendation"
		reply.Partial = len(selected) < q.Target
		reply.Text = fmt.Sprintf("找到 %d 道符合条件的菜。", len(selected))
		reason := fmt.Sprintf("符合 %s 的已记录营业安排。", snapshot.at.In(campusTime).Format("01-02 15:04"))
		if q.Conditions.BudgetYuan != nil {
			reason += fmt.Sprintf("该规格在 %.2f 元预算内。", *q.Conditions.BudgetYuan)
		}
		for _, item := range selected {
			entry, err := reply.buildCard(item, reason, sources)
			if err != nil {
				return err
			}
			reply.Cards = append(reply.Cards, entry)
		}
	}
	if err := reply.addClosed(snapshot.closed); err != nil {
		return err
	}
	for _, c := range reply.Alternatives {
		for _, id := range c.SourceIDs {
			sources[id] = true
		}
	}
	return nil
}

// Only types returned by readFact are rendered. They came from this
// verification transaction, not the earlier tool JSON or model text.
func renderPhaseBFact(reply *answer, sources map[string]bool, args phaseBFactArgs, value any) (string, error) {
	switch fact := value.(type) {
	case []phaseBMenuFact:
		return renderPhaseBPrices(reply, sources, fact)
	case []menu.Restaurant:
		var names []string
		for _, restaurant := range fact {
			reply.Restaurants = append(reply.Restaurants, restaurantCard{Restaurant: restaurant})
			if _, err := reply.addSources(sources, restaurant.Sources); err != nil {
				return "", err
			}
			names = append(names, restaurant.Name)
		}
		if len(names) == 0 {
			return "按已收录的营业安排，未查到符合这次条件的餐厅。", nil
		}
		if args.Scope == "open_now" {
			if args.RestaurantID != "" {
				r := fact[0]
				switch {
				case r.Open():
					return "按已收录的营业安排，" + r.Name + "现在正在营业。", nil
				case r.HasKnownOpeningStatus():
					return "按已收录的营业安排，" + r.Name + "当前未营业。", nil
				default:
					return r.Name + "的营业记录不完整，无法核实现在是否营业。", nil
				}
			}
			return "按当前营业表，正在营业的餐厅有：" + strings.Join(names, "、") + "。", nil
		}
		return "收录的餐厅有：" + strings.Join(names, "、") + "。", nil
	case phaseBRestaurantMenu:
		return renderPhaseBRestaurantMenu(reply, sources, fact)
	case phaseBHours:
		r := fact.Hours[0]
		if _, err := reply.addSources(sources, r.Sources); err != nil {
			return "", err
		}
		label := r.Name + "在 " + fact.Date + " 的营业记录"
		switch {
		case !r.Active:
			return r.Name + "已停用。", nil
		case r.Closed:
			return label + "显示休息。", nil
		case len(r.Ranges) == 0:
			return label + "不完整，无法确认营业时间。", nil
		}
		ranges := make([]string, 0, len(r.Ranges))
		for _, slot := range r.Ranges {
			ranges = append(ranges, fmt.Sprintf("%02d:%02d–%02d:%02d", slot.Start/60, slot.Start%60, slot.End/60, slot.End%60))
		}
		text := label + "为 " + strings.Join(ranges, "、") + "。"
		if r.Incomplete {
			text += "其他时段未能核实。"
		}
		return text, nil
	case phaseBCardFacts:
		return renderPhaseBHistorical(reply, sources, args.Kind, fact)
	case *phaseBAddonFact:
		return renderPhaseBAddon(reply, sources, fact)
	default:
		return "", errors.New("unsupported verified phase 1B fact")
	}
}

func renderPhaseBPrices(reply *answer, sources map[string]bool, facts []phaseBMenuFact) (string, error) {
	if len(facts) == 0 {
		return "校园菜单里未查到符合这次查询的菜品。", nil
	}
	var lines []string
	for _, d := range facts[:min(6, len(facts))] {
		if _, err := reply.addSources(sources, d.Sources); err != nil {
			return "", err
		}
		var prices []string
		for _, v := range d.Variants {
			if _, err := reply.addSources(sources, v.Sources); err != nil {
				return "", err
			}
			price := "价格未收录"
			if v.PriceYuan != nil {
				if _, err := menu.PriceFen(*v.PriceYuan); err != nil {
					return "", err
				}
				price = fmt.Sprintf("%.2f 元", *v.PriceYuan)
			}
			if v.Name != nil && *v.Name != "" {
				price = *v.Name + " " + price
			}
			prices = append(prices, price)
		}
		label := fmt.Sprintf("%s的「%s」", d.RestaurantName, d.Name)
		if d.Location != nil && *d.Location != "" {
			label += "（" + *d.Location + "）"
		}
		lines = append(lines, label+"："+strings.Join(prices, "、"))
	}
	text := strings.Join(lines, "；") + "。"
	if len(facts) > len(lines) {
		text += "还有其他匹配项，可以按餐厅或菜名缩小范围。"
	}
	return text, nil
}

func renderPhaseBRestaurantMenu(reply *answer, sources map[string]bool, fact phaseBRestaurantMenu) (string, error) {
	r := restaurantCard{Restaurant: fact.restaurant}
	if _, err := reply.addSources(sources, r.Sources); err != nil {
		return "", err
	}
	for _, d := range fact.items {
		if d.Category != nil && *d.Category != "" && !slices.Contains(r.Categories, *d.Category) {
			r.Categories = append(r.Categories, *d.Category)
		}
		if len(r.Preview) >= recommendationTarget {
			continue
		}
		for _, v := range d.Variants {
			if v.Active {
				preview, err := reply.buildCard(candidate{d, v}, "菜单记录", sources)
				if err != nil {
					return "", err
				}
				r.Preview = append(r.Preview, preview)
				break
			}
		}
	}
	reply.Restaurants = append(reply.Restaurants, r)
	return fmt.Sprintf("%s的菜单收录了 %d 道菜。", r.Name, len(fact.items)), nil
}

func renderPhaseBHistorical(reply *answer, sources map[string]bool, kind string, fact phaseBCardFacts) (string, error) {
	var lines []string
	used := map[string]bool{}
	for _, c := range fact.Cards {
		label := fmt.Sprintf("%s的「%s」", c.Restaurant, c.Name)
		if c.Variant != nil && *c.Variant != "" {
			label += "（" + *c.Variant + "）"
		}
		if c.Location != nil && *c.Location != "" {
			label += "位于" + *c.Location
		} else if kind == "snapshot" {
			label += "，位置暂未收录"
		}
		if c.Price == nil {
			lines = append(lines, label+"，当时未记录价格")
		} else {
			if _, err := menu.PriceFen(*c.Price); err != nil {
				return "", err
			}
			lines = append(lines, fmt.Sprintf("%s，当时标价 %.2f 元", label, *c.Price))
		}
		for _, id := range c.SourceIDs {
			used[id] = true
		}
	}
	for _, raw := range fact.Sources {
		var source struct {
			ID string `json:"source_id"`
		}
		if err := json.Unmarshal(raw, &source); err != nil {
			return "", err
		}
		if used[source.ID] {
			if _, err := reply.addSources(sources, []json.RawMessage{raw}); err != nil {
				return "", err
			}
		}
	}
	text := strings.Join(lines, "；") + "。"
	if kind == "compare" && len(fact.Cards) == 2 && fact.Cards[0].Price != nil && fact.Cards[1].Price != nil {
		left, _ := menu.PriceFen(*fact.Cards[0].Price)
		right, _ := menu.PriceFen(*fact.Cards[1].Price)
		diff := max(left, right) - min(left, right)
		text += fmt.Sprintf("两张卡当时的标价相差 %d.%02d 元。", diff/100, diff%100)
	}
	return text, nil
}

func renderPhaseBAddon(reply *answer, sources map[string]bool, fact *phaseBAddonFact) (string, error) {
	if _, err := reply.addSources(sources, fact.food.RestaurantSources, fact.food.FoodSources, fact.variant.Sources, fact.Addon.Sources); err != nil {
		return "", err
	}
	label := fmt.Sprintf("%s的「%s」%s", fact.food.RestaurantName, fact.food.Name, fact.Addon.Name)
	if fact.Addon.Price == nil {
		return label + "的加价未记录，无法核实总价。", nil
	}
	add, err := menu.PriceFen(*fact.Addon.Price)
	if err != nil {
		return "", err
	}
	text := fmt.Sprintf("%s加价 %d.%02d 元。", label, add/100, add%100)
	if fact.Price == nil {
		return text + "该规格的基础价格未记录，无法核实总价。", nil
	}
	base, err := menu.PriceFen(*fact.Price)
	if err != nil {
		return "", err
	}
	if base > math.MaxInt64-add {
		return "", errors.New("verified addon total overflows cents")
	}
	total := base + add
	return text + fmt.Sprintf("合计 %d.%02d 元。", total/100, total%100), nil
}
