package agent

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/menu"
)

var switchRestaurant = regexp.MustCompile(`^(?:请|再|那)?换一家(?:店|餐厅|面馆)?(?:吧)?$`)

func (d dialogContext) switchStore() bool {
	_, ok := d.switchConditions()
	return ok
}
func (d dialogContext) switchConditions() (string, bool) {
	q := routingText(d.current)
	parts := conditionSeparator.Split(q, -1)
	if !switchRestaurant.MatchString(strings.TrimSpace(parts[len(parts)-1])) {
		return "", false
	}
	return strings.TrimSpace(strings.Join(parts[:len(parts)-1], "，")), true
}
func (d dialogContext) switchAway() []string {
	if d.state.FocusRestaurant != "" {
		return []string{d.state.FocusRestaurant}
	}
	var ids []string
	for _, c := range d.cards {
		if d.state.Seen[c.FoodID] && !slices.Contains(ids, c.RestaurantID) {
			ids = append(ids, c.RestaurantID)
		}
	}
	return ids
}

var eggPriceQuestion = regexp.MustCompile(`^(?:刚才|那)?第\s*(?:[零一二两三四五六七八九十]+|[0-9]+)\s*(?:个|道|份|碗)(?:菜)?加(?:个|一个)?蛋(?:一共|总共|总价)?(?:多少钱|几块钱|什么价)$`)

// Resolve each complete question against the same persisted display order.
// Unsupported clauses go through normal clarification, including mixed limits.
func (d *modelTurn) lookupFollowup(ctx context.Context, args factArgs) (answer, error) {
	t := &d.meal
	if t.in.CardRef != nil {
		return dialogFacts(ctx, t.db, t.in, args, t.now)
	}
	parts := strings.FieldsFunc(strings.TrimSpace(t.in.Text), func(r rune) bool { return strings.ContainsRune("？?，,；;。！!\n", r) })
	if args.Kind == "compare" && venueComparison.MatchString(routingText(t.in.Text)) {
		return d.compareVenues(ctx)
	}
	positions := factPositions(t.in.Text, d.memory.cards, args.Kind)
	// “第二家在哪，加蛋多少钱？” shares one explicit card reference.
	if len(parts) == 2 && len(positions) == 1 && simpleCardLocation.MatchString(routingText(parts[0])) {
		sameCard := fmt.Sprintf("第%d个%s", positions[0], routingText(parts[1]))
		if eggPriceQuestion.MatchString(sameCard) {
			parts[1] = sameCard
			positions = append(positions, positions[0])
		}
	}
	scoped := len(parts) > 0 && len(parts) == len(positions) && (len(parts) > 1 || eggPriceQuestion.MatchString(routingText(t.in.Text)))
	for i, part := range parts {
		if !scoped {
			break
		}
		q := routingText(part)
		scoped = positions[i] > 0 && positions[i] <= len(d.memory.cards) && len(ordinalFact.FindAllString(q, -1)) == 1 && (eggPriceQuestion.MatchString(q) || simpleCardLocation.MatchString(q) || cardPriceQuestion.MatchString(q))
	}
	if !scoped {
		if strings.Contains(t.in.Text, "加蛋") || strings.Contains(t.in.Text, "加个蛋") {
			return factReply("clarification", "请说明要查哪张卡片的加蛋总价。"), nil
		}
		a, err := dialogFacts(ctx, t.db, t.in, args, t.now)
		if err == nil && a.Kind == "answer" && len(positions) == 1 && positions[0] > 0 && positions[0] <= len(d.memory.cards) && (args.Kind == "snapshot" || args.Kind == "hours") {
			d.factFocus = d.memory.cards[positions[0]-1].RestaurantID
			d.factDish = d.memory.cards[positions[0]-1].Name
		}
		return a, err
	}
	if len(args.Positions) > 0 && !slices.Equal(args.Positions, positions) && !(len(args.Positions) == 1 && args.Positions[0] == positions[0]) {
		return factReply("clarification", "请确认你指的是哪几张卡片。"), nil
	}
	result := newAnswer()
	result.Kind = "answer"
	seen := map[string]bool{}
	for i, part := range parts {
		c := d.memory.cards[positions[i]-1]
		var a answer
		var err error
		if eggPriceQuestion.MatchString(routingText(part)) {
			a, err = d.eggPrice(ctx, c)
		} else {
			in := t.in
			in.Text = part
			a, err = dialogFacts(ctx, t.db, in, factArgs{Kind: "snapshot", Positions: []int{positions[i]}}, t.now)
		}
		if err != nil {
			return answer{}, err
		}
		if _, err := result.addSources(seen, a.Sources); err != nil {
			return answer{}, err
		}
		segment := a.Text
		if i > 0 {
			segment = "\n" + segment
		}
		result.say(t.in, segment)
		result.streamed = true
		d.factFocus = c.RestaurantID
		d.factDish = c.Name
	}
	return result, nil
}

var simpleCardLocation = regexp.MustCompile(`^(?:刚才)?第(?:[零一二两三四五六七八九十]+|[0-9]+)(?:家|个|道)(?:店|餐厅)?(?:在哪|在哪里|在哪儿|的位置)$`)

func (d *modelTurn) eggPrice(ctx context.Context, c card) (answer, error) {
	a := factReply("answer", c.Restaurant+"的「"+c.Name+"」这个规格未记录可核实的加蛋总价。")
	food, err := menu.ReadDetail(ctx, d.meal.db, c.FoodID)
	if errors.Is(err, sql.ErrNoRows) {
		return a, nil
	}
	if err != nil {
		return answer{}, err
	}
	if !food.Active || !food.RestaurantActive || food.ReviewHold || food.RestaurantID != c.RestaurantID {
		return a, nil
	}
	for _, v := range food.Variants {
		if !v.Active || v.ID != c.VariantID || v.PriceYuan == nil {
			continue
		}
		var egg *menu.Addon
		for i := range v.Addons {
			if v.Addons[i].Name == "加蛋" {
				if egg != nil {
					return a, nil
				}
				egg = &v.Addons[i]
			}
		}
		if egg == nil || egg.Price == nil {
			return a, nil
		}
		base, e := menu.PriceFen(*v.PriceYuan)
		if e != nil {
			return answer{}, e
		}
		extra, e := menu.PriceFen(*egg.Price)
		if e != nil {
			return answer{}, e
		}
		if extra > math.MaxInt64-base {
			return a, nil
		}
		total := base + extra
		a.Text = fmt.Sprintf("%s的「%s」当前 %.2f 元，加蛋 %.2f 元，一共 %.2f 元。", food.RestaurantName, food.Name, *v.PriceYuan, *egg.Price, float64(total)/100)
		if b := d.memory.base().Budget; b != nil {
			cap, e := menu.PriceFen(*b)
			if e != nil {
				return answer{}, e
			}
			if total > cap {
				a.Text += fmt.Sprintf("比本餐预算多 %.2f 元。", float64(total-cap)/100)
			}
		}
		_, err = a.addSources(map[string]bool{}, food.RestaurantSources, food.FoodSources, v.Sources, egg.Sources)
		return a, err
	}
	return a, nil
}
