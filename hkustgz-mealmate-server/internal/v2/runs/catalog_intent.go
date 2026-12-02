package runs

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strconv"
	"strings"
)

type catalogIntentClause struct {
	Kind     string `json:"kind"`
	Value    string `json:"value"`
	Strength string `json:"strength"`
	Quote    string `json:"quote"`
}

type catalogBudgetIntent struct {
	Op      string `json:"op"`
	Amount  *int64 `json:"amount_fen,omitempty"`
	Delta   *int64 `json:"delta_fen,omitempty"`
	Ceiling *int64 `json:"ceiling_fen,omitempty"`
	Quote   string `json:"quote"`
}

type catalogIntentRequest struct {
	Kind    string                `json:"kind"`
	Seq     int                   `json:"source_input_seq"`
	Clauses []catalogIntentClause `json:"clauses"`
	Budget  *catalogBudgetIntent  `json:"budget,omitempty"`
}

type catalogPendingClause struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
	Code  string `json:"code"`
	RunID string `json:"run_id"`
	Seq   int    `json:"source_input_seq"`
}

type catalogBoundIntent struct {
	request        catalogIntentRequest
	sha            string
	pending        []catalogPendingClause
	pendingBefore  []catalogPendingClause
	cap            *int64
	applied        bool
	soft           bool
	preference     string
	restaurant     string
	budgetReadback bool
	factFood       string
}

var catalogIntentKinds = []string{
	"include_ingredient", "exclude_ingredient", "include_taste", "exclude_taste",
	"include_method", "exclude_method", "include_meal_type", "exclude_meal_type",
	"prefer_taste", "prefer_method", "prefer_meal_type", "prefer_health",
	"restaurant", "clear_restaurant", "dish_keyword", "clear_dish_query", "meal_time", "clear_meal_time",
	"category", "clear_category", "food", "clear_food", "replace_batch", "exclude_previous_restaurant", "release",
}

func catalogExactObject(raw []byte, allowed ...string) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	start, err := d.Token()
	if err != nil || start != json.Delim('{') {
		return rejectCatalog("invalid_arguments")
	}
	seen := make(map[string]bool, len(allowed))
	for d.More() {
		key, err := d.Token()
		name, ok := key.(string)
		if err != nil || !ok || seen[name] || !slices.Contains(allowed, name) {
			return rejectCatalog("invalid_arguments")
		}
		seen[name] = true
		var value json.RawMessage
		if err := d.Decode(&value); err != nil {
			return rejectCatalog("invalid_arguments")
		}
	}
	if end, err := d.Token(); err != nil || end != json.Delim('}') {
		return rejectCatalog("invalid_arguments")
	}
	return nil
}

func (i *catalogIntentRequest) UnmarshalJSON(raw []byte) error {
	if err := catalogExactObject(raw, "kind", "source_input_seq", "clauses", "budget"); err != nil {
		return err
	}
	type wire catalogIntentRequest
	if err := decodeCatalogObject(raw, (*wire)(i)); err != nil || i.Clauses == nil || len(i.Clauses) > 24 {
		return rejectCatalog("invalid_arguments")
	}
	return nil
}

func (c *catalogIntentClause) UnmarshalJSON(raw []byte) error {
	if err := catalogExactObject(raw, "kind", "value", "strength", "quote"); err != nil {
		return err
	}
	type wire catalogIntentClause
	return decodeCatalogObject(raw, (*wire)(c))
}

func (b *catalogBudgetIntent) UnmarshalJSON(raw []byte) error {
	if err := catalogExactObject(raw, "op", "amount_fen", "delta_fen", "ceiling_fen", "quote"); err != nil {
		return err
	}
	type wire catalogBudgetIntent
	return decodeCatalogObject(raw, (*wire)(b))
}

func catalogBudgetLimit(b *catalogBudgetIntent, base *int64) (*int64, string, error) {
	if b == nil {
		return nil, "", nil
	}
	switch b.Op {
	case "keep":
		if b.Amount == nil && b.Delta == nil && b.Ceiling == nil {
			return nil, "", nil
		}
	case "lt", "lte":
		if b.Amount == nil || *b.Amount < 0 || b.Delta != nil || b.Ceiling != nil {
			break
		}
		limit := *b.Amount
		if b.Op == "lt" {
			if limit == 0 {
				return nil, "budget_conflict", nil
			}
			limit--
		}
		return &limit, "", nil
	case "raise":
		if b.Amount != nil || b.Delta == nil || *b.Delta <= 0 || b.Ceiling != nil && *b.Ceiling < 0 {
			break
		}
		if base == nil {
			return nil, "budget_base_missing", nil
		}
		if b.Ceiling != nil && *b.Ceiling <= *base {
			return nil, "budget_conflict", nil
		}
		// Compare against the ceiling before addition so capped raises
		// still work when the uncapped sum would overflow.
		if b.Ceiling != nil && *b.Delta >= *b.Ceiling-*base {
			limit := *b.Ceiling
			return &limit, "", nil
		}
		if *base > math.MaxInt64-*b.Delta {
			return nil, "budget_conflict", nil
		}
		limit := *base + *b.Delta
		return &limit, "", nil
	}
	return nil, "", rejectCatalog("invalid_arguments")
}

func catalogHardDiagnostic(kind string) string {
	switch kind {
	case "include_ingredient", "exclude_ingredient":
		return "ingredients_unverified"
	case "include_taste", "exclude_taste", "include_method", "exclude_method":
		return "taste_or_method_unverified"
	case "include_meal_type", "exclude_meal_type":
		return "meal_type_unverified"
	default:
		return ""
	}
}

func (b *catalogBoundIntent) blocker() string {
	for _, clause := range b.pending {
		if clause.Code != "" {
			return clause.Code
		}
	}
	return b.preference
}

func (l *live) prepareCatalogIntent(ctx context.Context, db *sql.DB, call catalogToolCall, state catalogConstraintState, req *catalogIntentRequest) (*catalogBoundIntent, error) {
	previous := l.catalogIntent
	if req == nil {
		if previous != nil && previous.request.Seq == call.Step.Rev {
			return previous, nil
		}
		return nil, nil
	}
	if req.Seq != call.Step.Rev || req.Seq < 1 || req.Kind != "recommend" && req.Kind != "fact" {
		return nil, rejectCatalog("invalid_intent_source")
	}
	sha, err := catalogJSONDigest(req)
	if err != nil {
		return nil, err
	}
	if previous != nil && previous.request.Seq == req.Seq {
		if previous.sha != sha {
			return nil, rejectCatalog("intent_conflict")
		}
		return previous, nil
	}
	var text string
	err = l.m.db.QueryRowContext(ctx, `SELECT text FROM v2_input WHERE run_id=? AND seq=? AND state='response_received'`, l.id, req.Seq).Scan(&text)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, rejectCatalog("invalid_intent_source")
	}
	if err != nil {
		return nil, err
	}
	intent, err := l.stageCatalogIntent(state, *req, sha, text)
	if err != nil {
		return nil, err
	}
	// A sourced hard clause can survive an entity correction. Evaluate
	// entities only after every clause has passed declaration validation.
	if err := intent.resolveEntities(ctx, db); err != nil {
		return intent, err
	}
	if intent.preference != "" && intent.hasExecutableScope(state.Conditions) {
		intent.preference = ""
	}
	return intent, nil
}

func (l *live) stageCatalogIntent(state catalogConstraintState, req catalogIntentRequest, sha, text string) (*catalogBoundIntent, error) {
	pending := l.catalogPending(state.Pending, req.Seq)
	b := &catalogBoundIntent{request: req, sha: sha, pending: slices.Clone(pending), pendingBefore: pending}
	var budgetBlocked bool
	if req.Budget != nil {
		if !catalogIntentQuote(text, req.Budget.Quote) {
			return nil, rejectCatalog("invalid_intent_source")
		}
		if req.Kind == "fact" && req.Budget.Op != "keep" {
			return nil, rejectCatalog("condition_not_authorized")
		}
		limit, code, err := catalogBudgetLimit(req.Budget, state.Conditions.MaxPrice)
		if err != nil {
			return nil, err
		}
		b.cap = limit
		if req.Kind == "recommend" {
			b.budgetReadback = req.Budget.Op == "keep" && state.Conditions.MaxPrice == nil
			if !b.budgetReadback {
				b.pending = withoutCatalogBudgetBlocker(b.pending)
			}
			if code != "" {
				budgetBlocked = true
				b.pending = append(b.pending, catalogPendingClause{Kind: "budget", Code: code, RunID: l.id, Seq: req.Seq})
			}
		}
	}
	seen := make(map[string]bool, len(req.Clauses))
	for _, c := range req.Clauses {
		value := strings.TrimSpace(c.Value)
		key := c.Kind + ":" + value
		if !slices.Contains(catalogIntentKinds, c.Kind) || value == "" || seen[key] || c.Strength != "hard" && c.Strength != "soft" {
			return nil, rejectCatalog("invalid_arguments")
		}
		seen[key] = true
		if c.Kind == "replace_batch" && value != "previous_recommendations" ||
			c.Kind == "exclude_previous_restaurant" && value != "previous_recommendation_restaurant" {
			return nil, rejectCatalog("invalid_arguments")
		}
		if !catalogIntentQuote(text, c.Quote) {
			return nil, rejectCatalog("invalid_intent_source")
		}
		switch {
		case c.Kind == "release":
			if req.Kind != "recommend" || c.Strength != "hard" {
				return nil, rejectCatalog("condition_not_authorized")
			}
			eligible := func(p catalogPendingClause) bool {
				return p.Kind != "budget" && p.Kind+":"+p.Value == value && (p.RunID != l.id || p.Seq < req.Seq)
			}
			if !slices.ContainsFunc(b.pending, eligible) || slices.ContainsFunc(req.Clauses, func(other catalogIntentClause) bool {
				return other.Kind+":"+strings.TrimSpace(other.Value) == value && other.Strength == "hard"
			}) {
				return nil, rejectCatalog("condition_not_authorized")
			}
			if !budgetBlocked {
				b.pending = slices.DeleteFunc(b.pending, eligible)
			}
		case c.Strength == "soft":
			if !strings.HasPrefix(c.Kind, "prefer_") && c.Kind != "include_ingredient" {
				return nil, rejectCatalog("invalid_arguments")
			}
			b.soft = true
			if c.Kind == "prefer_health" {
				b.preference = "preference_needs_detail"
			}
		case strings.HasPrefix(c.Kind, "prefer_"):
			return nil, rejectCatalog("invalid_arguments")
		default:
			if code := catalogHardDiagnostic(c.Kind); code != "" && !slices.ContainsFunc(b.pending, func(p catalogPendingClause) bool {
				return p.Kind == c.Kind && p.Value == value
			}) {
				b.pending = append(b.pending, catalogPendingClause{Kind: c.Kind, Value: value, Code: code, RunID: l.id, Seq: req.Seq})
			}
		}
	}
	return b, nil
}

func (b *catalogBoundIntent) resolveEntities(ctx context.Context, db *sql.DB) error {
	for _, clause := range b.request.Clauses {
		if clause.Strength != "hard" {
			continue
		}
		switch {
		case clause.Kind == "restaurant":
			if b.restaurant != "" {
				return rejectCatalog("entity_conflict")
			}
			value := strings.TrimSpace(clause.Value)
			if err := validateCatalogRestaurant(ctx, db, value); err != nil {
				return err
			}
			b.restaurant = value
		case b.request.Kind == "fact" && clause.Kind == "food":
			if b.factFood != "" {
				return rejectCatalog("entity_conflict")
			}
			b.factFood = strings.TrimSpace(clause.Value)
		}
	}
	return nil
}

// Rejected searches cannot establish query evidence or commit an Intent.
// Keep independently verified hard clauses and clarification diagnostics
// separate from the binding used to authorize searches and publication.
type catalogIntentQuestion struct {
	seq     int
	code    string
	pending []catalogPendingClause
}

func withoutCatalogBudgetBlocker(pending []catalogPendingClause) []catalogPendingClause {
	return slices.DeleteFunc(slices.Clone(pending), func(c catalogPendingClause) bool { return c.Kind == "budget" })
}

func mergeCatalogPending(base, extra []catalogPendingClause) []catalogPendingClause {
	for _, c := range extra {
		if !slices.ContainsFunc(base, func(p catalogPendingClause) bool { return p.Kind == c.Kind && p.Value == c.Value }) {
			base = append(base, c)
		}
	}
	return base
}

func (l *live) catalogPending(inherited []catalogPendingClause, rev int) []catalogPendingClause {
	return mergeCatalogPending(slices.Clone(catalogPendingForRev(inherited, l.catalogIntent, rev)), l.catalogUnresolved)
}

func (l *live) noteRejectedCatalogIntent(ctx context.Context, digest string, intent *catalogBoundIntent, nextTaskScope string, err error) error {
	if intent == nil || intent == l.catalogIntent {
		return nil
	}
	blocked := intent.blocker()
	needsClarification := blocked != "" && err == rejectCatalog(blocked)
	var additions []catalogPendingClause
	for _, clause := range intent.pending {
		if clause.RunID == l.id && clause.Seq == intent.request.Seq && (clause.Kind != "budget" || needsClarification) &&
			!slices.ContainsFunc(l.catalogUnresolved, func(prior catalogPendingClause) bool {
				return prior.Kind == clause.Kind && prior.Value == clause.Value
			}) {
			additions = append(additions, clause)
		}
	}
	checkpoint := additions
	if _, rejected := err.(catalogRejection); nextTaskScope != "" && rejected {
		basis, err := l.hasCatalogReplacementBasis(ctx, intent.request.Seq, "")
		if err != nil {
			return err
		}
		if basis {
			checkpoint = append(checkpoint, catalogPendingClause{
				RunID: l.id, Seq: intent.request.Seq, Kind: catalogTaskBoundaryKind,
				Value: strconv.Itoa(intent.request.Seq), Code: nextTaskScope,
			})
		}
	}
	if err := l.checkpointCatalogPending(ctx, digest, intent.request.Seq, checkpoint); err != nil {
		return err
	}
	l.catalogUnresolved = append(l.catalogUnresolved, additions...)
	if needsClarification {
		l.catalogQuestion = &catalogIntentQuestion{intent.request.Seq, blocked, intent.pending}
	} else if len(additions) != 0 {
		l.catalogQuestion = nil
	}
	return nil
}

func catalogIntentQuote(text, quote string) bool {
	if strings.TrimSpace(quote) == "" {
		return false
	}
	pos := strings.Index(text, quote)
	return pos >= 0 && !strings.Contains(text[pos+1:], quote)
}

// An appended input can retain an unresolved constraint from the same Run,
// but cannot implicitly spend an earlier input's uncommitted release.
func catalogPendingForRev(inherited []catalogPendingClause, previous *catalogBoundIntent, rev int) []catalogPendingClause {
	if previous == nil {
		return inherited
	}
	if previous.request.Seq == rev {
		return previous.pending
	}
	pending := slices.Clone(previous.pending)
	for _, entries := range [][]catalogPendingClause{previous.pendingBefore, inherited} {
		for _, prior := range entries {
			if !slices.ContainsFunc(pending, func(current catalogPendingClause) bool {
				return current.Kind == prior.Kind && current.Value == prior.Value
			}) {
				pending = append(pending, prior)
			}
		}
	}
	return pending
}
