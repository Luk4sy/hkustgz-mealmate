package runs

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"testing"

	rt "github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runtime"
)

const budgetSearch = `{"purpose":"recommend","filter":{"q":"牛肉饭"},"changes":[{"field":"max_price_fen","op":"set","value":1500,"source_input_seq":1}]}`
const observedDishSearch = `{"purpose":"recommend","filter":{"q":"牛肉饭","restaurant_id":"r1"},"limit":1}`

type persistedCatalogObservation struct {
	RunID, CallID, Tool, ArgsSHA, CatalogSHA, Status string
	InputRev, ConstraintVersion                      int
	Data, Warnings                                   json.RawMessage
}

func readCatalogObservation(t *testing.T, fixture *catalogFixture, id string) persistedCatalogObservation {
	t.Helper()
	if id == "" {
		t.Fatal("executed tool did not issue a durable Observation ID")
	}
	var got persistedCatalogObservation
	var data, warnings string
	err := fixture.manager.db.QueryRowContext(t.Context(), `
SELECT run_id, call_id, tool, args_sha256, catalog_sha256, status, input_rev, constraint_version, data_json, warnings_json
FROM v2_catalog_observation WHERE id=?`, id).Scan(&got.RunID, &got.CallID, &got.Tool, &got.ArgsSHA, &got.CatalogSHA, &got.Status, &got.InputRev, &got.ConstraintVersion, &data, &warnings)
	if err != nil {
		t.Fatalf("reading durable Observation %q: %v", id, err)
	}
	got.Data, got.Warnings = json.RawMessage(data), json.RawMessage(warnings)
	return got
}

func expectObservationCount(t *testing.T, r *catalogTestRun, want int) {
	t.Helper()
	var count int
	if err := r.fixture.manager.db.QueryRowContext(t.Context(), "SELECT count(*) FROM v2_catalog_observation WHERE run_id=?", r.worker.id).Scan(&count); err != nil || count != want {
		t.Fatalf("Observation count %d, want %d: %v", count, want, err)
	}
}

func TestCatalogReceiptGenericData(t *testing.T) {
	fixture := newCatalogFixture(t)
	r := fixture.newRun(t, "student")
	first := r.call(t, "search_dishes", observedDishSearch)
	expectStatus(t, first, "ok", "")
	data := dishes(t, first)
	wantIDs(t, dishVariantIDs(data), []string{"v1"})
	if first.InputRev != 1 || first.NextCursor == nil || data.Items[0].Evidence == nil {
		t.Fatalf("receipt omitted its structured query data, evidence, or cursor: %s", first.raw)
	}
	stored := readCatalogObservation(t, fixture, first.ID)
	var observed, returned any
	decodeContractJSON(t, stored.Data, &observed)
	decodeContractJSON(t, first.Data, &returned)
	var storedWarnings []string
	decodeContractJSON(t, stored.Warnings, &storedWarnings)
	if !reflect.DeepEqual(observed, returned) || !reflect.DeepEqual(storedWarnings, first.Warnings) {
		t.Fatalf("durable Observation data and warnings differ from receipt: stored=%s warnings=%s receipt=%s", stored.Data, stored.Warnings, first.raw)
	}
}

func TestObservationBindsCatalogDigest(t *testing.T) {
	fixture := newCatalogFixture(t)
	r := fixture.newRun(t, "student")
	got := r.call(t, "search_dishes", observedDishSearch)
	expectStatus(t, got, "ok", "")
	o := readCatalogObservation(t, fixture, got.ID)
	if o.CatalogSHA != fixture.digest || o.CatalogSHA != fixtureCatalogSHA(t, fixture.sourcePath) {
		t.Fatalf("Observation stored digest %q, expected authenticated Catalog SHA-256 %q", o.CatalogSHA, fixture.digest)
	}
}

func TestObservationBindsConstraintVersion(t *testing.T) {
	fixture := newCatalogFixture(t)
	r := fixture.newRun(t, "student")
	a := r.call(t, "search_dishes", observedDishSearch)
	expectStatus(t, a, "ok", "")
	b := r.call(t, "search_dishes", budgetSearch)
	expectStatus(t, b, "ok", "")
	o1, o2 := readCatalogObservation(t, fixture, a.ID), readCatalogObservation(t, fixture, b.ID)
	if o2.ConstraintVersion != o1.ConstraintVersion+1 || o2.ConstraintVersion != dishes(t, b).Filters.Version || o1.InputRev != o2.InputRev {
		t.Fatalf("Observations lost independent constraint versions at the same input revision: %+v / %+v", o1, o2)
	}
	c := r.call(t, "search_restaurants", `{"purpose":"recommend","filter":{"category":"盖饭"},"changes":[{"field":"max_price_fen","op":"set","value":1501,"source_input_seq":1},{"field":"restaurant_id","op":"set","value":"r1","source_input_seq":1}]}`)
	expectStatus(t, c, "ok", "")
	var applied struct {
		Filters struct {
			Version int `json:"constraint_version"`
		} `json:"effective_filters"`
	}
	decodeContractJSON(t, c.Data, &applied)
	o3 := readCatalogObservation(t, fixture, c.ID)
	if o3.ConstraintVersion != o2.ConstraintVersion+1 || o3.ConstraintVersion != applied.Filters.Version || o3.InputRev != o2.InputRev {
		t.Fatalf("restaurant search did not update the shared condition state once: %+v / %+v", o2, o3)
	}
	inherited := assertBudget(t, r, `{"purpose":"recommend","filter":{"q":"牛肉饭"}}`, 1501, []string{"v1", "v1-large", "v1-free"})
	if inherited.Filters.Version != o3.ConstraintVersion {
		t.Fatalf("dish search did not inherit the restaurant search version: %+v", inherited.Filters)
	}
}

func TestObservationBindsRunCallAndRevision(t *testing.T) {
	for _, name := range []string{"persisted_binding", "unissued_call", "cross_run", "stale_revision"} {
		t.Run(name, func(t *testing.T) {
			fixture := newCatalogFixture(t)
			r := fixture.newRun(t, "student")
			call := r.proposal(t, "search_dishes", observedDishSearch)
			switch name {
			case "unissued_call":
				call.ID = "unissued"
			case "cross_run":
				r = fixture.newRun(t, "student")
				_ = r.proposal(t, "search_dishes", observedDishSearch)
			case "stale_revision":
				r.acceptInput(t)
				_ = r.proposal(t, "search_dishes", observedDishSearch)
			}
			got, err := r.execute(t, call)
			if name == "persisted_binding" {
				if err != nil {
					t.Fatal(err)
				}
				expectStatus(t, got, "ok", "")
				o := readCatalogObservation(t, fixture, got.ID)
				digest, digestErr := hex.DecodeString(o.ArgsSHA)
				if o.RunID != r.worker.id || o.CallID != call.ID || o.Tool != call.Name || o.InputRev != call.Step.Rev || digestErr != nil || len(digest) != 32 {
					t.Fatalf("invalid persisted call identity: %+v", o)
				}
				return
			}
			if err == nil {
				expectStatus(t, got, "not_executed", "")
			} else if !slices.Contains([]string{"unbound_call", "invalid_observation", "input_changed", "not_authorized"}, rt.Code(err)) {
				t.Fatalf("binding failure was not controlled: %v", err)
			}
			expectObservationCount(t, r, 0)
		})
	}
}

func TestObservationReplaySameArguments(t *testing.T) {
	fixture := newCatalogFixture(t)
	r := fixture.newRun(t, "student")
	call := r.proposal(t, "search_dishes", observedDishSearch)
	first, err := r.execute(t, call)
	if err != nil {
		t.Fatal(err)
	}
	expectStatus(t, first, "ok", "")
	readCatalogObservation(t, fixture, first.ID)
	if err := fixture.manager.db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := Open(fixture.runtimePath)
	if err != nil {
		t.Fatal(err)
	}
	fixture.manager.db = db
	call.Args = json.RawMessage(`{"limit":1, "filter":{"restaurant_id":"r1","q":"牛肉饭"},"purpose":"recommend"}`)
	again, err := r.execute(t, call)
	if err != nil {
		t.Fatal(err)
	}
	var before, after any
	decodeContractJSON(t, first.raw, &before)
	decodeContractJSON(t, again.raw, &after)
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("canonical replay differs after reopening Runtime: %s vs %s", first.raw, again.raw)
	}
	expectObservationCount(t, r, 1)
	var calls int
	if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM v2_call WHERE run_id=? AND call_id=?", r.worker.id, call.ID).Scan(&calls); err != nil || calls != 1 {
		t.Fatalf("canonical Call count %d, want 1: %v", calls, err)
	}
}

func TestObservationReplayChangedArguments(t *testing.T) {
	for _, change := range []string{"arguments", "tool"} {
		t.Run(change, func(t *testing.T) {
			fixture := newCatalogFixture(t)
			r := fixture.newRun(t, "student")
			call := r.proposal(t, "search_dishes", observedDishSearch)
			first, err := r.execute(t, call)
			if err != nil {
				t.Fatal(err)
			}
			expectStatus(t, first, "ok", "")
			if change == "arguments" {
				call.Args = json.RawMessage(`{"purpose":"recommend","limit":2}`)
			} else {
				call.Name = "search_restaurants"
			}
			got, err := r.execute(t, call)
			if err != nil {
				t.Fatal(err)
			}
			expectStatus(t, got, "not_executed", "call_id_conflict")
			expectObservationCount(t, r, 1)
			readCatalogObservation(t, fixture, first.ID)
		})
	}
}

func TestRejectedCallHasNoObservation(t *testing.T) {
	r := newCatalogFixture(t).newRun(t, "student")
	rejected := r.call(t, "search_dishes", `{"purpose":"recommend","filter":{"max_price_fen":-1}}`)
	expectStatus(t, rejected, "not_executed", "invalid_arguments")
	expectObservationCount(t, r, 0)
}

func TestEmptyQueryHasObservation(t *testing.T) {
	for _, tc := range []struct{ name, args, status string }{
		{"current_empty", `{"purpose":"recommend","filter":{"q":"不存在的菜"}}`, "empty"},
		{"stale_empty", `{"purpose":"recommend","filter":{"q":"不存在的菜"}}`, "empty"},
		{"insufficient_evidence", `{"purpose":"recommend","filter":{"restaurant_id":"r2","max_price_fen":1500}}`, "insufficient_evidence"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newCatalogFixture(t)
			r := fixture.newRun(t, "student")
			got := r.call(t, "search_dishes", tc.args)
			expectStatus(t, got, tc.status, "")
			wantIDs(t, dishVariantIDs(dishes(t, got)), nil)
			o := readCatalogObservation(t, fixture, got.ID)
			if o.Status != tc.status || o.InputRev != 1 || o.RunID != r.worker.id {
				t.Fatalf("invalid query Observation: %+v", o)
			}
			refs := fmt.Sprintf(`[{"obs_id":%q}]`, got.ID)
			if tc.name == "stale_empty" {
				r.acceptInput(t)
			}
			finish := r.call(t, "finish", fmt.Sprintf(`{"kind":"no_results","refs":%s,"locale":"zh-CN"}`, refs))
			if tc.name == "current_empty" {
				requireSuccessfulFinish(t, r, finish, "no_results")
				return
			}
			expectStatus(t, finish, "not_executed", "")
			requireNoPublication(t, r)
		})
	}
}

func assertBudget(t *testing.T, r *catalogTestRun, query string, max int64, variants []string) dishToolData {
	t.Helper()
	got := r.call(t, "search_dishes", query)
	expectStatus(t, got, "ok", "")
	data := dishes(t, got)
	wantIDs(t, dishVariantIDs(data), variants)
	if data.Filters.MaxPrice == nil || *data.Filters.MaxPrice != max {
		t.Fatalf("expected effective budget %d: %s", max, got.Data)
	}
	return data
}

func TestConstraintInheritance(t *testing.T) {
	r := newCatalogFixture(t).newRun(t, "student")
	initial := assertBudget(t, r, budgetSearch, 1500, []string{"v1", "v1-free"})
	inherited := assertBudget(t, r, `{"purpose":"recommend","filter":{"q":"牛肉饭"}}`, 1500, []string{"v1", "v1-free"})
	if inherited.Filters.Version != initial.Filters.Version {
		t.Fatal("omitting a filter changed the durable constraint version")
	}
	weaker := r.call(t, "search_dishes", `{"purpose":"recommend","filter":{"q":"牛肉饭","max_price_fen":2000}}`)
	if weaker.Status != "not_executed" {
		expectStatus(t, weaker, "ok", "")
		data := dishes(t, weaker)
		wantIDs(t, dishVariantIDs(data), []string{"v1", "v1-free"})
		if data.Filters.MaxPrice == nil || *data.Filters.MaxPrice != 1500 || data.Filters.Version != initial.Filters.Version {
			t.Fatalf("single-query filter loosened the existing budget: %s", weaker.Data)
		}
	}
	narrow := assertBudget(t, r, `{"purpose":"recommend","filter":{"q":"牛肉饭","max_price_fen":0}}`, 0, []string{"v1-free"})
	if narrow.Filters.Version != initial.Filters.Version {
		t.Fatal("a one-off narrower query persisted new constraints")
	}
	assertBudget(t, r, `{"purpose":"recommend","filter":{"q":"牛肉饭"}}`, 1500, []string{"v1", "v1-free"})
}

func TestConstraintClearRequiresExplicitOperation(t *testing.T) {
	r := newCatalogFixture(t).newRun(t, "student")
	base := assertBudget(t, r, budgetSearch, 1500, []string{"v1", "v1-free"})
	null := r.call(t, "search_dishes", `{"purpose":"recommend","filter":{"q":"牛肉饭","max_price_fen":null}}`)
	if null.Status != "not_executed" {
		expectStatus(t, null, "ok", "")
		got := dishes(t, null)
		wantIDs(t, dishVariantIDs(got), []string{"v1", "v1-free"})
		if got.Filters.MaxPrice == nil || *got.Filters.MaxPrice != 1500 || got.Filters.Version != base.Filters.Version {
			t.Fatalf("null implicitly cleared the budget: %s", null.Data)
		}
	}
	assertBudget(t, r, `{"purpose":"recommend","filter":{"q":"牛肉饭"}}`, 1500, []string{"v1", "v1-free"})
	cleared := r.call(t, "search_dishes", `{"purpose":"recommend","filter":{"q":"牛肉饭"},"changes":[{"field":"max_price_fen","op":"clear","source_input_seq":1}]}`)
	expectStatus(t, cleared, "ok", "")
	data := dishes(t, cleared)
	wantIDs(t, dishVariantIDs(data), []string{"v1", "v1-large", "v1-free"})
	if data.Filters.Version != base.Filters.Version+1 || data.Filters.MaxPrice != nil {
		t.Fatalf("explicit clear was not applied: %s", cleared.Data)
	}
}

func TestConstraintChangeInputOwnership(t *testing.T) {
	fixture := newCatalogFixture(t)
	r := fixture.newRun(t, "student")
	other := fixture.newRun(t, "another-student")
	other.acceptInput(t)
	_ = other.proposal(t, "search_dishes", observedDishSearch)
	assertBudget(t, r, budgetSearch, 1500, []string{"v1", "v1-free"})
	got := r.call(t, "search_dishes", `{"purpose":"recommend","filter":{"q":"牛肉饭"},"changes":[{"field":"max_price_fen","op":"clear","source_input_seq":2}]}`)
	expectStatus(t, got, "not_executed", "")
	expectObservationCount(t, r, 1)
	assertBudget(t, r, `{"purpose":"recommend","filter":{"q":"牛肉饭"}}`, 1500, []string{"v1", "v1-free"})
}

func TestConstraintChangeUpdatesVersionAtomically(t *testing.T) {
	fixture := newCatalogFixture(t)
	r := fixture.newRun(t, "student")
	base := assertBudget(t, r, budgetSearch, 1500, []string{"v1", "v1-free"})
	invalid := r.call(t, "search_dishes", `{"purpose":"recommend","changes":[{"field":"max_price_fen","op":"clear","source_input_seq":1},{"field":"restaurant_id","op":"set","value":42,"source_input_seq":1}]}`)
	expectStatus(t, invalid, "not_executed", "")
	current := assertBudget(t, r, `{"purpose":"recommend","filter":{"q":"牛肉饭"}}`, 1500, []string{"v1", "v1-free"})
	if current.Filters.Version != base.Filters.Version {
		t.Fatal("rejected changes changed the durable version")
	}
	next := assertBudget(t, r, `{"purpose":"recommend","filter":{"q":"牛肉饭"},"changes":[{"field":"max_price_fen","op":"set","value":1501,"source_input_seq":1},{"field":"restaurant_id","op":"set","value":"r1","source_input_seq":1}]}`, 1501, []string{"v1", "v1-large", "v1-free"})
	var version, seq int
	err := fixture.manager.db.QueryRowContext(t.Context(), "SELECT version,updated_input_seq FROM v2_constraint_state WHERE run_id=?", r.worker.id).Scan(&version, &seq)
	if err != nil || version != base.Filters.Version+1 || version != next.Filters.Version || seq != 1 {
		t.Fatalf("valid changes did not persist as one version and source: version=%d source=%d err=%v", version, seq, err)
	}
	var records, rev int
	var raw string
	db := fixture.manager.db
	if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM v2_constraint_change_audit WHERE run_id=?", r.worker.id).Scan(&records); err != nil || records != 2 {
		t.Fatalf("expected one audit row per applied batch and none for rejection: count=%d err=%v", records, err)
	}
	if err := db.QueryRowContext(t.Context(), "SELECT input_rev,changes_json FROM v2_constraint_change_audit WHERE run_id=? AND version=?", r.worker.id, version).
		Scan(&rev, &raw); err != nil || rev != 1 {
		t.Fatalf("constraint audit not bound to input revision: rev=%d err=%v", rev, err)
	}
	var changes []struct {
		Field string `json:"field"`
		Op    string `json:"op"`
		Seq   int    `json:"source_input_seq"`
	}
	decodeContractJSON(t, json.RawMessage(raw), &changes)
	if len(changes) != 2 || changes[0].Field != "max_price_fen" || changes[1].Field != "restaurant_id" {
		t.Fatalf("constraint audit did not preserve the applied changes: %s", raw)
	}
	for _, change := range changes {
		if change.Op != "set" || change.Seq != 1 {
			t.Fatalf("constraint audit did not preserve operation and source: %s", raw)
		}
	}
}

func TestReplacementExcludesPreviouslyRecommendedRestaurantDishes(t *testing.T) {
	fixture := newCatalogFixture(t)
	previous := fixture.newRun(t, "student")
	restaurants := previous.call(t, "search_restaurants", `{"purpose":"recommend","restaurant_ids":["r1"]}`)
	expectStatus(t, restaurants, "ok", "")
	committed := previous.call(t, "finish", finishSelection(t, restaurants.ID, contractEntityRef{RestaurantID: "r1"}))
	expectStatus(t, committed, "ok", "")
	var payload string
	if err := fixture.manager.db.QueryRowContext(t.Context(), "SELECT payload_json FROM v2_recommendation_result WHERE run_id=?", previous.worker.id).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	var shown struct {
		Items []struct {
			Representatives []contractEntityRef `json:"representatives"`
		} `json:"items"`
	}
	decodeContractJSON(t, json.RawMessage(payload), &shown)
	if len(shown.Items) != 1 || !slices.ContainsFunc(shown.Items[0].Representatives, func(ref contractEntityRef) bool { return ref.FoodID == "f1" }) {
		t.Fatalf("fixture did not publish representative dish f1: %s", payload)
	}
	current := fixture.newRunInConversation(t, previous.worker.owner, previous.conversationID)
	fresh := current.call(t, "search_dishes", `{"purpose":"recommend","filter":{"restaurant_id":"r1"},
 "changes":[{"field":"excluded_food_ids","op":"set","value":"previous_recommendations","source_input_seq":1}]}`)
	expectStatus(t, fresh, "ok", "")
	wantIDs(t, dishVariantIDs(dishes(t, fresh)), []string{"vv"})
}
