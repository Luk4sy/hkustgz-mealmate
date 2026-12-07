package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/menu"
)

// Persist the exact scope at query time. Follow-ups about the old list must
// still work if the menu changes or a shop closes between requests.
type venueQuery struct {
	Unknown   int              `json:"unknown_count"`
	CheckedAt time.Time        `json:"checked_at"`
	Matches   []restaurantCard `json:"matches"`
	Shown     []string         `json:"shown"`
}

func previousVenues(ctx context.Context, db *sql.DB, in Request) (*venueQuery, error) {
	var raw string
	err := db.QueryRowContext(ctx, `SELECT json_extract(t.result_json,'$.venue_query') FROM conversation c JOIN conversation_turn t ON t.conversation_id=c.id JOIN message m ON m.request_id=t.request_id AND m.role='assistant' WHERE c.user_id=? AND c.id=? AND t.status='completed' AND json_type(t.result_json,'$.venue_query')='object' ORDER BY m.seq DESC LIMIT 1`, in.UserID, in.ConversationID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var q venueQuery
	err = json.Unmarshal([]byte(raw), &q)
	return &q, err
}
func scopedVenues(ctx context.Context, db *sql.DB, in Request, scope string, now time.Time, snapshot *venueQuery) (answer, error) {
	if scope == "open_now" {
		all, err := menu.Restaurants(ctx, db, now)
		if err != nil {
			return answer{}, err
		}
		snapshot = &venueQuery{CheckedAt: now.In(campusTime), Matches: []restaurantCard{}}
		for _, r := range all {
			if r.Open() {
				snapshot.Matches = append(snapshot.Matches, restaurantCard{Restaurant: r})
			} else if r.Status == "unknown" {
				snapshot.Unknown++
			}
		}
	} else if snapshot == nil {
		var err error
		snapshot, err = previousVenues(ctx, db, in)
		if err != nil {
			return answer{}, err
		}
		if snapshot == nil {
			return factReply("clarification", "想先看看现在哪些餐厅营业吗？"), nil
		}
	}
	a := newAnswer()
	a.Kind = "answer"
	if scope == "other_hours" {
		if len(snapshot.Shown) < len(snapshot.Matches) {
			return factReply("clarification", "你想看剩下正在营业的店，还是尚未开门的店？"), nil
		}
		all, err := menu.Restaurants(ctx, db, now)
		if err != nil {
			return answer{}, err
		}
		var lines []string
		for _, r := range all {
			if slices.Contains(snapshot.Shown, r.ID) {
				continue
			}
			label, err := nextVenueOpening(ctx, db, r, now.In(campusTime))
			if err != nil {
				return answer{}, err
			}
			lines = append(lines, r.Name+"："+label)
			a.Restaurants = append(a.Restaurants, restaurantCard{Restaurant: r})
		}
		a.Text = "上次展示以外的餐厅：" + strings.Join(lines, "；") + "。"
		if len(lines) == 0 {
			a.Text = "上次已经列出了目前收录的全部餐厅。"
		}
		return a, nil
	}
	limit := len(snapshot.Matches)
	if scope == "open_now" {
		limit = min(limit, 3)
	} else if scope != "previous_matches" {
		return answer{}, fmt.Errorf("unknown restaurant scope")
	}
	snapshot.Shown = []string{}
	var names []string
	for _, r := range snapshot.Matches[:limit] {
		a.Restaurants = append(a.Restaurants, r)
		snapshot.Shown = append(snapshot.Shown, r.ID)
		label := r.Name
		if r.ClosesAt != nil {
			label += "（" + *r.ClosesAt + " 打烊）"
		}
		names = append(names, label)
	}
	a.VenueQuery = snapshot
	a.Text = fmt.Sprintf("按 %s 的营业记录，可确认 %d 家正在营业。", snapshot.CheckedAt.Format("01-02 15:04"), len(snapshot.Matches))
	if snapshot.Unknown > 0 {
		a.Text += fmt.Sprintf("另有 %d 家营业状态未能确认。", snapshot.Unknown)
	}
	if len(names) > 0 {
		a.Text += fmt.Sprintf("这次列出 %d 家：%s。", limit, strings.Join(names, "、"))
	}
	return a, nil
}
func nextVenueOpening(ctx context.Context, db *sql.DB, r menu.Restaurant, now time.Time) (string, error) {
	if r.Open() {
		return "当前营业中", nil
	}
	for day := 0; day <= 7; day++ {
		date := now.AddDate(0, 0, day)
		rows, err := menu.HoursForDate(ctx, db, r.ID, "", date)
		if err != nil {
			return "", err
		}
		if len(rows) != 1 || rows[0].Incomplete {
			return "营业时段未完整收录", nil
		}
		earliest := 1440
		for _, slot := range rows[0].Ranges {
			if day != 0 || slot.Start > now.Hour()*60+now.Minute() {
				earliest = min(earliest, slot.Start)
			}
		}
		if earliest < 1440 {
			return fmt.Sprintf("%s %02d:%02d 开门", date.Format("01-02"), earliest/60, earliest%60), nil
		}
	}
	return "未来一周没有查到开放时段", nil
}
