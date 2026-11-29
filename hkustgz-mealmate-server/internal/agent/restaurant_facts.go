package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/feedback"
	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/menu"
)

type restaurantCard struct {
	menu.Restaurant
	Categories []string `json:"categories,omitempty"`
	Preview    []card   `json:"preview,omitempty"`
}

func restaurantFacts(ctx context.Context, db *sql.DB, in Request, args factArgs, now time.Time) (answer, error) {
	all, err := menu.Restaurants(ctx, db, now)
	if err != nil {
		return answer{}, err
	}
	q := in.Text
	if otherDay.MatchString(q) || args.Date != "" && args.Date != now.In(campusTime).Format(time.DateOnly) {
		return factReply("clarification", "你想查的是哪个时段的营业安排？"), nil
	}
	records := all
	overview := args.Kind == "restaurant_menu"
	if in.CardRef != nil {
		records = nil
		for _, r := range all {
			if r.ID == in.CardRef.RestaurantID {
				records = append(records, r)
			}
		}
	} else if args.Name != "" {
		if !strings.Contains(strings.ToLower(q), strings.ToLower(args.Name)) {
			return factReply("clarification", "请告诉我想查的餐厅名称。"), nil
		}
		records = menu.MatchRestaurants(all, args.Name)
	} else if overview {
		// Resolve a follow-up only against the last displayed restaurant set.
		var raw string
		err := db.QueryRowContext(ctx, `SELECT t.result_json FROM conversation c JOIN conversation_turn t ON t.conversation_id=c.id JOIN message m ON m.request_id=t.request_id AND m.role='assistant' WHERE c.user_id=? AND c.id=? AND t.status='completed' AND json_array_length(t.result_json,'$.restaurant_cards')>0 ORDER BY m.seq DESC LIMIT 1`, in.UserID, in.ConversationID).Scan(&raw)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return answer{}, err
		}
		var prev answer
		if err == nil {
			if err := json.Unmarshal([]byte(raw), &prev); err != nil {
				return answer{}, err
			}
		}
		if len(prev.Restaurants) != 1 || !strings.ContainsAny(q, "它这该") {
			return factReply("clarification", "想看哪一家餐厅的菜单？"), nil
		}
		records = nil
		for _, r := range all {
			if r.ID == prev.Restaurants[0].ID {
				records = append(records, r)
			}
		}
	}
	onlyOpen := !overview && (strings.Contains(q, "营业") || strings.Contains(q, "开着") || strings.Contains(q, "开门"))
	a := newAnswer()
	a.Kind = "answer"
	names := []string{}
	for _, r := range records {
		if onlyOpen && !r.Open() {
			continue
		}
		a.Restaurants = append(a.Restaurants, restaurantCard{Restaurant: r})
		label := r.Name
		if onlyOpen && r.ClosesAt != nil {
			label += "（" + *r.ClosesAt + " 打烊）"
		}
		names = append(names, label)
	}
	if len(names) == 0 {
		return factReply("no_results", "已收录的餐厅中没有查到符合这次条件的记录。"), nil
	}
	a.Text = "收录的餐厅有：" + strings.Join(names, "、") + "。"
	if onlyOpen {
		a.Text = "按当前营业表，正在营业的餐厅有：" + strings.Join(names, "、") + "。"
	}
	if !overview {
		return a, nil
	}
	if len(names) > 1 {
		a.Kind = "clarification"
		a.Text = "找到多家餐厅，请按店名和位置选择一家。"
		return a, nil
	}
	c := &a.Restaurants[0]
	items, err := menu.RestaurantMenu(ctx, db, c.ID)
	if err != nil {
		return answer{}, err
	}
	cats := map[string]bool{}
	sources := map[string]bool{}
	var low, high *float64
	for _, d := range items {
		for _, v := range d.Variants {
			if !v.Active || v.PriceYuan == nil {
				continue
			}
			if low == nil || *v.PriceYuan < *low {
				low = v.PriceYuan
			}
			if high == nil || *v.PriceYuan > *high {
				high = v.PriceYuan
			}
		}
		group := "未分类"
		if d.Category != nil && *d.Category != "" {
			group = *d.Category
		}
		if !cats[group] {
			cats[group] = true
			c.Categories = append(c.Categories, group)
		}
		if len(c.Preview) >= 3 {
			continue
		}
		for _, v := range d.Variants {
			if v.Active {
				entry, err := a.buildCard(candidate{d, v}, "菜单记录", sources)
				if err != nil {
					return answer{}, err
				}
				c.Preview = append(c.Preview, entry)
				break
			}
		}
	}
	if len(items) == 0 {
		a.Text = c.Name + "暂未收录菜品。"
	} else {
		a.Text = fmt.Sprintf("%s收录了 %d 道菜，包括%s。", c.Name, len(items), strings.Join(c.Categories, "、"))
		if low != nil {
			a.Text += fmt.Sprintf(" 已收录规格的已知价格为 %.2f 至 %.2f 元。", *low, *high)
			a.awaitCommit = true
		}
	}
	err = a.addRestaurantAdvice(ctx, db, in, c.ID, now, sources)
	return a, err
}

func (a *answer) addRestaurantAdvice(ctx context.Context, db *sql.DB, in Request, id string, now time.Time, sources map[string]bool) error {
	popular := strings.Contains(in.Text, "受欢迎") || strings.Contains(in.Text, "销量") || strings.Contains(in.Text, "人气")
	pack := strings.Contains(in.Text, "打包")
	light := strings.Contains(in.Text, "清淡")
	if !popular && !pack && !light {
		return nil
	}
	if popular {
		a.Text += " 菜单没有销量排名。"
	}
	if pack {
		a.Text += " 菜单未注明是否提供餐盒。"
	}
	if light {
		a.Text += " 菜单未记录实际用油和盐量。"
	}
	memory, err := loadDialogContext(ctx, db, in, now)
	if err != nil {
		return err
	}
	if memory.pending != nil || memory.hasDietaryRestriction() {
		return nil
	}
	conditions := memory.base()
	list, err := menu.SearchForDialogue(ctx, db, in.UserID, conditions.Keyword, conditions.At, conditions.Budget)
	if err != nil {
		return err
	}
	checkedTopFeedback := false
	for _, d := range list.Items {
		if d.RestaurantID != id {
			continue
		}
		reason := ""
		switch {
		case pack && strings.Contains(d.Name, "炒饭"):
			reason = "从菜名看属于炒饭，通常比汤面方便携带。"
		case light && strings.Contains(d.Name, "清蒸"):
			reason = "从菜名看采用清蒸做法，可能符合偏清淡的口味。"
		case popular:
			// Personal search orders all liked foods first, including within this venue.
			if !checkedTopFeedback {
				f, err := feedback.Read(ctx, db, in.UserID, d.ID)
				if err != nil {
					return err
				}
				checkedTopFeedback = true
				if f.Value != nil && *f.Value == "liked" {
					reason = "你之前对这道菜点过喜欢。"
				}
			}
			if reason == "" && strings.Contains(list.PreferencesText, d.Name) {
				reason = "你的口味资料提到了这道菜。"
			}
		}
		if reason == "" {
			continue
		}
		opts, choices := optionsFor([]menu.Detail{d})
		if len(opts) == 0 {
			continue
		}
		c, err := a.buildCard(choices[opts[0].ID], reason, sources)
		if err != nil {
			return err
		}
		a.Cards = append(a.Cards, c)
		a.Text += " 可以看看「" + d.Name + "」：" + reason
		break
	}
	return nil
}
