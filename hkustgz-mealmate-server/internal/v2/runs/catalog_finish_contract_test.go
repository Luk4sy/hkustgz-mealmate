package runs

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	rt "github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runtime"
	"github.com/mattn/go-sqlite3"
)

func (r *catalogTestRun) observeDish(t *testing.T) catalogWireReceipt {
	t.Helper()
	got := r.call(t, "search_dishes", observedDishSearch)
	expectStatus(t, got, "ok", "")
	wantIDs(t, dishVariantIDs(dishes(t, got)), []string{"v1"})
	readCatalogObservation(t, r.fixture, got.ID)
	return got
}

func finishSelection(t *testing.T, observation string, ref contractEntityRef) string {
	t.Helper()
	entity, err := json.Marshal(ref)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf(`{"kind":"recommend","refs":[{"obs_id":%q,"entity_ref":%s}],"locale":"zh-CN"}`, observation, entity)
}

func requireNoPublication(t *testing.T, r *catalogTestRun) {
	t.Helper()
	manager := r.fixture.manager
	snapshot, err := manager.Snapshot(t.Context(), r.worker.owner, r.worker.id)
	if err != nil || snapshot.Status == "completed" || snapshot.MessageID != "" || snapshot.Text != "" {
		t.Fatalf("unverified attempt changed the public Snapshot: %+v, %v", snapshot, err)
	}
	var results int
	if err := manager.db.QueryRowContext(t.Context(), "SELECT count(*) FROM v2_recommendation_result WHERE run_id=?", r.worker.id).Scan(&results); err != nil || results != 0 {
		t.Fatalf("unpublished Run must have no recommendation row: count=%d err=%v", results, err)
	}
	events, err := manager.Events(t.Context(), r.worker.owner, r.worker.id, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range events {
		if event.Kind == "result" {
			t.Fatalf("unverified result became visible: %+v", event)
		}
		if event.Kind == "done" {
			var payload struct {
				Status string `json:"status"`
			}
			decodeContractJSON(t, json.RawMessage(event.Data), &payload)
			if payload.Status == "completed" {
				t.Fatalf("unverified completion became visible: %+v", event)
			}
		}
	}
	history, err := manager.History(t.Context(), r.worker.owner, r.conversationID)
	if err != nil {
		t.Fatal(err)
	}
	for _, message := range history {
		if message["role"] == "assistant" {
			t.Fatalf("unverified assistant message became visible: %+v", message)
		}
	}
}

func requireSuccessfulFinish(t *testing.T, r *catalogTestRun, receipt catalogWireReceipt, kind string) {
	t.Helper()
	if receipt.Status != "ok" {
		t.Fatalf("finish must return a successful wire receipt with status ok: %s", receipt.raw)
	}
	manager := r.fixture.manager
	var digest string
	var rev int
	var payload string
	err := manager.db.QueryRowContext(t.Context(), `
SELECT catalog_sha256,input_rev,payload_json FROM v2_recommendation_result WHERE run_id=?`, r.worker.id).Scan(&digest, &rev, &payload)
	if err != nil || digest != r.fixture.digest || rev != receipt.InputRev {
		t.Fatalf("missing or unbound committed recommendation: digest=%q rev=%d err=%v", digest, rev, err)
	}
	var result struct {
		Kind  string `json:"kind"`
		Text  string `json:"text"`
		Items []struct {
			Price *int64 `json:"price_fen"`
		} `json:"items"`
		Alternatives []json.RawMessage `json:"alternatives"`
	}
	decodeContractJSON(t, json.RawMessage(payload), &result)
	if result.Kind != kind || result.Items == nil || result.Text == "" {
		t.Fatalf("invalid durable %s result: %s", kind, payload)
	}
	if kind == "recommend" && (len(result.Items) != 1 || result.Items[0].Price == nil || *result.Items[0].Price != 1500) {
		t.Fatalf("result did not use the 1500-fen Catalog fact: %s", payload)
	}
	if (kind == "no_results" || kind == "clarify") && len(result.Items) != 0 {
		t.Fatalf("%s published recommendations: %s", kind, payload)
	}
	if kind == "clarify" && (result.Alternatives == nil || len(result.Alternatives) != 0) {
		t.Fatalf("clarify alternatives must be an empty array: %s", payload)
	}
	snapshot, err := manager.Snapshot(t.Context(), r.worker.owner, r.worker.id)
	if err != nil || snapshot.Status != "completed" || snapshot.MessageID == "" || snapshot.Text != result.Text {
		t.Fatalf("public Snapshot differs from durable result: %+v, %v", snapshot, err)
	}
	history, err := manager.History(t.Context(), r.worker.owner, r.conversationID)
	if err != nil || len(history) < 2 {
		t.Fatalf("committed assistant message missing from history: %v, %v", history, err)
	}
	last := history[len(history)-1]
	if last["id"] != snapshot.MessageID || last["role"] != "assistant" || last["text"] != snapshot.Text {
		t.Fatalf("history does not share the committed result: %v", last)
	}
	events, err := manager.Events(t.Context(), r.worker.owner, r.worker.id, 0)
	if err != nil || len(events) < 2 {
		t.Fatalf("missing committed result/done events: %v, %v", events, err)
	}
	var terminals []string
	for _, ev := range events {
		if ev.Kind == "result" || ev.Kind == "done" {
			terminals = append(terminals, ev.Kind)
		}
	}
	wantIDs(t, terminals, []string{"result", "done"})
	var done struct {
		Status string `json:"status"`
	}
	decodeContractJSON(t, json.RawMessage(events[len(events)-1].Data), &done)
	if events[len(events)-1].Kind != "done" || done.Status != "completed" {
		t.Fatalf("last event is not done/completed: %+v", events[len(events)-1])
	}
}

func TestFinishRejectsForgedObservationID(t *testing.T) {
	r := newCatalogFixture(t).newRun(t, "student")
	got := r.call(t, "finish", finishSelection(t, "fabricated-observation", standardDish))
	expectStatus(t, got, "not_executed", "invalid_observation")
	requireNoPublication(t, r)
}

func TestFinishRejectsCrossRunObservation(t *testing.T) {
	for _, owner := range []string{"student", "other-student"} {
		t.Run(owner, func(t *testing.T) {
			fixture := newCatalogFixture(t)
			source := fixture.newRun(t, "student")
			o := source.observeDish(t)
			target := fixture.newRun(t, owner)
			got := target.call(t, "finish", finishSelection(t, o.ID, standardDish))
			expectStatus(t, got, "not_executed", "invalid_observation")
			requireNoPublication(t, target)
		})
	}
}

func TestFinishRejectsStaleConstraintVersion(t *testing.T) {
	r := newCatalogFixture(t).newRun(t, "student")
	observation := r.observeDish(t)
	fresh := r.call(t, "search_dishes", budgetSearch)
	expectStatus(t, fresh, "ok", "")
	if fresh.InputRev != observation.InputRev || dishes(t, fresh).Filters.Version <= dishes(t, observation).Filters.Version {
		t.Fatal("fixture did not change only the constraint version")
	}
	got := r.call(t, "finish", finishSelection(t, observation.ID, standardDish))
	expectStatus(t, got, "not_executed", "observation_stale")
	requireNoPublication(t, r)
}

func TestFinishRejectsCatalogDigestMismatch(t *testing.T) {
	fixture := newCatalogFixture(t)
	r := fixture.newRun(t, "student")
	o := r.observeDish(t)
	db, digest, _ := openContractCatalog(t, "另一个有效目录版本")
	if digest == fixture.digest {
		t.Fatal("fixture failed to produce a different Catalog")
	}
	fixture.menu, fixture.digest = db, digest
	got := r.call(t, "finish", finishSelection(t, o.ID, standardDish))
	expectStatus(t, got, "not_executed", "observation_stale")
	requireNoPublication(t, r)
}

func TestFinishRejectsUnobservedEntityRef(t *testing.T) {
	r := newCatalogFixture(t).newRun(t, "student")
	o := r.observeDish(t)
	unobserved := contractEntityRef{RestaurantID: "r1", FoodID: "f1", VariantID: "v1-large"}
	got := r.call(t, "finish", finishSelection(t, o.ID, unobserved))
	expectStatus(t, got, "not_executed", "invalid_observation")
	requireNoPublication(t, r)
}

func TestFinishRejectsAlternativeAsEligibleMatch(t *testing.T) {
	r := newCatalogFixture(t).newRun(t, "student")
	empty := r.call(t, "search_dishes", `{"purpose":"recommend","filter":{"q":"鸡肉粉"},"changes":[{"field":"max_price_fen","op":"set","value":1500,"source_input_seq":1}]}`)
	expectStatus(t, empty, "empty", "")
	alternative := r.call(t, "search_dishes", `{"purpose":"alternatives","filter":{"q":"鸡肉粉"}}`)
	expectStatus(t, alternative, "ok", "")
	wantIDs(t, dishVariantIDs(dishes(t, alternative)), []string{"vv"})
	got := r.call(t, "finish", finishSelection(t, alternative.ID, contractEntityRef{RestaurantID: "r1", FoodID: "fv", VariantID: "vv"}))
	expectStatus(t, got, "not_executed", "invalid_observation")
	requireNoPublication(t, r)
}

func TestFinishReverifiesCurrentFacts(t *testing.T) {
	for _, failRead := range []bool{false, true} {
		t.Run(fmt.Sprintf("catalog_closed_%t", failRead), func(t *testing.T) {
			fixture := newCatalogFixture(t)
			r := fixture.newRun(t, "student")
			o := r.observeDish(t)
			if !failRead {
				got := r.call(t, "finish", finishSelection(t, o.ID, standardDish))
				requireSuccessfulFinish(t, r, got, "recommend")
				return
			}
			// Provenance still matches. Closing the authenticated handle
			// injects a genuine verification-read fault without changing
			// any immutable Catalog bytes or Observation fields.
			if err := fixture.menu.Close(); err != nil {
				t.Fatal(err)
			}
			got, err := r.execute(t, r.proposal(t, "finish", finishSelection(t, o.ID, standardDish)))
			if err == nil {
				expectStatus(t, got, "not_executed", "catalog_unavailable")
			}
			requireNoPublication(t, r)
		})
	}
}

func TestFinishRuntimeAtomicPublish(t *testing.T) {
	for _, failWrite := range []bool{false, true} {
		t.Run(fmt.Sprintf("runtime_commit_fault_%t", failWrite), func(t *testing.T) {
			fixture := newCatalogFixture(t)
			r := fixture.newRun(t, "student")
			o := r.observeDish(t)
			args := finishSelection(t, o.ID, standardDish)
			if !failWrite {
				requireSuccessfulFinish(t, r, r.call(t, "finish", args), "recommend")
				return
			}
			conn, err := fixture.manager.db.Conn(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			attempts := 0
			if err := conn.Raw(func(raw any) error {
				return raw.(*sqlite3.SQLiteConn).RegisterFunc("record_p32a_failed_write", func() int { attempts++; return 1 }, false)
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := conn.ExecContext(t.Context(), `
CREATE TRIGGER fail_catalog_done BEFORE INSERT ON v2_event
WHEN NEW.kind='done' AND json_extract(NEW.data, '$.status')='completed'
BEGIN
  SELECT record_p32a_failed_write();
  SELECT RAISE(ABORT, 'fixture event write failure');
END;`); err != nil {
				t.Fatal(err)
			}
			if err := conn.Close(); err != nil {
				t.Fatal(err)
			}
			got, err := r.execute(t, r.proposal(t, "finish", args))
			if attempts != 1 {
				t.Fatalf("did not reach injected Runtime write fault: attempts=%d receipt=%s error=%v", attempts, got.raw, err)
			}
			if err == nil {
				expectStatus(t, got, "not_executed", "")
			} else if rt.Code(err) != "commit_failed" && rt.Code(err) != "execution_failed" {
				t.Fatalf("unexpected failure code after Runtime write fault: %v", err)
			}
			requireNoPublication(t, r)
		})
	}
}

func TestFinishCatalogRuntimeSeparation(t *testing.T) {
	fixture := newCatalogFixture(t)
	r := fixture.newRun(t, "student")
	var snapshotPath string
	if err := fixture.menu.QueryRowContext(t.Context(), "SELECT file FROM pragma_database_list WHERE name='main'").Scan(&snapshotPath); err != nil {
		t.Fatal(err)
	}
	snapshotSHA := fixtureCatalogSHA(t, snapshotPath)
	o := r.observeDish(t)
	requireSuccessfulFinish(t, r, r.call(t, "finish", finishSelection(t, o.ID, standardDish)), "recommend")
	if fixtureCatalogSHA(t, snapshotPath) != snapshotSHA || fixtureCatalogSHA(t, fixture.sourcePath) != fixture.digest {
		t.Fatal("finishing a Run changed Catalog bytes")
	}
	var runtimeTables int
	if err := fixture.menu.QueryRowContext(t.Context(), "SELECT count(*) FROM sqlite_schema WHERE name IN ('v2_run','v2_recommendation_result','v2_event')").Scan(&runtimeTables); err != nil || runtimeTables != 0 {
		t.Fatalf("Catalog contains Runtime storage after finish: count=%d error=%v", runtimeTables, err)
	}
}

func TestFinishRejectsInputAcceptedAfterProposal(t *testing.T) {
	r := newCatalogFixture(t).newRun(t, "student")
	o := r.observeDish(t)
	proposal := r.proposal(t, "finish", finishSelection(t, o.ID, standardDish))
	r.acceptInput(t)
	got, err := r.execute(t, proposal)
	if err != nil {
		t.Fatal(err)
	}
	expectStatus(t, got, "not_executed", "input_changed")
	requireNoPublication(t, r)
}

const unclearPriceQuery = `{"purpose":"recommend","filter":{"restaurant_id":"r2","max_price_fen":1500}}`

func clarifyProposal(observationID, code string) string {
	return fmt.Sprintf(`{"kind":"clarify","issue":{"obs_id":%q,"code":%q},"locale":"zh-CN"}`, observationID, code)
}

func TestFinishClarifyUsesVerifiedEvidence(t *testing.T) {
	for _, tc := range []struct {
		code, query string
		topics      []string
	}{
		{"price_unknown", unclearPriceQuery, []string{"价"}},
		{"price_not_listed", unclearPriceQuery, []string{"起价", "参考价", "标价"}},
		{"hours_unknown", `{"purpose":"recommend","filter":{"restaurant_id":"r2","at":"2026-11-30T12:00:00+08:00"}}`, []string{"营业"}},
	} {
		t.Run(tc.code, func(t *testing.T) {
			r := newCatalogFixture(t).newRun(t, "student")
			gap := r.call(t, "search_dishes", tc.query)
			expectStatus(t, gap, "insufficient_evidence", "")
			expectWarnings(t, gap, tc.code)
			stored := readCatalogObservation(t, r.fixture, gap.ID)
			var warnings []string
			decodeContractJSON(t, stored.Warnings, &warnings)
			if stored.Status != "insufficient_evidence" || stored.RunID != r.worker.id || stored.InputRev != 1 {
				t.Fatalf("invalid durable evidence gap: %+v", stored)
			}
			if !slices.Contains(warnings, tc.code) {
				t.Fatalf("durable warnings %v do not contain %s", warnings, tc.code)
			}
			got := r.call(t, "finish", clarifyProposal(gap.ID, tc.code))
			requireSuccessfulFinish(t, r, got, "clarify")
			snapshot, err := r.fixture.manager.Snapshot(t.Context(), r.worker.owner, r.worker.id)
			describesGap := slices.ContainsFunc(tc.topics, func(topic string) bool {
				return strings.Contains(snapshot.Text, topic)
			})
			if err != nil || !describesGap {
				t.Fatalf("clarification did not describe the verified %s gap: %q, %v", tc.code, snapshot.Text, err)
			}
		})
	}
}

func TestFinishClarifyRejectsMismatchedEvidence(t *testing.T) {
	t.Run("warning_does_not_match", func(t *testing.T) {
		r := newCatalogFixture(t).newRun(t, "student")
		gap := r.call(t, "search_dishes", unclearPriceQuery)
		expectStatus(t, gap, "insufficient_evidence", "")
		expectWarnings(t, gap, "price_unknown")
		stored := readCatalogObservation(t, r.fixture, gap.ID)
		var warnings []string
		decodeContractJSON(t, stored.Warnings, &warnings)
		if slices.Contains(warnings, "hours_unknown") {
			t.Fatalf("fixture has an unexpected hours gap: %s", stored.Warnings)
		}
		got := r.call(t, "finish", clarifyProposal(gap.ID, "hours_unknown"))
		expectStatus(t, got, "not_executed", "invalid_observation")
		requireNoPublication(t, r)
	})
	t.Run("status_does_not_match_even_with_warning", func(t *testing.T) {
		r := newCatalogFixture(t).newRun(t, "student")
		empty := r.call(t, "search_dishes", `{"purpose":"recommend","filter":{"q":"不存在的菜"}}`)
		expectStatus(t, empty, "empty", "")
		readCatalogObservation(t, r.fixture, empty.ID)
		// Inject an inconsistent stored receipt so the status check is
		// exercised independently of the warning-membership check.
		sqlExec(t, r.fixture.manager.db, `UPDATE v2_catalog_observation SET warnings_json='["price_unknown"]' WHERE id=?`, empty.ID)
		got := r.call(t, "finish", clarifyProposal(empty.ID, "price_unknown"))
		expectStatus(t, got, "not_executed", "invalid_observation")
		requireNoPublication(t, r)
	})
}

func TestFinishKindMinimumRequirements(t *testing.T) {
	for _, tc := range []struct{ name, args string }{
		{"invalid_kind", `{"kind":"unsupported","locale":"zh-CN"}`},
		{"recommend_without_ref", `{"kind":"recommend","refs":[],"locale":"zh-CN"}`},
		{"search_without_observation", `{"kind":"search","refs":[],"locale":"zh-CN"}`},
		{"compare_without_refs", `{"kind":"compare","refs":[],"comparison":{"dimensions":["price"]},"locale":"zh-CN"}`},
		{"detail_without_observation", `{"kind":"detail","refs":[],"locale":"zh-CN"}`},
		{"clarify_without_issue", `{"kind":"clarify","locale":"zh-CN"}`},
		{"clarify_with_unstructured_issue", `{"kind":"clarify","issue":"price evidence missing","locale":"zh-CN"}`},
		{"clarify_without_observation_id", `{"kind":"clarify","issue":{"code":"price_unknown"},"locale":"zh-CN"}`},
		{"clarify_unknown_code", `{"kind":"clarify","issue":{"obs_id":"o1","code":"description_not_available"},"locale":"zh-CN"}`},
		{"clarify_wrong_field_case", `{"kind":"clarify","issue":{"obs_id":"o1","Code":"price_unknown"},"locale":"zh-CN"}`},
		{"clarify_duplicate_code", `{"kind":"clarify","issue":{"obs_id":"o1","code":"hours_unknown","code":"price_unknown"},"locale":"zh-CN"}`},
		{"clarify_with_model_issue_text", `{"kind":"clarify","issue":{"obs_id":"o1","code":"price_unknown","text":"model-authored price"},"locale":"zh-CN"}`},
		{"clarify_with_model_final_text", `{"kind":"clarify","issue":{"obs_id":"o1","code":"price_unknown"},"text":"model-authored price","locale":"zh-CN"}`},
		{"no_results_without_observation", `{"kind":"no_results","refs":[],"locale":"zh-CN"}`},
		{"knowledge_without_observation", `{"kind":"knowledge","knowledge_obs":null,"locale":"zh-CN"}`},
		{"chat_with_fact", `{"kind":"chat","locale":"zh-CN","restaurant_name":"model-authored-name"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newCatalogFixture(t).newRun(t, "student")
			got := r.call(t, "finish", tc.args)
			code := ""
			if strings.HasPrefix(tc.name, "clarify_") {
				code = "invalid_arguments"
			}
			expectStatus(t, got, "not_executed", code)
			requireNoPublication(t, r)
		})
	}
}

func TestFinishComparisonCannotBypassConfirmedBudget(t *testing.T) {
	r := newCatalogFixture(t).newRun(t, "student")
	assertBudget(t, r, budgetSearch, 1500, []string{"v1", "v1-free"})
	left := r.call(t, "get_dish_details", `{"ref":{"restaurant_id":"r1","food_id":"f1","variant_id":"v1-large"}}`)
	right := r.call(t, "get_dish_details", `{"ref":{"restaurant_id":"r1","food_id":"fv","variant_id":"vv"}}`)
	expectStatus(t, left, "ok", "")
	expectStatus(t, right, "ok", "")
	result := r.call(t, "finish", fmt.Sprintf(`{"kind":"compare","locale":"zh-CN","comparison":{"dimensions":["price"]},"refs":[
 {"obs_id":%q,"entity_ref":{"restaurant_id":"r1","food_id":"f1","variant_id":"v1-large"}},
 {"obs_id":%q,"entity_ref":{"restaurant_id":"r1","food_id":"fv","variant_id":"vv"}}
 ]}`, left.ID, right.ID))
	expectStatus(t, result, "not_executed", "invalid_observation")
	requireNoPublication(t, r)
}

func TestFinishEmptyRestaurantMenuCannotProveNoBudgetMatches(t *testing.T) {
	r := newCatalogFixture(t).newRun(t, "student")
	assertBudget(t, r, budgetSearch, 1500, []string{"v1", "v1-free"})
	empty := r.call(t, "get_restaurant_menu", `{"restaurant_id":"r3"}`)
	expectStatus(t, empty, "empty", "")
	tooBroad := r.call(t, "finish", fmt.Sprintf(`{"kind":"no_results","locale":"zh-CN","refs":[{"obs_id":%q}]}`, empty.ID))
	expectStatus(t, tooBroad, "not_executed", "invalid_observation")
	requireNoPublication(t, r)
	precise := r.call(t, "finish", fmt.Sprintf(`{"kind":"detail","locale":"zh-CN","refs":[{"obs_id":%q,"entity_ref":{"restaurant_id":"r3"}}]}`, empty.ID))
	requireSuccessfulFinish(t, r, precise, "detail")
	snapshot, err := r.fixture.manager.Snapshot(t.Context(), r.worker.owner, r.worker.id)
	if err != nil || !strings.Contains(snapshot.Text, "空馆") || !strings.Contains(snapshot.Text, "菜单") {
		t.Fatalf("restaurant detail must explain its own empty Catalog menu: %+v %v", snapshot, err)
	}
}
