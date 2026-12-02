package runs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/catalog"
)

func validateCatalogRestaurant(ctx context.Context, db *sql.DB, id string) error {
	if id == "" || db == nil {
		return nil
	}
	restaurant, err := catalog.ReadRestaurant(ctx, db, id)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !restaurant.Active {
		return rejectCatalog("invalid_restaurant_id")
	}
	return err
}

// Callers reach these guards only through the Catalog tool registration. Direct
// query/settlement fixture tests still exercise the lower-level contract.
func (l *live) catalogFactScope(call catalogToolCall, state catalogConstraintState, historical bool, restaurantID, foodID string) (string, error) {
	b := l.catalogIntent
	pending := l.catalogPending(state.Pending, call.Step.Rev)
	for _, clause := range pending {
		if clause.RunID == l.id {
			return "", rejectCatalog(clause.Code)
		}
	}
	if b != nil && b.request.Seq == call.Step.Rev {
		if code := b.blocker(); code != "" && (b.request.Kind == "recommend" || b.hasLocalPending(l.id)) {
			return "", rejectCatalog(code)
		}
		if b.request.Kind == "fact" && (b.hasClause("dish_keyword", "") || b.hasClause("category", "") || b.hasClause("meal_time", "")) {
			// Exact detail tools do not verify these predicates.
			// Retain the declared scope for a supported search result.
			return "", rejectCatalog("condition_not_authorized")
		}
		if b.restaurant != "" && b.restaurant != restaurantID || b.factFood != "" && b.factFood != foodID {
			return "", rejectCatalog("entity_conflict")
		}
		return b.sha, nil
	}
	if len(pending) != 0 && !historical {
		return "", rejectCatalog(pending[0].Code)
	}
	return "", nil
}

func (b *catalogBoundIntent) matchesFactScope(rev int, sha string) bool {
	return b != nil && b.request.Kind == "fact" && b.request.Seq == rev && sha != "" && b.sha == sha
}

func (b *catalogBoundIntent) hasLocalPending(runID string) bool {
	return slices.ContainsFunc(b.pending, func(c catalogPendingClause) bool { return c.RunID == runID }) ||
		slices.ContainsFunc(b.request.Clauses, func(c catalogIntentClause) bool {
			return c.Strength == "hard" && catalogHardDiagnostic(c.Kind) != ""
		})
}

func (l *live) noteCatalogReplacement(ctx context.Context, intent *catalogBoundIntent, correctingScope string) error {
	if intent == nil || !intent.hasClause("replace_batch", "previous_recommendations") {
		return nil
	}
	if intent.request.Kind != "recommend" {
		return rejectCatalog("condition_not_authorized")
	}
	if l.catalogReplaceRev != 0 {
		l.catalogReplaceRev = intent.request.Seq
		return nil
	}
	basis, err := l.hasCatalogReplacementBasis(ctx, intent.request.Seq, correctingScope)
	if err == nil && !basis {
		l.catalogReplaceRev = intent.request.Seq
	}
	return err
}

func (l *live) prepareCatalogSearch(ctx context.Context, db *sql.DB, call catalogToolCall, q *catalogQuery, state catalogConstraintState, args catalogSearchArgs, b *catalogBoundIntent) (catalogSearchArgs, error) {
	if err := validateCatalogSearchScope(ctx, db, q, args); err != nil {
		return args, err
	}
	for _, change := range args.Changes {
		if change.Field == "excluded_food_ids" || change.Field == "excluded_restaurant_ids" {
			var value string
			if change.Op != "set" || json.Unmarshal(change.Value, &value) != nil {
				return args, rejectCatalog("invalid_arguments")
			}
		}
	}
	if b == nil || b.request.Seq != call.Step.Rev {
		if pending := l.catalogPending(state.Pending, call.Step.Rev); len(pending) != 0 {
			return args, rejectCatalog(pending[0].Code)
		}
		if l.catalogReplaceRev == call.Step.Rev || l.catalogReplaceRev != 0 && args.Purpose != "discover" {
			return args, rejectCatalog("preference_needs_detail")
		}
		if call.Name == "search_restaurants" && args.Purpose == "discover" && len(args.Changes) == 0 {
			return args, nil
		}
		return args, rejectCatalog("input_assessment_required")
	}
	if b.request.Kind == "recommend" || b.hasLocalPending(l.id) || b.preference != "" {
		if code := b.blocker(); code != "" {
			// Explicitly reading back a never-set budget may show the
			// inherited state to the model. It cannot authorize a result.
			if !b.budgetReadback || code != "budget_base_missing" || len(b.pending) != 1 || len(args.Changes) != 0 || len(b.request.Clauses) != 0 {
				return args, rejectCatalog(code)
			}
		}
	}
	if l.catalogReplaceRev == call.Step.Rev || l.catalogReplaceRev != 0 && b.request.Kind == "recommend" &&
		(b.budgetReadback || !b.hasExecutableScope(catalogConditions{})) {
		if pending := l.catalogPending(state.Pending, call.Step.Rev); len(pending) != 0 {
			return args, rejectCatalog(pending[0].Code)
		}
		return args, rejectCatalog("preference_needs_detail")
	}
	if b.request.Kind == "fact" && (args.Purpose != "discover" || len(args.Changes) != 0) {
		return args, rejectCatalog("condition_not_authorized")
	}
	q.Scope.IntentSHA = b.sha
	q.PreferenceUnknown = b.soft

	if b.restaurant != "" {
		if args.Filter.RestaurantID != "" && args.Filter.RestaurantID != b.restaurant ||
			len(q.Scope.RestaurantIDs) > 0 && !slices.Equal(q.Scope.RestaurantIDs, []string{b.restaurant}) {
			return args, rejectCatalog("entity_conflict")
		}
	}
	for _, change := range args.Changes {
		if change.Field == "restaurant_id" && b.restaurant != "" {
			var value string
			if change.Op != "set" || json.Unmarshal(change.Value, &value) != nil || strings.TrimSpace(value) != b.restaurant {
				return args, rejectCatalog("entity_conflict")
			}
		}
		if change.Seq != call.Step.Rev || !b.authorizes(change) {
			return args, rejectCatalog("condition_not_authorized")
		}
	}
	if b.soft {
		conditions := state.Conditions
		if b.request.Kind == "fact" {
			conditions = catalogConditions{}
		}
		restaurant := b.restaurant
		if restaurant == "" {
			restaurant = conditions.RestaurantID
		}
		if !b.authorizesFilter(conditions, args.Filter) ||
			q.Scope.RestaurantQ != "" && restaurant == "" ||
			len(q.Scope.RestaurantIDs) > 0 && !slices.Equal(q.Scope.RestaurantIDs, []string{restaurant}) {
			return args, rejectCatalog("condition_not_authorized")
		}
	}
	if b.cap != nil && args.Filter.MaxPrice != nil && *args.Filter.MaxPrice != *b.cap {
		return args, rejectCatalog("condition_not_authorized")
	}
	if b.cap != nil && !b.applied {
		position := 0
		if index := slices.IndexFunc(args.Changes, func(c catalogChange) bool { return c.Field == "restaurant_id" }); index >= 0 {
			position = index + 1
		}
		args.Changes = slices.Insert(slices.Clone(args.Changes), position, newCatalogAuthorizedChange("max_price_fen", *b.cap, call.Step.Rev))
		q.ApplyBudget = true
	}
	if b.restaurant != "" && b.request.Kind == "recommend" && state.Conditions.RestaurantID != b.restaurant &&
		!slices.ContainsFunc(args.Changes, func(c catalogChange) bool { return c.Field == "restaurant_id" }) {
		args.Changes = append(args.Changes, newCatalogAuthorizedChange("restaurant_id", b.restaurant, call.Step.Rev))
	}
	if b.restaurant != "" {
		args.Filter.RestaurantID = b.restaurant
	}
	return args, nil
}

func newCatalogAuthorizedChange(field string, value any, rev int) catalogChange {
	wire, _ := json.Marshal(value) // Only server-generated integers or Catalog IDs.
	return catalogChange{Field: field, Op: "set", Value: wire, Seq: rev}
}

func (b *catalogBoundIntent) hasClause(kind, value string) bool {
	return slices.ContainsFunc(b.request.Clauses, func(c catalogIntentClause) bool {
		return c.Kind == kind && c.Strength == "hard" && (value == "" || strings.TrimSpace(c.Value) == value)
	})
}

func (b *catalogBoundIntent) authorizes(change catalogChange) bool {
	var value string
	if change.Op == "set" && json.Unmarshal(change.Value, &value) != nil {
		return false
	}
	value = strings.TrimSpace(value)
	switch change.Field {
	case "q":
		return change.Op == "set" && value != "" && b.hasClause("dish_keyword", value) ||
			change.Op == "clear" && b.hasClause("clear_dish_query", "")
	case "excluded_food_ids":
		return change.Op == "set" && value == "previous_recommendations" && b.hasClause("replace_batch", value)
	case "excluded_restaurant_ids":
		return change.Op == "set" && value == "previous_recommendation_restaurant" && b.hasClause("exclude_previous_restaurant", value)
	case "restaurant_id":
		return change.Op == "set" && value != "" && b.restaurant == value ||
			change.Op == "clear" && (b.hasClause("clear_restaurant", "") || b.hasClause("exclude_previous_restaurant", "previous_recommendation_restaurant"))
	case "at":
		return change.Op == "set" && value != "" && b.hasClause("meal_time", value) ||
			change.Op == "clear" && b.hasClause("clear_meal_time", "")
	case "category":
		return change.Op == "set" && value != "" && b.hasClause("category", value) ||
			change.Op == "clear" && b.hasClause("clear_category", "")
	case "food_id":
		return change.Op == "set" && value != "" && b.hasClause("food", value) ||
			change.Op == "clear" && b.hasClause("clear_food", "")
	default:
		return false
	}
}

func (b *catalogBoundIntent) authorizesFilter(conditions catalogConditions, filter catalogFilterInput) bool {
	return (filter.Q == "" || filter.Q == conditions.Q || b.hasClause("dish_keyword", filter.Q)) &&
		(filter.Category == "" || filter.Category == conditions.Category || b.hasClause("category", filter.Category)) &&
		(filter.RestaurantID == "" || filter.RestaurantID == conditions.RestaurantID || b.restaurant == filter.RestaurantID) &&
		(filter.At == "" || filter.At == conditions.At || b.hasClause("meal_time", filter.At)) &&
		(filter.MaxPrice == nil || conditions.MaxPrice != nil && *filter.MaxPrice == *conditions.MaxPrice ||
			b.cap != nil && *filter.MaxPrice == *b.cap)
}

func validateCatalogSearchScope(ctx context.Context, db *sql.DB, q *catalogQuery, args catalogSearchArgs) error {
	ids := append(slices.Clone(q.Scope.RestaurantIDs), args.Filter.RestaurantID)
	keywords := []string{args.Filter.Q}
	for _, change := range args.Changes {
		if change.Op != "set" || change.Field != "restaurant_id" && change.Field != "q" {
			continue
		}
		var value string
		if json.Unmarshal(change.Value, &value) != nil {
			return rejectCatalog("invalid_arguments")
		}
		if change.Field == "restaurant_id" {
			ids = append(ids, strings.TrimSpace(value))
		} else {
			keywords = append(keywords, value)
		}
	}
	for _, id := range ids {
		if err := validateCatalogRestaurant(ctx, db, id); err != nil {
			return err
		}
	}
	if q.Name != "search_dishes" || db == nil {
		return nil
	}
	for _, keyword := range keywords {
		keyword = strings.TrimSpace(keyword)
		if keyword == "" {
			continue
		}
		var matchedOnlyRestaurant bool
		err := db.QueryRowContext(ctx, `
SELECT EXISTS(SELECT 1 FROM restaurant WHERE active=1 AND name=? COLLATE NOCASE)
   AND NOT EXISTS(SELECT 1 FROM food f JOIN restaurant r ON r.id=f.restaurant_id
        WHERE r.active=1 AND f.active=1 AND f.review_hold=0 AND
        (f.name=? COLLATE NOCASE OR EXISTS(SELECT 1 FROM json_each(f.aliases_json) a WHERE a.value=? COLLATE NOCASE)))`,
			keyword, keyword, keyword).Scan(&matchedOnlyRestaurant)
		if err != nil {
			return err
		}
		if matchedOnlyRestaurant {
			return rejectCatalog("restaurant_scope_required")
		}
	}
	return nil
}

func (l *live) guardCatalogFinish(ctx context.Context, state catalogConstraintState, rev int, proposal catalogFinishArgs) (*catalogBoundIntent, *catalogStoredConditions, error) {
	b := l.catalogIntent
	pending := l.catalogPending(state.Pending, rev)
	active := b != nil && b.request.Seq == rev
	var block string
	if len(pending) != 0 {
		block = pending[0].Code
	} else if active {
		block = b.preference
	}
	if question := l.catalogQuestion; question != nil && question.seq == rev && !active {
		block = question.code
		if proposal.Dialogue != nil && proposal.Dialogue.Code == question.code {
			pending = question.pending
		}
	}
	if l.catalogReplaceRev != 0 {
		if block == "" {
			block = "preference_needs_detail"
		}
		if l.catalogReplaceRev == rev && proposal.Dialogue == nil {
			return nil, nil, rejectCatalog(block)
		}
	}
	if proposal.Dialogue != nil {
		if block != "" && (proposal.Dialogue.Code != block || proposal.Dialogue.Seq != rev) {
			return nil, nil, rejectCatalog(block)
		}
	} else if block != "" {
		if slices.ContainsFunc(pending, func(clause catalogPendingClause) bool { return clause.RunID == l.id }) {
			return nil, nil, rejectCatalog(block)
		}
		if err := l.verifyIndependentCatalogFact(ctx, b, active, proposal, block); err != nil {
			return nil, nil, err
		}
	}
	if !slices.Equal(state.Pending, pending) {
		return b, &catalogStoredConditions{state.Conditions, pending}, nil
	}
	return b, nil, nil
}

func (l *live) validateCatalogFinishIntent(ctx context.Context, rev int, b *catalogBoundIntent, proposal catalogFinishArgs) error {
	if b != nil && b.request.Seq == rev && b.request.Kind == "recommend" &&
		(proposal.Kind == "search" || proposal.Kind == "detail" || proposal.Kind == "compare") {
		return rejectCatalog("condition_not_authorized")
	}
	boundFact := b != nil && b.request.Seq == rev && b.request.Kind == "fact" &&
		(proposal.Kind == "detail" || proposal.Kind == "compare")
	if proposal.Kind != "recommend" && proposal.Kind != "search" && proposal.Kind != "no_results" && len(proposal.Alternatives) == 0 && !boundFact {
		return nil
	}
	if b == nil || b.request.Seq != rev {
		return rejectCatalog("input_assessment_required")
	}
	if b.request.Kind != "recommend" && (proposal.Kind == "recommend" || len(proposal.Alternatives) != 0) {
		return rejectCatalog("condition_not_authorized")
	}
	for i, ref := range append(slices.Clone(proposal.Refs), proposal.Alternatives...) {
		o, err := l.catalogObservationForRef(ctx, ref.Observation)
		if err != nil {
			return err
		}
		if o == nil || o.Scope.IntentSHA != b.sha {
			return rejectCatalog("invalid_observation")
		}
		if i < len(proposal.Refs) && b.request.Kind == "recommend" &&
			(proposal.Kind == "recommend" || proposal.Kind == "no_results") && o.Scope.Purpose != "recommend" {
			return rejectCatalog("invalid_observation")
		}
	}
	return nil
}

// Match canonical Catalog scope values from the model's declaration against
// the executed SQL scope. This check never interprets the user's wording.
func (b *catalogBoundIntent) checkDeclaredScope(filter catalogConditions) error {
	for _, clause := range b.request.Clauses {
		if clause.Strength != "hard" {
			continue
		}
		want := strings.TrimSpace(clause.Value)
		var got string
		switch clause.Kind {
		case "dish_keyword":
			got = filter.Q
			want = strings.ToLower(want)
		case "meal_time":
			at, err := parseScheduleTime(want)
			if err != nil || at.IsZero() {
				return rejectCatalog("invalid_arguments")
			}
			actual, err := parseScheduleTime(filter.At)
			if err != nil || !at.Equal(actual) {
				return rejectCatalog("condition_not_authorized")
			}
			continue
		case "category":
			got = filter.Category
		case "food":
			got = filter.FoodID
		case "restaurant":
			got = filter.RestaurantID
		default:
			continue
		}
		if got != want {
			return rejectCatalog("condition_not_authorized")
		}
	}
	return nil
}

func (l *live) verifyIndependentCatalogFact(ctx context.Context, b *catalogBoundIntent, active bool, proposal catalogFinishArgs, block string) error {
	if len(proposal.Alternatives) != 0 || len(proposal.Refs) == 0 {
		return rejectCatalog(block)
	}
	explicit := active && b.request.Kind == "fact" && !b.hasLocalPending(l.id)
	switch proposal.Kind {
	case "detail", "compare":
		if active && !explicit {
			return rejectCatalog(block)
		}
	case "search", "no_results":
		if !explicit {
			return rejectCatalog(block)
		}
	default:
		return rejectCatalog(block)
	}
	for _, ref := range proposal.Refs {
		o, err := l.catalogObservationForRef(ctx, ref.Observation)
		if err != nil {
			return err
		}
		if o == nil || explicit && o.Scope.IntentSHA != b.sha ||
			!explicit && (o.Scope.DetailSourceID == "" || o.Tool != "get_dish_details") {
			return rejectCatalog(block)
		}
	}
	return nil
}

func validateCatalogEffectiveScope(ctx context.Context, db *sql.DB, q catalogQuery, scope catalogConditions) error {
	if db == nil {
		return nil
	}
	if scope.RestaurantID != "" && q.Name == "search_restaurants" {
		if len(q.Scope.RestaurantIDs) > 0 && !slices.Contains(q.Scope.RestaurantIDs, scope.RestaurantID) {
			return rejectCatalog("entity_conflict")
		}
		if q.Scope.RestaurantQ != "" {
			restaurant, err := catalog.ReadRestaurant(ctx, db, scope.RestaurantID)
			if err != nil {
				return err
			}
			if !strings.Contains(strings.ToLower(restaurant.Name), q.Scope.RestaurantQ) {
				return rejectCatalog("entity_conflict")
			}
		}
	}
	if scope.FoodID != "" {
		food, err := catalog.ReadFood(ctx, db, scope.FoodID)
		if errors.Is(err, sql.ErrNoRows) || err == nil && !food.Visible {
			return rejectCatalog("invalid_food_id")
		}
		if err != nil {
			return err
		}
		if scope.RestaurantID != "" && food.RestaurantID != scope.RestaurantID {
			return rejectCatalog("entity_conflict")
		}
	}
	return nil
}

func (l *live) checkDeclaredExclusions(ctx context.Context, digest string, intent *catalogBoundIntent, filter catalogConditions) error {
	if intent.hasClause("replace_batch", "previous_recommendations") {
		foods, err := l.previousCatalogFoods(ctx, digest)
		if err != nil {
			return err
		}
		for _, food := range foods {
			if !slices.Contains(filter.ExcludedFoodIDs, food) {
				return rejectCatalog("condition_not_authorized")
			}
		}
	}
	if intent.hasClause("exclude_previous_restaurant", "previous_recommendation_restaurant") {
		restaurant, err := l.previousCatalogRestaurant(ctx, digest)
		if err != nil {
			return err
		}
		if !slices.Contains(filter.ExcludedRestaurantIDs, restaurant) {
			return rejectCatalog("condition_not_authorized")
		}
	}
	return nil
}

// The normalized key tracks confirmed scope, independent of quotes and
// candidate exclusions. The key never contains user text used as provenance.
func catalogTaskScopeKey(state catalogConditions) string {
	state.ExcludedFoodIDs, state.ExcludedRestaurantIDs = nil, nil
	state.Q = strings.ToLower(state.Q)
	key, _ := catalogJSONDigest(state) // catalogConditions is JSON-serializable.
	return key
}

func (b *catalogBoundIntent) changedTaskScope(state catalogConditions) string {
	if b == nil || b.request.Kind != "recommend" {
		return ""
	}
	before := catalogTaskScopeKey(state)
	if b.cap != nil {
		state.MaxPrice = b.cap
	}
	if b.restaurant != "" {
		state.RestaurantID = b.restaurant
	}
	for _, c := range b.request.Clauses {
		if c.Strength != "hard" {
			continue
		}
		value := strings.TrimSpace(c.Value)
		switch c.Kind {
		case "clear_restaurant":
			state.RestaurantID = ""
		case "food":
			state.FoodID = value
		case "clear_food":
			state.FoodID = ""
		case "category":
			state.Category = value
		case "clear_category":
			state.Category = ""
		case "dish_keyword":
			state.Q = value
		case "clear_dish_query":
			state.Q = ""
		case "meal_time":
			if err := applyCatalogChange(&state, newCatalogAuthorizedChange("at", value, b.request.Seq)); err != nil {
				return ""
			}
		case "clear_meal_time":
			state.At = ""
		}
	}
	if after := catalogTaskScopeKey(state); after != before {
		return after
	}
	return ""
}

func (b *catalogBoundIntent) hasExecutableScope(state catalogConditions) bool {
	return state.MaxPrice != nil || b.cap != nil || b.restaurant != "" ||
		state.Category != "" && !b.hasClause("clear_category", "") ||
		state.RestaurantID != "" && !b.hasClause("clear_restaurant", "") ||
		state.FoodID != "" && !b.hasClause("clear_food", "") ||
		state.Q != "" && !b.hasClause("clear_dish_query", "") ||
		state.At != "" && !b.hasClause("clear_meal_time", "") ||
		b.hasClause("category", "") || b.hasClause("food", "") ||
		b.hasClause("dish_keyword", "") || b.hasClause("meal_time", "")
}
