package menu

import (
	"context"
	"database/sql"
	"strings"
)

// LookupDish reads published menu entries by literal name or alias. Hours, budgets
// and personal preferences apply to recommendations, not to a catalog question.
// fullName is the wording from the question; name may omit a question particle.
// When allowPartial is false only published names or aliases can match.
func LookupDish(ctx context.Context, db *sql.DB, fullName, name string, allowPartial bool, limit int) ([]Detail, error) {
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
 WHERE f.active=1 AND r.active=1 AND f.review_hold=0
 AND EXISTS (SELECT 1 FROM json_each(f.variants_json) v WHERE v.value->>'active'=1)
 ORDER BY m.exact DESC,r.name,r.id,f.name,f.id LIMIT ?4`,
		strings.ReplaceAll(fullName, "＋", "+"), strings.ReplaceAll(name, "＋", "+"), allowPartial, limit)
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
