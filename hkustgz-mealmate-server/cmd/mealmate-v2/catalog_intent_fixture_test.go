package main

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	rt "github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runtime"
	"trpc.group/trpc-go/trpc-agent-go/model"
)

// Adapt the older scripted provider outputs to the current tool schema. This
// helper lives in the model fixture. The service still verifies every proposal.
func catalogFixtureArgs(t *testing.T, request *model.Request, tool, wire string, declared *int) string {
	t.Helper()
	if tool != "search_dishes" && tool != "search_restaurants" {
		return wire
	}
	var args map[string]json.RawMessage
	if json.Unmarshal([]byte(wire), &args) != nil || args == nil || args["intent"] != nil {
		return wire
	}
	var input rt.Input
	for _, message := range request.Messages {
		if message.Role != model.RoleUser {
			continue
		}
		var current rt.Input
		if json.Unmarshal([]byte(message.Content), &current) == nil && current.Ticket != "" && current.Seq >= input.Seq {
			input = current
		}
	}
	if input.Seq == 0 || *declared == input.Seq {
		return wire
	}
	var changes []preferenceChange
	if args["changes"] != nil && json.Unmarshal(args["changes"], &changes) != nil {
		return wire
	}
	var purpose string
	_ = json.Unmarshal(args["purpose"], &purpose)
	if tool == "search_restaurants" && purpose == "discover" && len(changes) == 0 {
		return wire
	}
	intent := remediationIntent{Kind: "recommend", Seq: input.Seq, Clauses: []remediationClause{}}
	if purpose == "discover" && (len(changes) == 0 ||
		tool == "search_restaurants" && len(changes) == 1 && changes[0].Field == "food_id") {
		intent.Kind = "fact"
	}
	var kept []preferenceChange
	for _, change := range changes {
		if change.Field == "max_price_fen" && change.Op == "set" {
			amount, ok := change.Value.(float64)
			if !ok {
				return wire
			}
			budget := int64(amount)
			intent.Budget = &remediationBudget{Op: "lte", Amount: &budget, Quote: input.Text}
			if input.Text == preferenceRelativeBudget {
				intent.Budget = &remediationBudget{Op: "raise", Delta: remediationFen(200), Ceiling: remediationFen(1800), Quote: input.Text}
			}
			if input.Text == "不到15块，找一份正餐。" {
				intent.Budget.Op, intent.Budget.Amount = "lt", remediationFen(1500)
			}
			continue
		}
		kind := map[string]string{"q": "dish_keyword", "restaurant_id": "restaurant", "food_id": "food", "at": "meal_time",
			"category": "category", "excluded_food_ids": "replace_batch", "excluded_restaurant_ids": "exclude_previous_restaurant"}[change.Field]
		value := fmt.Sprint(change.Value)
		if change.Op == "clear" {
			kind = map[string]string{"q": "clear_dish_query", "restaurant_id": "clear_restaurant", "food_id": "clear_food",
				"at": "clear_meal_time", "category": "clear_category"}[change.Field]
			value = change.Field
		}
		if kind != "" {
			intent.Clauses = append(intent.Clauses, remediationClause{kind, value, "hard", input.Text})
		}
		if intent.Kind != "fact" {
			kept = append(kept, change)
		}
	}
	if len(kept) != 0 {
		args["changes"] = []byte(slice3Encode(t, kept))
	} else {
		delete(args, "changes")
	}
	args["intent"] = []byte(slice3Encode(t, intent))
	*declared = input.Seq
	return slice3Encode(t, args)
}

// The existing table requires a positive row version. A successful
// clarification may insert private pending metadata without a business change.
func requireClarificationUnchangedState(t *testing.T, run *slice3Run) {
	t.Helper()
	if saved, _ := preferenceState(t, run); saved.Version == 0 {
		requirePreferenceChanges(t, run, 0)
		return
	}
	requirePendingMetadataOnly(t, run, true)
}

func requirePendingMetadataOnly(t *testing.T, run *slice3Run, wantPending bool) {
	t.Helper()
	saved, changes := preferenceState(t, run)
	db := run.fixture.service.runtimeDB
	var actual, inherited []byte
	if err := db.QueryRowContext(t.Context(), `
SELECT state_json, COALESCE((
 SELECT prior.state_json FROM v2_run p
 JOIN v2_recommendation_result prior_result ON prior_result.run_id=p.id
 JOIN v2_constraint_state prior ON prior.run_id=p.id
 WHERE p.conversation=current_run.conversation AND p.status='completed'
   AND p.rowid<current_run.rowid AND prior_result.catalog_sha256=result.catalog_sha256
 ORDER BY p.rowid DESC LIMIT 1
), '{}')
FROM v2_run current_run JOIN v2_constraint_state s ON s.run_id=current_run.id
JOIN v2_recommendation_result result ON result.run_id=current_run.id
WHERE current_run.id=?`, run.id).Scan(&actual, &inherited); err != nil {
		t.Fatal(err)
	}
	actualState := slice3Decode[map[string]any](t, actual)
	inheritedState := slice3Decode[map[string]any](t, inherited)
	if saved.Version != 1 || len(changes) != 0 || (actualState["pending_intent"] != nil) != wantPending {
		t.Fatalf("clarification wrote more than private pending metadata: state=%s audit=%v", actual, changes)
	}
	delete(actualState, "pending_intent")
	delete(inheritedState, "pending_intent")
	if actualState["max_price_fen"] == nil && inheritedState["max_price_fen"] == nil {
		delete(actualState, "max_price_fen")
		delete(inheritedState, "max_price_fen")
	}
	if !reflect.DeepEqual(actualState, inheritedState) {
		t.Fatalf("pending clarification changed the established conditions: got %v, want %v", actualState, inheritedState)
	}
}
