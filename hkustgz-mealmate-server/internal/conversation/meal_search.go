package conversation

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// MealSearch contains server-verified criteria and dishes from committed cards.
type ServingPlan struct {
	Mode      string   `json:"mode"`
	Count     int      `json:"count,omitempty"`
	SameStore bool     `json:"same_store,omitempty"`
	Foods     []string `json:"foods,omitempty"`
}

// Phase1BMeal stores scoped ordinary conditions without importing A's free-text restrictions.
type Phase1BMeal struct {
	Ref                 string              `json:"meal_ref"`
	Version             string              `json:"version"`
	Date                string              `json:"date,omitempty"`
	Meal                string              `json:"meal,omitempty"`
	Keyword             string              `json:"keyword,omitempty"`
	Preference          string              `json:"preference,omitempty"`
	RestaurantID        string              `json:"restaurant_id,omitempty"`
	Category            string              `json:"category,omitempty"`
	BudgetYuan          *float64            `json:"max_budget_yuan"`
	Target              int                 `json:"target_count"`
	Exclusions          []OrdinaryExclusion `json:"exclusions,omitempty"`
	Seen                map[string]bool     `json:"seen_food_ids,omitempty"`
	LastRestaurants     []string            `json:"last_restaurant_ids,omitempty"`
	ExcludedRestaurants []string            `json:"excluded_restaurant_ids,omitempty"`
}

type OrdinaryExclusion struct {
	ID       string `json:"id"`
	Term     string `json:"term"`
	Evidence string `json:"evidence_status"`
}

type MealSearch struct {
	Phase1B             *Phase1BMeal      `json:"phase_1b,omitempty"`
	Preference          string            `json:"preference,omitempty"`
	Plan                *ServingPlan      `json:"serving_plan,omitempty"`
	FocusDish           string            `json:"focus_dish,omitempty"`
	FocusRestaurant     string            `json:"focus_restaurant_id,omitempty"`
	ExcludedRestaurants []string          `json:"excluded_restaurant_ids,omitempty"`
	At                  time.Time         `json:"at"`
	Meal                string            `json:"meal"`
	Keyword             string            `json:"keyword"`
	Budget              *float64          `json:"budget_yuan"`
	Exclusions          []string          `json:"exclusions"`
	Origins             map[string]string `json:"source_requests,omitempty"`
	Seen                map[string]bool   `json:"seen_food_ids"`
}

func ReadMealSearch(ctx context.Context, db *sql.DB, owner, conversationID string) (*MealSearch, error) {
	var raw string
	err := db.QueryRowContext(ctx, `SELECT s.state_json FROM meal_search s
 JOIN conversation c ON c.id=s.conversation_id WHERE c.user_id=? AND c.id=?`, owner, conversationID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var state MealSearch
	if err := json.Unmarshal([]byte(raw), &state); err != nil {
		return nil, err
	}
	if state.At.IsZero() || state.Seen == nil {
		return nil, errors.New("incomplete meal search state")
	}
	return &state, nil
}

// The zero value leaves the search alone. Set(nil) ends it.
type MealSearchChange struct {
	choice         *chosenServing
	changed        bool
	state          *MealSearch
	pendingChanged bool
	pending        *PendingMeal
}

func (m *MealSearchChange) Set(state *MealSearch) {
	if m != nil {
		m.changed, m.state = true, state
	}
}

func (m MealSearchChange) apply(ctx context.Context, tx *sql.Tx, id string) error {
	if m.pendingChanged {
		if err := writePendingMeal(ctx, tx, id, m.pending); err != nil {
			return err
		}
	}
	if !m.changed {
		return nil
	}
	if m.state == nil {
		_, err := tx.ExecContext(ctx, `DELETE FROM meal_search WHERE conversation_id=?`, id)
		return err
	}
	raw, err := json.Marshal(m.state)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO meal_search(conversation_id,state_json) VALUES(?,?)
 ON CONFLICT(conversation_id) DO UPDATE SET state_json=excluded.state_json`, id, string(raw))
	return err
}
