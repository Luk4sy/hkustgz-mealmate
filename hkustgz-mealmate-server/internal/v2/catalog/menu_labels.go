package catalog

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
)

type MenuLabel struct {
	Status string  `json:"status"`
	Value  *string `json:"value"`
}

// MenuLabels reports recorded Catalog annotations. It carries no source or
// review fields and does not establish complete ingredient or recipe evidence.
type MenuLabels struct {
	Cuisine     MenuLabel `json:"cuisine"`
	Ingredients MenuLabel `json:"ingredients"`
	SpiceLevel  MenuLabel `json:"spice_level"`
}

func UnknownMenuLabels() MenuLabels {
	unknown := MenuLabel{Status: "unknown"}
	return MenuLabels{Cuisine: unknown, Ingredients: unknown, SpiceLevel: unknown}
}

func menuLabel(value sql.NullString) MenuLabel {
	switch strings.TrimSpace(value.String) {
	case "", "未知":
		return MenuLabel{Status: "unknown"}
	case "不适用":
		return MenuLabel{Status: "not_applicable"}
	default:
		return MenuLabel{Status: "recorded", Value: &value.String}
	}
}

func hasMenuLabelTable(ctx context.Context, db Reader) (bool, error) {
	var kind string
	err := db.QueryRowContext(ctx,
		"SELECT type FROM sqlite_schema WHERE type IN ('table', 'view') AND name = ? COLLATE NOCASE", "food_menu_labels",
	).Scan(&kind)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("inspect catalog food_menu_labels: %w", err)
	case kind != "table":
		return false, fmt.Errorf("catalog food_menu_labels must be a table, got %s", kind)
	default:
		return true, nil
	}
}

func validateOptionalMenuLabels(ctx context.Context, db Reader) error {
	exists, err := hasMenuLabelTable(ctx, db)
	if err != nil || !exists {
		return err
	}

	if err := validateMenuLabelColumns(ctx, db); err != nil {
		return fmt.Errorf("invalid catalog food_menu_labels columns: %w", err)
	}

	var uniqueFoodID bool
	err = db.QueryRowContext(ctx, `
SELECT EXISTS (
  SELECT 1
    FROM pragma_index_list('food_menu_labels') AS indexes
    JOIN pragma_index_info(indexes.name) AS columns
   WHERE indexes."unique" = 1 AND indexes.partial = 0
   GROUP BY indexes.name
  HAVING count(*) = 1 AND max(columns.name) = 'food_id'
)
`).Scan(&uniqueFoodID)
	if err != nil {
		return fmt.Errorf("inspect catalog food_menu_labels identity: %w", err)
	}
	if !uniqueFoodID {
		return errors.New("catalog food_menu_labels requires a unique food_id")
	}

	var invalidFoodID string
	err = db.QueryRowContext(ctx, `
SELECT labels.food_id
  FROM food_menu_labels labels
  LEFT JOIN food ON food.id = labels.food_id COLLATE BINARY
 WHERE food.id IS NULL
    OR typeof(labels.food_id) != 'text'
    OR (labels.cuisine IS NOT NULL AND typeof(labels.cuisine) != 'text')
    OR (labels.ingredients IS NOT NULL AND typeof(labels.ingredients) != 'text')
    OR (labels.spice_level IS NOT NULL AND labels.spice_level COLLATE BINARY NOT IN ('辣','不辣','未知','不适用'))
 LIMIT 1
`).Scan(&invalidFoodID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil
	case err != nil:
		return fmt.Errorf("inspect catalog food_menu_labels values: %w", err)
	default:
		return fmt.Errorf("invalid catalog food_menu_labels values for food_id %q", invalidFoodID)
	}
}

func validateMenuLabelColumns(ctx context.Context, db Reader) error {
	rows, err := db.QueryContext(ctx, "PRAGMA table_info(food_menu_labels)")
	if err != nil {
		return err
	}
	defer rows.Close()

	required := []string{"food_id", "cuisine", "ingredients", "spice_level"}
	present := make(map[string]bool, len(required))
	for rows.Next() {
		var cid, notNull, primary int
		var name, columnType string
		var defaultValue sql.NullString
		if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &primary); err != nil {
			return err
		}
		if !slices.Contains(required, name) {
			continue
		}
		if !strings.EqualFold(columnType, "TEXT") {
			return fmt.Errorf("%s must be TEXT", name)
		}
		if name == "food_id" && notNull != 1 {
			return errors.New("food_id must be non-null")
		}
		present[name] = true
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, name := range required {
		if !present[name] {
			return fmt.Errorf("missing required column %s", name)
		}
	}
	return nil
}

// ReadMenuLabels reads each unique requested food ID in bounded batches. A missing
// table or row yields unknown labels. The caller supplies only visible, selected IDs.
func ReadMenuLabels(ctx context.Context, db Reader, foodIDs []string) (map[string]MenuLabels, error) {
	labels := make(map[string]MenuLabels, len(foodIDs))
	ids := make([]string, 0, len(foodIDs))
	for _, id := range foodIDs {
		if _, exists := labels[id]; !exists {
			ids = append(ids, id)
			labels[id] = UnknownMenuLabels()
		}
	}
	if len(ids) == 0 {
		return labels, nil
	}
	exists, err := hasMenuLabelTable(ctx, db)
	if err != nil {
		return nil, err
	}
	if !exists {
		return labels, nil
	}

	const batchSize = 100
	for batch := range slices.Chunk(ids, batchSize) {
		if err := readMenuLabelBatch(ctx, db, batch, labels); err != nil {
			return nil, fmt.Errorf("read catalog food_menu_labels: %w", err)
		}
	}
	return labels, nil
}

func readMenuLabelBatch(ctx context.Context, db Reader, ids []string, labels map[string]MenuLabels) error {
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := db.QueryContext(ctx, `
SELECT food_id, cuisine, ingredients, spice_level
  FROM food_menu_labels
 WHERE food_id COLLATE BINARY IN (`+strings.Repeat("?,", len(args)-1)+`?)`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var foodID string
		var cuisine, ingredients, spiceLevel sql.NullString
		if err := rows.Scan(&foodID, &cuisine, &ingredients, &spiceLevel); err != nil {
			return err
		}
		labels[foodID] = MenuLabels{
			Cuisine:     menuLabel(cuisine),
			Ingredients: menuLabel(ingredients),
			SpiceLevel:  menuLabel(spiceLevel),
		}
	}
	return rows.Err()
}
