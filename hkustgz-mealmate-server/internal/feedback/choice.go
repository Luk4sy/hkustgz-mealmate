package feedback

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"time"
)

var (
	ErrFoodNotFound    = errors.New("food not found")
	ErrVariantNotFound = errors.New("variant not found")
	ErrInvalidVariant  = errors.New("variant belongs to another food")
	ErrChoiceConflict  = errors.New("choice input changed")
	ErrChoiceDeleted   = errors.New("choice already deleted")
)

type ChoiceInput struct {
	ClientID  string `json:"client_choice_id"`
	FoodID    string `json:"food_id"`
	VariantID string `json:"variant_id"`
}

type Choice struct {
	ChoiceInput
	ID        string `json:"choice_id"`
	CreatedAt string `json:"created_at"`
}

func ReadChoice(ctx context.Context, db *sql.DB, owner, id string) (Choice, error) {
	var c Choice
	err := db.QueryRowContext(ctx, `SELECT id,client_choice_id,food_id,variant_id,created_at
 FROM meal_choice WHERE user_id=? AND id=? AND deleted_at IS NULL`, owner, id).
		Scan(&c.ID, &c.ClientID, &c.FoodID, &c.VariantID, &c.CreatedAt)
	return c, err
}

// CreateChoice returns created=false for a replay. Keep menu validation and
// idempotency in the same write transaction so simultaneous retries agree.
func CreateChoice(ctx context.Context, db *sql.DB, owner string, in ChoiceInput) (Choice, bool, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return Choice{}, false, err
	}
	defer tx.Rollback()
	c, created, err := CreateChoiceTx(ctx, tx, owner, in)
	if err != nil {
		return Choice{}, false, err
	}
	return c, created, tx.Commit()
}

// CreateChoiceTx participates in a caller-owned write transaction.
func CreateChoiceTx(ctx context.Context, tx *sql.Tx, owner string, in ChoiceInput) (Choice, bool, error) {
	c := Choice{ChoiceInput: in, ID: rand.Text(), CreatedAt: time.Now().UTC().Format(time.RFC3339Nano)}
	result, err := tx.ExecContext(ctx, `INSERT INTO meal_choice(id,user_id,client_choice_id,food_id,variant_id,created_at)
 SELECT ?,?,?,?,?,? WHERE EXISTS (
   SELECT 1 FROM food f,json_each(f.variants_json) v
   WHERE f.id=? AND v.value->>'variant_id'=?
 )
 ON CONFLICT(user_id,client_choice_id) DO NOTHING`, c.ID, owner, in.ClientID, in.FoodID, in.VariantID, c.CreatedAt, in.FoodID, in.VariantID)
	if err != nil {
		return Choice{}, false, err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return Choice{}, false, err
	}
	if count == 1 {
		return c, true, nil
	}
	// The original selection can outlive changes to the menu.
	var deleted bool
	err = tx.QueryRowContext(ctx, `SELECT id,food_id,variant_id,created_at,deleted_at IS NOT NULL
 FROM meal_choice WHERE user_id=? AND client_choice_id=?`, owner, in.ClientID).
		Scan(&c.ID, &c.FoodID, &c.VariantID, &c.CreatedAt, &deleted)
	if errors.Is(err, sql.ErrNoRows) {
		return Choice{}, false, missingChoiceInput(ctx, tx, in)
	}
	if err != nil {
		return Choice{}, false, err
	}
	if deleted {
		return Choice{}, false, ErrChoiceDeleted
	}
	if c.ChoiceInput != in {
		return Choice{}, false, ErrChoiceConflict
	}
	return c, false, nil
}

// Called only after the requested pair failed to match and no replay exists.
func missingChoiceInput(ctx context.Context, tx *sql.Tx, in ChoiceInput) error {
	var foodExists, variantExists bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM food WHERE id=?),
 EXISTS(SELECT 1 FROM food f,json_each(f.variants_json) v WHERE v.value->>'variant_id'=?)`, in.FoodID, in.VariantID).Scan(&foodExists, &variantExists)
	switch {
	case err != nil:
		return err
	case !foodExists:
		return ErrFoodNotFound
	case !variantExists:
		return ErrVariantNotFound
	default:
		return ErrInvalidVariant
	}
}

func DeleteChoice(ctx context.Context, db *sql.DB, owner, id string) error {
	var storedID string
	return db.QueryRowContext(ctx, `UPDATE meal_choice SET deleted_at=COALESCE(deleted_at,?)
 WHERE user_id=? AND id=? RETURNING id`, time.Now().UTC().Format(time.RFC3339Nano), owner, id).Scan(&storedID)
}

type ChoiceItem struct {
	Choice
	FoodName       string  `json:"food_name"`
	RestaurantName string  `json:"restaurant_name"`
	VariantName    *string `json:"variant_name"`
}

type ChoicePage struct {
	Items      []ChoiceItem `json:"items"`
	NextCursor *string      `json:"next_cursor"`
}

func ListChoices(ctx context.Context, db *sql.DB, owner, cursor string, limit int) (ChoicePage, error) {
	// Existing UTC timestamps use RFC3339Nano's variable fraction. Remove Z so
	// a whole second sorts before its fractions. Tombstones remain usable cursors.
	query := `SELECT c.id,c.client_choice_id,c.food_id,c.variant_id,c.created_at,f.name,r.name,
 (SELECT nullif(v.value->>'name','份') FROM json_each(f.variants_json) v WHERE v.value->>'variant_id'=c.variant_id LIMIT 1)
 FROM meal_choice c JOIN food f ON f.id=c.food_id JOIN restaurant r ON r.id=f.restaurant_id
 WHERE c.user_id=? AND c.deleted_at IS NULL`
	args := []any{owner}
	if cursor != "" {
		var stamp string
		err := db.QueryRowContext(ctx, `SELECT rtrim(created_at,'Z') FROM meal_choice WHERE user_id=? AND id=?`, owner, cursor).Scan(&stamp)
		if err != nil {
			return ChoicePage{}, err
		}
		query += " AND (rtrim(c.created_at,'Z'),c.id)<(?,?)"
		args = append(args, stamp, cursor)
	}
	query += " ORDER BY rtrim(c.created_at,'Z') DESC,c.id DESC LIMIT ?"
	rows, err := db.QueryContext(ctx, query, append(args, limit+1)...)
	if err != nil {
		return ChoicePage{}, err
	}
	defer rows.Close()
	page := ChoicePage{Items: []ChoiceItem{}}
	for rows.Next() {
		var item ChoiceItem
		if err := rows.Scan(&item.ID, &item.ClientID, &item.FoodID, &item.VariantID, &item.CreatedAt, &item.FoodName, &item.RestaurantName, &item.VariantName); err != nil {
			return ChoicePage{}, err
		}
		page.Items = append(page.Items, item)
	}
	if err := rows.Err(); err != nil {
		return ChoicePage{}, err
	}
	if len(page.Items) > limit {
		page.Items = page.Items[:limit]
		page.NextCursor = &page.Items[limit-1].ID
	}
	return page, nil
}
