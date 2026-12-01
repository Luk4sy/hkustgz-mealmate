package runs

import (
	"bytes"
	"encoding/json"
	"slices"
	"testing"
)

func TestCatalogDialogueRejectsMalformedFields(t *testing.T) {
	const valid = `{"code":"budget_base_missing","source_input_seq":1}`
	for _, tc := range []struct{ name, raw string }{
		{"null", "null"},
		{"duplicate object", valid + `,"dialogue":` + valid},
		{"duplicate code", `{"code":"budget_base_missing","code":"budget_conflict","source_input_seq":1}`},
		{"duplicate sequence", `{"code":"budget_base_missing","source_input_seq":1,"source_input_seq":2}`},
		{"fractional sequence", `{"code":"budget_base_missing","source_input_seq":1.5}`},
		{"noncanonical key", `{"Code":"budget_base_missing","source_input_seq":1}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := []byte(`{"kind":"clarify","locale":"zh-CN","dialogue":` + tc.raw + "}")
			if _, err := parseCatalogFinish(raw); err != rejectCatalog("invalid_arguments") {
				t.Fatalf("malformed dialogue yielded %v", err)
			}
		})
	}
}

func TestCatalogDialogueRequiresReceivedInput(t *testing.T) {
	run := newCatalogFixture(t).newRun(t, "student")
	step, err := run.worker.BeginModel(t.Context(), run.inputs, "invocation-"+run.worker.id)
	if err != nil {
		t.Fatal(err)
	}
	if err := run.worker.checkCatalogInput(t.Context(), step.Rev, 1); err != rejectCatalog("invalid_arguments") {
		t.Fatalf("input dispatched without a model response yielded %v", err)
	}
	if err := run.worker.ResponseReceived(t.Context(), step); err != nil {
		t.Fatal(err)
	}
	if err := run.worker.checkCatalogInput(t.Context(), step.Rev, 1); err != nil {
		t.Fatalf("input with a model response rejected: %v", err)
	}
}

func TestCatalogRestaurantExclusionAtomicReplay(t *testing.T) {
	fixture := newCatalogFixture(t)
	previous := fixture.newRun(t, "student")
	first := previous.call(t, "search_restaurants", `{"purpose":"recommend","restaurant_ids":["r1"],"changes":[{"field":"restaurant_id","op":"set","value":"r1","source_input_seq":1}]}`)
	expectStatus(t, first, "ok", "")
	expectStatus(t, previous.call(t, "finish", finishSelection(t, first.ID, contractEntityRef{RestaurantID: "r1"})), "ok", "")
	run := fixture.newRunInConversation(t, "student", previous.conversationID)

	const exclude = `{"field":"excluded_restaurant_ids","op":"set","value":"previous_recommendation_restaurant","source_input_seq":1}`
	conflict := run.call(t, "search_dishes", `{"purpose":"recommend","changes":[{"field":"max_price_fen","op":"set","value":1500,"source_input_seq":1},`+exclude+`]}`)
	expectStatus(t, conflict, "not_executed", "invalid_arguments")
	expectObservationCount(t, run, 0)
	state, err := run.worker.catalogConstraints(t.Context(), fixture.digest)
	if err != nil || state.Version != 0 || state.Conditions.RestaurantID != "r1" ||
		state.Conditions.MaxPrice != nil || len(state.Conditions.ExcludedRestaurantIDs) != 0 {
		t.Fatalf("rejected batch changed the inherited state: %+v, %v", state, err)
	}

	args := `{"purpose":"discover","restaurant_ids":["r2"],"changes":[` + exclude + `,{"field":"restaurant_id","op":"clear","source_input_seq":1}]}`
	call := run.proposal(t, "search_restaurants", args)
	applied, err := run.execute(t, call)
	if err != nil {
		t.Fatal(err)
	}
	expectStatus(t, applied, "ok", "")
	replayed, err := run.execute(t, call)
	if err != nil || !bytes.Equal(replayed.raw, applied.raw) {
		t.Fatalf("same Call ID replay differed: %s, %v", replayed.raw, err)
	}
	changed := call
	changed.Args = json.RawMessage(`{"purpose":"discover"}`)
	rejected, err := run.execute(t, changed)
	if err != nil {
		t.Fatal(err)
	}
	expectStatus(t, rejected, "not_executed", "call_id_conflict")
	expectObservationCount(t, run, 1)
	state, err = run.worker.catalogConstraints(t.Context(), fixture.digest)
	if err != nil || state.Version != 1 || state.Conditions.RestaurantID != "" ||
		!slices.Equal(state.Conditions.ExcludedRestaurantIDs, []string{"r1"}) {
		t.Fatalf("replay changed the committed state: %+v, %v", state, err)
	}

	expectStatus(t, run.call(t, "search_restaurants", args), "ok", "")
	state, err = run.worker.catalogConstraints(t.Context(), fixture.digest)
	if err != nil || state.Version != 2 || !slices.Equal(state.Conditions.ExcludedRestaurantIDs, []string{"r1"}) {
		t.Fatalf("a distinct Call ID duplicated the restaurant: %+v, %v", state, err)
	}
	expectObservationCount(t, run, 2)
	var history int
	err = fixture.manager.db.QueryRowContext(t.Context(), "SELECT count(*) FROM v2_constraint_change_audit WHERE run_id=?", run.worker.id).Scan(&history)
	if err != nil || history != 2 {
		t.Fatalf("expected one audit per accepted batch, got %d: %v", history, err)
	}
}
