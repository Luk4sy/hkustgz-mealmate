package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/conversation"
	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/menu"
)

var venueComparison = regexp.MustCompile(`^(?:这|那|刚才那|前)两家(?:店|餐厅|面馆)?(?:哪家便宜|哪家更便宜|哪家最便宜|哪家起价(?:更)?低|起价多少|最低价多少)$`)

type pricedServing struct {
	dish, size string
	fen        int64
	detail     menu.Detail
	variant    menu.Variant
}

func venuePrices(items []menu.Detail) ([]pricedServing, error) {
	var p []pricedServing
	for _, d := range items {
		for _, v := range d.Variants {
			if !v.Active || v.PriceYuan == nil {
				continue
			}
			f, err := menu.PriceFen(*v.PriceYuan)
			if err != nil {
				return nil, err
			}
			size := ""
			if v.Name != nil {
				size = strings.TrimSpace(*v.Name)
			}
			p = append(p, pricedServing{d.Name, size, f, d, v})
		}
	}
	slices.SortStableFunc(p, func(a, b pricedServing) int {
		if a.fen < b.fen {
			return -1
		}
		if a.fen > b.fen {
			return 1
		}
		return 0
	})
	return p, nil
}

func (d *modelTurn) compareVenues(ctx context.Context) (answer, error) {
	var venues []card
	raw, err := conversation.LatestDisplayedMenu(ctx, d.meal.db, d.meal.in.UserID, d.meal.in.ConversationID)
	if err != nil {
		return answer{}, err
	}
	var shown answer
	if raw != nil {
		if err := json.Unmarshal(raw, &shown); err != nil {
			return answer{}, err
		}
	}
	for _, r := range shown.Restaurants {
		venues = append(venues, card{RestaurantID: r.ID, Restaurant: r.Name})
	}
	for _, c := range shown.Cards {
		if !slices.ContainsFunc(venues, func(x card) bool { return x.RestaurantID == c.RestaurantID }) {
			venues = append(venues, c)
		}
	}
	if len(venues) != 2 {
		return factReply("clarification", "请告诉我想比较的两家餐厅。"), nil
	}
	var prices [2][]pricedServing
	for i, c := range venues {
		items, err := menu.RestaurantMenu(ctx, d.meal.db, c.RestaurantID)
		if errors.Is(err, sql.ErrNoRows) {
			return factReply("answer", "当前菜单缺少其中一家餐厅，无法核对价格。"), nil
		}
		if err != nil {
			return answer{}, err
		}
		prices[i], err = venuePrices(items)
		if err != nil {
			return answer{}, err
		}
	}
	a := factReply("answer", "")
	a.awaitCommit = true
	seen := map[string]bool{}
	add := func(s pricedServing) error {
		_, err := a.addSources(seen, s.detail.RestaurantSources, s.detail.FoodSources, s.variant.Sources)
		return err
	}
	if !strings.Contains(d.meal.in.Text, "起价") && !strings.Contains(d.meal.in.Text, "最低价") {
		preferred := slices.Clone(prices[0])
		// Compare what the user saw first when both menus still list that serving.
		slices.SortStableFunc(preferred, func(a, b pricedServing) int {
			shown := func(s pricedServing) bool {
				return slices.ContainsFunc(d.memory.cards, func(c card) bool { return c.FoodID == s.detail.ID && c.VariantID == s.variant.ID })
			}
			if shown(a) == shown(b) {
				return 0
			}
			if shown(a) {
				return -1
			}
			return 1
		})
		for _, l := range preferred {
			for _, r := range prices[1] {
				if l.dish != r.dish || l.size == "" || l.size != r.size {
					continue
				}
				a.Text = fmt.Sprintf("比较同款「%s」（%s）：%s %.2f 元，%s %.2f 元。", l.dish, l.size, venues[0].Restaurant, float64(l.fen)/100, venues[1].Restaurant, float64(r.fen)/100)
				delta := l.fen - r.fen
				if delta == 0 {
					a.Text += "这款同价。"
				} else {
					cheap := venues[1].Restaurant
					if delta < 0 {
						delta = -delta
						cheap = venues[0].Restaurant
					}
					a.Text += fmt.Sprintf("%s的这款便宜 %.2f 元。", cheap, float64(delta)/100)
				}
				if err := add(l); err != nil {
					return answer{}, err
				}
				if err := add(r); err != nil {
					return answer{}, err
				}
				return a, nil
			}
		}
	}
	var lines []string
	for i, p := range prices {
		if len(p) == 0 {
			lines = append(lines, venues[i].Restaurant+"暂无已知价格")
			continue
		}
		lo, hi := p[0], p[len(p)-1]
		lines = append(lines, fmt.Sprintf("%s的已知起价 %.2f 元，价格范围 %.2f 至 %.2f 元", venues[i].Restaurant, float64(lo.fen)/100, float64(lo.fen)/100, float64(hi.fen)/100))
		if err := add(lo); err != nil {
			return answer{}, err
		}
		if err := add(hi); err != nil {
			return answer{}, err
		}
	}
	a.Text = strings.Join(lines, "；") + "。"
	if (strings.Contains(d.meal.in.Text, "起价") || strings.Contains(d.meal.in.Text, "最低价")) && len(prices[0]) > 0 && len(prices[1]) > 0 {
		delta := prices[0][0].fen - prices[1][0].fen
		if delta == 0 {
			a.Text += "两家起价相同。"
		} else {
			cheap := venues[1].Restaurant
			if delta < 0 {
				cheap = venues[0].Restaurant
				delta = -delta
			}
			a.Text += fmt.Sprintf("%s的起价便宜 %.2f 元。", cheap, float64(delta)/100)
		}
	}
	return a, nil
}
