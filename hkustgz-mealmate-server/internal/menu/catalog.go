package menu

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
)

// LookupDish reads published menu entries by literal name or alias. Hours, budgets
// and personal preferences apply to recommendations, not to a catalog question.
// fullName is the wording from the question; name may omit a question particle.
// When allowPartial is false only published names or aliases can match.
func LookupDish(ctx context.Context, db menuReader, fullName, name string, allowPartial bool, limit int) ([]Detail, error) {
	return lookupDish(ctx, db, fullName, name, allowPartial, limit, "", false)
}

// DishFacts includes exact delisted entries and narrows the reading to a restaurant
// named in the question. Public catalog searches retain their active-listing filter.
func DishFacts(ctx context.Context, db *sql.DB, name, question string, limit int) ([]Detail, error) {
	items, err := lookupDish(ctx, db, name, name, false, limit, question, true)
	if err != nil || len(items) != 0 {
		return items, err
	}
	return lookupDish(ctx, db, name, name, true, limit, question, false)
}

func lookupDish(ctx context.Context, db menuReader, fullName, name string, allowPartial bool, limit int, question string, includeDelisted bool) ([]Detail, error) {
	const names = `WITH labels(food_id, label) AS (
   SELECT id, lower(replace(name,'＋','+')) FROM food
   UNION ALL
   SELECT f.id, lower(replace(a.value,'＋','+')) FROM food f, json_each(f.aliases_json) a
 ), matches AS (
   SELECT food_id, max(label IN (lower(?1),lower(?2))) AS exact FROM labels
   WHERE label IN (lower(?1),lower(?2)) OR (?3 AND instr(label,lower(?2))>0)
   GROUP BY food_id
 ) `
	rows, err := db.QueryContext(ctx, names+detailQuery+`
 JOIN matches m ON m.food_id=f.id
 WHERE (?5 OR (f.active=1 AND r.active=1 AND f.review_hold=0
 AND EXISTS (SELECT 1 FROM json_each(f.variants_json) v WHERE v.value->>'active'=1)))
 AND (?6='' OR instr(lower(?6),lower(r.name))>0 OR NOT EXISTS
   (SELECT 1 FROM restaurant named WHERE instr(lower(?6),lower(named.name))>0))
 ORDER BY m.exact DESC,r.name,r.id,f.name,f.id LIMIT ?4`,
		strings.ReplaceAll(fullName, "＋", "+"), strings.ReplaceAll(name, "＋", "+"), allowPartial, limit, includeDelisted, question)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []Detail
	for rows.Next() {
		d, err := scanDetail(rows)
		if err != nil {
			return nil, err
		}
		d.Variants, err = d.matchingVariants(nil)
		if err != nil {
			return nil, err
		}
		items = append(items, d)
	}
	return items, rows.Err()
}

// RestaurantsMentioned returns only identities explicitly named in text.
// For a completed fact answer, witnesses must also match a recorded source
// for that restaurant or for a named dish on its menu.
func RestaurantsMentioned(ctx context.Context, db *sql.DB, text string, witnesses []json.RawMessage) ([]string, error) {
	evidence, err := json.Marshal(witnesses)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `WITH evidence AS (SELECT value->>'source_id' AS id FROM json_each(?2) WHERE value->>'source_id'<>'')
SELECT r.name FROM restaurant r WHERE instr(lower(?1),lower(r.name))>0 AND (
?3 OR EXISTS (SELECT 1 FROM json_each(r.sources_json) s JOIN evidence e ON s.value->>'source_id'=e.id)
   OR EXISTS (SELECT 1 FROM food f, json_each(f.sources_json) s JOIN evidence e ON s.value->>'source_id'=e.id
     WHERE f.restaurant_id=r.id AND instr(lower(?1),lower(f.name))>0))
ORDER BY r.id LIMIT 7`, text, string(evidence), witnesses == nil)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	return names, rows.Err()
}

// MentionsDish checks literal catalog names and aliases without disclosing a
// candidate or treating a mention as evidence about a dish's ingredients.
func MentionsDish(ctx context.Context, db *sql.DB, text string) (bool, error) {
	var found bool
	err := db.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM food AS f WHERE
		(length(trim(f.name)) > 0 AND instr(lower(?1), lower(f.name)) > 0) OR EXISTS (
			SELECT 1 FROM json_each(f.aliases_json) AS a WHERE a.type='text'
			AND length(trim(a.value)) > 0 AND instr(lower(?1), lower(a.value)) > 0))`, text).Scan(&found)
	return found, err
}
