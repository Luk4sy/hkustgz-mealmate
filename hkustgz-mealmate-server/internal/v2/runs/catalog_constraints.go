package runs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/catalog"
)

type catalogFilterInput struct {
	Q            string `json:"q,omitempty"`
	RestaurantID string `json:"restaurant_id,omitempty"`
	Category     string `json:"category,omitempty"`
	MaxPrice     *int64 `json:"max_price_fen"`
	At           string `json:"at,omitempty"`
}

type catalogConditions struct {
	catalogFilterInput
	FoodID                string   `json:"food_id,omitempty"`
	ExcludedFoodIDs       []string `json:"excluded_food_ids,omitempty"`
	ExcludedRestaurantIDs []string `json:"excluded_restaurant_ids,omitempty"`
}

type catalogChange struct {
	Field string          `json:"field"`
	Op    string          `json:"op"`
	Value json.RawMessage `json:"value,omitempty"`
	Seq   int             `json:"source_input_seq"`
}

type catalogConstraintState struct {
	Conditions catalogConditions
	Version    int
	Pending    []catalogPendingClause
}

type catalogStoredConditions struct {
	catalogConditions
	Pending []catalogPendingClause `json:"pending_intent,omitempty"`
}

type catalogSearchArgs struct {
	Purpose string                `json:"purpose"`
	Filter  catalogFilterInput    `json:"filter"`
	Changes []catalogChange       `json:"changes"`
	Cursor  *string               `json:"cursor"`
	Limit   *int                  `json:"limit"`
	Intent  *catalogIntentRequest `json:"intent,omitempty"`
}

type catalogRestaurantSearchArgs struct {
	catalogSearchArgs
	RestaurantIDs []string `json:"restaurant_ids"`
}

func parseScheduleTime(input string) (time.Time, error) {
	if input == "" {
		return time.Time{}, nil
	}
	return time.Parse(time.RFC3339, input)
}

func (f catalogConditions) filter(recommend bool) catalog.Filter {
	at, _ := parseScheduleTime(f.At)
	return catalog.Filter{
		RestaurantID: f.RestaurantID, FoodID: f.FoodID, Category: f.Category, Keyword: f.Q,
		MaxPriceFen: f.MaxPrice, At: at, RecommendationsOnly: recommend,
	}
}

func (l *live) catalogConstraints(ctx context.Context, digest string) (catalogConstraintState, error) {
	return l.readCatalogConstraints(ctx, l.m.db, digest)
}

func (l *live) readCatalogConstraints(ctx context.Context, reader catalog.Reader, digest string) (catalogConstraintState, error) {
	var state catalogConstraintState
	var data, priorDigest string
	err := reader.QueryRowContext(ctx, "SELECT version,state_json FROM v2_constraint_state WHERE run_id=?", l.id).
		Scan(&state.Version, &data)
	inherited := errors.Is(err, sql.ErrNoRows)
	if inherited {
		// Task changes commit with the executing Observation. Their lifetime
		// is independent from the outcome of the prior Run.
		err = reader.QueryRowContext(ctx, `
SELECT s.state_json,
       COALESCE(json_extract(s.state_json,'$.catalog_sha256'), p.catalog_sha256,
         (SELECT o.catalog_sha256 FROM v2_catalog_observation o
          WHERE o.run_id=prior.id AND o.constraint_version=s.version ORDER BY o.rowid DESC LIMIT 1), '')
FROM v2_run current JOIN v2_conversation c ON c.id=current.conversation
JOIN v2_run prior ON prior.conversation=c.id AND prior.rowid<current.rowid AND prior.status<>'running'
JOIN v2_constraint_state s ON s.run_id=prior.id
LEFT JOIN v2_recommendation_result p ON p.run_id=prior.id
WHERE current.id=? AND c.owner=? ORDER BY prior.rowid DESC LIMIT 1`, l.id, l.owner).Scan(&data, &priorDigest)
		if errors.Is(err, sql.ErrNoRows) {
			return state, nil
		}
	}
	if err != nil {
		return state, err
	}
	var saved catalogStoredConditions
	if err := json.Unmarshal([]byte(data), &saved); err != nil {
		return state, err
	}
	if inherited && priorDigest != digest {
		// Exclusions were derived from items published against the prior
		// Catalog. Current searches validate explicit restaurant and food
		// restrictions against the current Catalog before returning evidence.
		saved.ExcludedFoodIDs = nil
		saved.ExcludedRestaurantIDs = nil
	}
	state.Conditions, state.Pending = saved.catalogConditions, saved.Pending
	return state, nil
}

// A trusted recommendation or committed change may establish an unrestricted
// task. Evidence before the latest rejected scope change cannot establish it.
// correctingScope exempts only a matching retry in the same input revision.
func (l *live) hasCatalogReplacementBasis(ctx context.Context, rev int, correctingScope string) (bool, error) {
	var exists bool
	err := l.m.db.QueryRowContext(ctx, `
WITH task_runs AS (
 SELECT prior.id, prior.rowid AS run_order
 FROM v2_run current JOIN v2_conversation c ON c.id=current.conversation
 JOIN v2_run prior ON prior.conversation=c.id
 WHERE current.id=?1 AND c.owner=?2
   AND (prior.id=current.id OR (prior.rowid<current.rowid AND prior.status<>'running'))
), boundary AS (
 SELECT r.run_order, p.input_seq
 FROM task_runs r JOIN v2_catalog_pending_addition p ON p.run_id=r.id
 WHERE p.kind=?4 AND (r.id<>?1 OR p.input_seq<=?3)
   AND NOT (r.id=?1 AND p.input_seq=?3 AND p.code=?5)
 ORDER BY r.run_order DESC, p.input_seq DESC LIMIT 1
)
SELECT EXISTS (
 SELECT 1 FROM task_runs r JOIN v2_catalog_observation o ON o.run_id=r.id
 WHERE (r.id<>?1 OR o.input_rev<?3)
   AND o.tool IN ('search_dishes','search_restaurants')
   AND (json_extract(o.scope_json,'$.purpose')='recommend' OR EXISTS (
     SELECT 1 FROM v2_constraint_change_audit a
     WHERE a.run_id=o.run_id AND a.version=o.constraint_version AND a.input_rev=o.input_rev
   ))
   AND NOT EXISTS (
     SELECT 1 FROM boundary b
     WHERE b.run_order>r.run_order OR (b.run_order=r.run_order AND b.input_seq>=o.input_rev)
   )
)`, l.id, l.owner, rev, catalogTaskBoundaryKind, correctingScope).Scan(&exists)
	return exists, err
}

func (l *live) checkCatalogInput(ctx context.Context, rev, seq int) error {
	if seq < 1 || seq > rev {
		return rejectCatalog("invalid_arguments")
	}
	var received bool
	err := l.m.db.QueryRowContext(ctx, `
SELECT EXISTS(SELECT 1 FROM v2_input WHERE run_id=? AND seq=? AND state='response_received')`, l.id, seq).Scan(&received)
	if err != nil {
		return err
	}
	if !received {
		return rejectCatalog("invalid_arguments")
	}
	return nil
}

func (l *live) stageCatalogChanges(ctx context.Context, state catalogConstraintState, rev int, digest string, changes []catalogChange) (catalogConstraintState, int, error) {
	next := state
	var latestSource int
	fields := make(map[string]bool, len(changes))
	for _, change := range changes {
		if fields[change.Field] {
			return state, 0, rejectCatalog("invalid_arguments")
		}
		fields[change.Field] = true
		if err := l.checkCatalogInput(ctx, rev, change.Seq); err != nil {
			return state, 0, err
		}
		switch change.Field {
		case "excluded_food_ids":
			if change.Op != "set" || string(change.Value) != `"previous_recommendations"` {
				return state, 0, rejectCatalog("invalid_arguments")
			}
			excluded, err := l.previousCatalogFoods(ctx, digest)
			if err != nil {
				return state, 0, err
			}
			next.Conditions.ExcludedFoodIDs = excluded
		case "excluded_restaurant_ids":
			var source string
			if change.Op != "set" || json.Unmarshal(change.Value, &source) != nil || source != "previous_recommendation_restaurant" {
				return state, 0, rejectCatalog("invalid_arguments")
			}
			restaurant, err := l.previousCatalogRestaurant(ctx, digest)
			if err != nil {
				return state, 0, err
			}
			if excluded := next.Conditions.ExcludedRestaurantIDs; !slices.Contains(excluded, restaurant) {
				next.Conditions.ExcludedRestaurantIDs = append(slices.Clone(excluded), restaurant)
			}
		default:
			if err := applyCatalogChange(&next.Conditions, change); err != nil {
				return state, 0, err
			}
		}
		latestSource = max(latestSource, change.Seq)
	}
	if latestSource != 0 {
		if slices.Contains(next.Conditions.ExcludedRestaurantIDs, next.Conditions.RestaurantID) {
			return state, 0, rejectCatalog("invalid_arguments")
		}
		next.Version++
	}
	return next, latestSource, nil
}

func applyCatalogChange(state *catalogConditions, change catalogChange) error {
	switch change.Op {
	case "clear":
		if len(change.Value) != 0 {
			return rejectCatalog("invalid_arguments")
		}
	case "set":
		if len(change.Value) == 0 || string(change.Value) == "null" {
			return rejectCatalog("invalid_arguments")
		}
	default:
		return rejectCatalog("invalid_arguments")
	}

	if change.Field == "max_price_fen" {
		state.MaxPrice = nil
		if change.Op == "set" {
			var value int64
			if json.Unmarshal(change.Value, &value) != nil || value < 0 {
				return rejectCatalog("invalid_arguments")
			}
			state.MaxPrice = &value
		}
		return nil
	}
	var target *string
	switch change.Field {
	case "restaurant_id":
		target = &state.RestaurantID
	case "food_id":
		target = &state.FoodID
	case "category":
		target = &state.Category
	case "q":
		target = &state.Q
	case "at":
		target = &state.At
	default:
		return rejectCatalog("invalid_arguments")
	}
	*target = ""
	if change.Op == "clear" {
		return nil
	}
	if json.Unmarshal(change.Value, target) != nil || strings.TrimSpace(*target) == "" {
		return rejectCatalog("invalid_arguments")
	}
	*target = strings.TrimSpace(*target)
	if change.Field == "at" {
		at, err := parseScheduleTime(*target)
		if err != nil {
			return rejectCatalog("invalid_arguments")
		}
		*target = at.UTC().Format(time.RFC3339Nano)
	}
	return nil
}

func (l *live) saveCatalogChanges(ctx context.Context, tx *sql.Tx, state catalogConstraintState, rev, source int, changes []catalogChange) error {
	values, err := json.Marshal(catalogStoredConditions{state.Conditions, state.Pending})
	if err != nil {
		return err
	}
	audit, err := json.Marshal(changes)
	if err != nil {
		return err
	}
	var matches bool
	if err := tx.QueryRowContext(ctx, `
SELECT EXISTS(SELECT 1 FROM v2_run r WHERE r.id=? AND r.status='running'
 AND r.accepted_rev=? AND r.applied_rev=?
 AND COALESCE((SELECT version FROM v2_constraint_state WHERE run_id=r.id),0)=?)`,
		l.id, rev, rev, state.Version-1).Scan(&matches); err != nil {
		return err
	}
	if !matches {
		return rejectCatalog("input_changed")
	}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO v2_constraint_state(run_id,version,updated_input_seq,state_json) VALUES(?,?,?,?)
ON CONFLICT(run_id) DO UPDATE SET version=excluded.version,updated_input_seq=excluded.updated_input_seq,state_json=excluded.state_json`,
		l.id, state.Version, source, string(values)); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO v2_constraint_change_audit(run_id,version,input_rev,changes_json) VALUES(?,?,?,?)",
		l.id, state.Version, rev, string(audit))
	return err
}

// saveCatalogPending writes metadata inside the caller's guarded transaction.
// A metadata-only row needs a positive physical version but no change audit.
func (l *live) saveCatalogPending(ctx context.Context, tx *sql.Tx, digest string, version, seq int, state *catalogStoredConditions) error {
	values, err := json.Marshal(struct {
		*catalogStoredConditions
		CatalogSHA256 string `json:"catalog_sha256,omitempty"`
	}{state, digest})
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `
INSERT INTO v2_constraint_state(run_id,version,updated_input_seq,state_json) VALUES(?,?,?,?)
ON CONFLICT(run_id) DO UPDATE SET state_json=excluded.state_json`,
		l.id, max(1, version), seq, string(values))
	return err
}

func narrowCatalogFilter(state catalogConditions, filter catalogFilterInput) (catalogConditions, error) {
	if filter.MaxPrice != nil {
		if *filter.MaxPrice < 0 {
			return state, rejectCatalog("invalid_arguments")
		}
		if state.MaxPrice == nil || *filter.MaxPrice < *state.MaxPrice {
			state.MaxPrice = filter.MaxPrice
		}
	}
	if filter.At != "" {
		at, err := parseScheduleTime(filter.At)
		if err != nil {
			return state, rejectCatalog("invalid_arguments")
		}
		filter.At = at.UTC().Format(time.RFC3339Nano)
	}
	for _, field := range []struct {
		confirmed *string
		requested string
	}{
		{&state.RestaurantID, filter.RestaurantID},
		{&state.Category, filter.Category},
		{&state.At, filter.At},
	} {
		value := strings.TrimSpace(field.requested)
		if value == "" {
			continue
		}
		if *field.confirmed != "" && *field.confirmed != value {
			return state, rejectCatalog("invalid_arguments")
		}
		*field.confirmed = value
	}
	q := strings.ToLower(strings.TrimSpace(filter.Q))
	prior := strings.ToLower(state.Q)
	switch {
	case q == "":
		state.Q = prior
	case strings.Contains(q, prior):
		state.Q = q
	case strings.Contains(prior, q):
		state.Q = prior
	default:
		return state, rejectCatalog("invalid_arguments")
	}
	return state, nil
}

func normalizeRestaurantIDs(ids []string) ([]string, error) {
	normalized := slices.Clone(ids)
	for _, id := range normalized {
		if id == "" || strings.TrimSpace(id) != id {
			return nil, rejectCatalog("invalid_arguments")
		}
	}
	slices.Sort(normalized)
	return slices.Compact(normalized), nil
}
