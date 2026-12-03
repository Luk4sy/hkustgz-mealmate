package main

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	rt "github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runtime"
	"trpc.group/trpc-go/trpc-agent-go/model"
)

const phase1GuardSourceCanary = "phase1-private-evidence-only"

const phase1GuardLabelSetup = phase1LabelTable + `
UPDATE food_menu_labels SET cuisine='phase1-cuisine-canary', review_note='phase1-review-canary' WHERE food_id IN ('f2','f3');
UPDATE food_menu_labels SET spice_level='未知' WHERE food_id='f2';
UPDATE food_menu_labels SET ingredients='番茄、米饭',spice_level='不辣' WHERE food_id='f3';`

const phase1FactSearch = `{"purpose":"discover","filter":{"q":"土豆盖饭"},"intent":{"kind":"fact","source_input_seq":1,"clauses":[{"kind":"dish_keyword","value":"土豆盖饭","strength":"hard","quote":"土豆盖饭"}]}}`

// G1: for the same controlled choices, a label-only Catalog revision must
// leave the scope, candidate receipt and final selection unchanged.
func TestPhase1LabelsGuardRecommendationIsolation(t *testing.T) {
	type outcome struct {
		Search          json.RawMessage
		PageTwo         json.RawMessage
		Warnings        []string
		CursorAvailable bool
		Result          slice3Published
	}
	var baseline outcome
	for _, tc := range []struct{ name, setup string }{
		{"old", ""},
		{"labeled", phase1GuardLabelSetup},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			f := openSlice3HistoryFixture(t, filepath.Join(dir, "runtime.sqlite"), filepath.Join(dir, "catalog.sqlite"), tc.setup)
			run := f.start(t, f.conversation(t), "recommend", historicalTaskAInput)
			run.rawCatalog = true
			receipt, nextCursor := phase1ReadTool(t, run, "search_dishes", replaceBaselineScopedQuery)
			requireSlice3Receipt(t, "recommendation search", receipt, "ok", "")
			page := slice3Decode[preferenceSearchPage](t, receipt.Data)
			requirePreferenceBudget(t, page.Conditions, page.Items, 1500)
			if page.Conditions.RestaurantID != "r1" || len(page.Items) == 0 {
				t.Fatalf("expected scoped restaurant candidates: %s", receipt.Data)
			}
			phase1GuardNoLabel(t, "recommendation receipt", receipt.Data)
			if nextCursor == nil || *nextCursor == "" {
				t.Fatal("fixture expected a continuation cursor")
			}
			args := slice3Decode[map[string]any](t, []byte(replaceBaselineScopedQuery))
			args["cursor"] = *nextCursor
			second, end := phase1ReadTool(t, run, "search_dishes", slice3Encode(t, args))
			requireSlice3Receipt(t, "recommended candidates continued", second, "ok", "")
			phase1GuardNoLabel(t, "recommendation continuation receipt", second.Data)
			ref := slice3Dish("r1", "f2")
			detail := run.tool("get_dish_details", slice3DetailArgs(t, ref, "", "current"))
			requireSlice3Detail(t, "recommendation follow-up detail", detail, ref, 1000)
			phase1GuardNoLabel(t, "recommendation detail receipt", detail.Data)
			menu := run.tool("get_restaurant_menu", `{"restaurant_id":"r1"}`)
			requireSlice3Receipt(t, "recommendation follow-up menu", menu, "ok", "")
			phase1GuardNoLabel(t, "recommendation menu receipt", menu.Data)
			final := run.finish("recommend", "zh-CN", slice3Select(receipt, ref))
			requireSlice3DishResult(t, final, "recommend", ref, 1000)
			snapshot := catalogIntegrationJSON(t, f.server, "GET", run.path(), "", 200)
			phase1GuardNoLabel(t, "recommendation snapshot", []byte(slice3Encode(t, snapshot)))
			final.MessageID = ""
			actual := outcome{receipt.Data, second.Data, receipt.Warnings, end != nil, final}
			if tc.name == "old" {
				baseline = actual
			} else if !reflect.DeepEqual(actual, baseline) {
				t.Fatalf("label-only revision changed recommendation: old=%s, new=%s", slice3Encode(t, baseline), slice3Encode(t, actual))
			}
		})
	}
}

// G1: the baseline has no label payload. An existing private Fact receipt
// carries a test-only evidence marker through the same SDK message channel.
func TestPhase1LabelsGuardSDKInputHistory(t *testing.T) {
	dir := t.TempDir()
	setup := phase1GuardLabelSetup + `
UPDATE food SET sources_json='[{"source_id":"phase1-private-evidence-only","type":"fixture"}]' WHERE id='f2';`
	f := openSlice3HistoryFixture(t, filepath.Join(dir, "runtime.sqlite"), filepath.Join(dir, "catalog.sqlite"), setup)
	conversation := f.conversation(t)
	direct := f.start(t, conversation, "fact-completed", "查土豆盖饭。")
	direct.rawCatalog = true
	receipt := direct.tool("search_dishes", phase1FactSearch)
	requireSlice3Receipt(t, "Fact observation", receipt, "ok", "")
	if !strings.Contains(string(receipt.Data), phase1GuardSourceCanary) || !phase1GuardSeesPriorFact(direct.next.Request.Messages) {
		t.Fatal("control did not deliver the private Fact receipt to the SDK")
	}
	direct.finish("search", "zh-CN", slice3Select(receipt, slice3Dish("r1", "f2")))
	next := f.start(t, conversation, "recommend-separate", historicalTaskAInput)
	next.rawCatalog = true
	for _, message := range next.next.Request.Messages {
		if strings.Contains(message.Content, phase1GuardSourceCanary) || strings.Contains(message.Content, `"menu_labels"`) {
			t.Fatal("a completed Run's private Fact evidence entered the new Run")
		}
	}
	catalogIntegrationJSON(t, f.server, "POST", next.path()+"/cancel", "{}", 200)
	catalogIntegrationRequest(t, f.server, "GET", next.path()+"/events", "", 200)
	t.Log("new Run after committed Fact: private Fact receipt absent")

	steered := f.start(t, conversation, "fact-steered", "查土豆盖饭。")
	steered.rawCatalog = true
	receipt = steered.tool("search_dishes", phase1FactSearch)
	requireSlice3Receipt(t, "Fact before append", receipt, "ok", "")
	catalogIntegrationJSON(t, f.server, "POST", steered.path()+"/inputs", slice3Encode(t, map[string]string{
		"client_input_id": "phase1-recommend", "text": historicalTaskAInput,
	}), 202)
	stale := steered.tool("search_dishes", phase1FactSearch)
	requireSlice3Receipt(t, "pre-append model call cannot read", stale, "not_executed", "input_changed")
	if !slices.ContainsFunc(steered.next.Request.Messages, func(message model.Message) bool {
		var input rt.Input
		return message.Role == model.RoleUser && json.Unmarshal([]byte(message.Content), &input) == nil && input.Seq == 2 && input.Text == historicalTaskAInput
	}) {
		t.Fatal("probe did not observe the new recommendation input in the actual model request")
	}
	t.Logf("same SDK Run after appending recommendation input: prior private Fact receipt retained=%t", phase1GuardSeesPriorFact(steered.next.Request.Messages))
	query := strings.ReplaceAll(replaceBaselineScopedQuery, `"source_input_seq":1`, `"source_input_seq":2`)
	rec := steered.tool("search_dishes", query)
	if rec.Status != "ok" || rec.InputRev != 2 || rec.ID == "" {
		t.Fatalf("new input could not establish recommendation: %+v", rec)
	}
	phase1GuardNoLabel(t, "recommendation receipt after append", rec.Data)
	ref := slice3Dish("r1", "f2")
	requireSlice3DishResult(t, steered.finish("recommend", "zh-CN", slice3Select(rec, ref)), "recommend", ref, 1000)
}

func phase1GuardSeesPriorFact(messages []model.Message) bool {
	return slices.ContainsFunc(messages, func(message model.Message) bool {
		return message.Role == model.RoleTool && message.ToolID == "slice3-call-1" &&
			strings.Contains(message.Content, phase1GuardSourceCanary)
	})
}

// G2: the optional Catalog table cannot satisfy structured hard predicates.
func TestPhase1LabelsGuardHardConditions(t *testing.T) {
	for _, tc := range []struct{ text, kind, value, code, topic string }{
		{"不吃猪肉", "exclude_ingredient", "猪肉", "ingredients_unverified", "食材"},
		{"不吃牛肉", "exclude_ingredient", "牛肉", "ingredients_unverified", "食材"},
		{"必须不辣", "exclude_taste", "辣", "taste_or_method_unverified", "口味"},
	} {
		t.Run(tc.text, func(t *testing.T) {
			dir := t.TempDir()
			f := openSlice3HistoryFixture(t, filepath.Join(dir, "runtime.sqlite"), filepath.Join(dir, "catalog.sqlite"), phase1GuardLabelSetup)
			run := f.start(t, f.conversation(t), "hard-conditions", tc.text+"，推荐正餐。")
			run.rawCatalog = true
			intent := remediationIntent{Kind: "recommend", Seq: 1, Clauses: []remediationClause{{tc.kind, tc.value, "hard", tc.text}}}
			receipt := run.tool("search_dishes", slice3Encode(t, remediationSearch(intent, nil)))
			requireSlice3Receipt(t, "hard condition without reliable evidence", receipt, "not_executed", tc.code)
			ref := slice3Dish("r1", "f3")
			detail := run.tool("get_dish_details", slice3DetailArgs(t, ref, "", "current"))
			requireSlice3Receipt(t, "detail cannot bypass the hard condition", detail, "not_executed", tc.code)
			remediationRequireNoEvidence(t, run)
			publishPreferenceQuestion(t, run, tc.code, "zh-CN", tc.topic)
		})
	}
}

func phase1GuardNoLabel(t *testing.T, where string, raw []byte) {
	t.Helper()
	for _, value := range []string{`"menu_labels"`, `"cuisine"`, `"ingredients"`, `"spice_level"`, `"annotated_spice_level"`, `"review_note"`, "phase1-cuisine-canary", "phase1-review-canary"} {
		if strings.Contains(string(raw), value) {
			t.Errorf("%s contains a private label or provenance field %q", where, value)
		}
	}
}

// G3: confirmed Facts use the existing private ledger, without publishing
// label fields or injecting current labels into an as_of=shown response.
func TestPhase1LabelsGuardPrivateReceiptAndPublicViews(t *testing.T) {
	dir := t.TempDir()
	f := openSlice3HistoryFixture(t, filepath.Join(dir, "runtime.sqlite"), filepath.Join(dir, "catalog.sqlite"), phase1GuardLabelSetup)
	run := f.start(t, f.conversation(t), "fact", "查土豆盖饭。")
	run.rawCatalog = true
	callID := run.send("search_dishes", phase1FactSearch)
	run.next = nextCatalogRequest(t, f.provider)
	first := run.next.toolReceipt(t, callID)
	receipt := slice3Decode[slice3Receipt](t, []byte(slice3Encode(t, first)))
	requireSlice3Receipt(t, "private Fact result", receipt, "ok", "")
	run.next.answer(t, callID, "search_dishes", phase1FactSearch)
	run.calls++
	run.next = nextCatalogRequest(t, f.provider)
	if replay := run.next.toolReceipt(t, callID); !reflect.DeepEqual(first, replay) {
		t.Fatal("replayed SDK call changed the original private receipt")
	}
	var count int
	var persistedObservation []byte
	if err := f.service.runtimeDB.QueryRowContext(t.Context(), `
SELECT (SELECT count(*) FROM v2_catalog_observation WHERE run_id=?), data_json
FROM v2_catalog_observation WHERE id=? AND run_id=?`, run.id, receipt.ID, run.id).Scan(&count, &persistedObservation); err != nil || count != 1 {
		t.Fatalf("private receipt replay did not preserve exactly one Observation: %d, %v", count, err)
	}
	if !reflect.DeepEqual(slice3Decode[any](t, persistedObservation), slice3Decode[any](t, receipt.Data)) {
		t.Fatal("private Observation data differed from the SDK tool receipt")
	}
	ref := slice3Dish("r1", "f2")
	published := run.finish("search", "zh-CN", slice3Select(receipt, ref))
	requireSlice3DishResult(t, published, "search", ref, 1000)
	var persisted []byte
	if err := f.service.runtimeDB.QueryRowContext(t.Context(), "SELECT payload_json FROM v2_recommendation_result WHERE run_id=?", run.id).Scan(&persisted); err != nil {
		t.Fatal(err)
	}
	phase1GuardNoLabel(t, "persisted RecommendationResult", persisted)
	for _, path := range []string{run.path(), run.path() + "/events", "/api/v2/conversations/" + run.conversation + "/requests/" + run.clientID, "/api/v2/conversations/" + run.conversation + "/messages"} {
		phase1GuardNoLabel(t, path, catalogIntegrationRequest(t, f.server, "GET", path, "", 200))
	}

	shownRun := f.start(t, run.conversation, "shown", "查刚才展示的土豆盖饭价格。")
	shown := shownRun.tool("get_dish_details", slice3DetailArgs(t, ref, published.MessageID, "shown"))
	requireSlice3Detail(t, "original shown card", shown, ref, 1000)
	phase1GuardNoLabel(t, "historical shown detail", shown.Data)
	requireSlice3DishResult(t, shownRun.finish("detail", "zh-CN", slice3Select(shown, ref)), "detail", ref, 1000)
}

// G4: label-only replacement and rollback follow the existing digest,
// history, condition inheritance, and published-item exclusion rules.
func TestPhase1LabelsGuardCatalogSwitchRoundTrip(t *testing.T) {
	dir := t.TempDir()
	runtimePath := filepath.Join(dir, "runtime.sqlite")
	old := filepath.Join(dir, "old.sqlite")
	newer := filepath.Join(dir, "labeled.sqlite")
	rollback := filepath.Join(dir, "rolled-back.sqlite")
	var conversation, originalRun, originalMessage, oldDigest string
	var originalResult any
	var originalObs slice3Receipt
	var oldCursor *string
	ref := slice3Dish("r1", "f2")
	if !t.Run("old", func(t *testing.T) {
		f := openSlice3HistoryFixture(t, runtimePath, old, "")
		oldDigest = bootstrapSHA(t, old)
		conversation = f.conversation(t)
		run := f.start(t, conversation, "old", "请推荐沙县小吃15元以内的正餐。")
		run.rawCatalog = true
		originalRun = run.path()
		originalObs, oldCursor = phase1ReadTool(t, run, "search_dishes", replaceBaselineScopedQuery)
		if oldCursor == nil || *oldCursor == "" {
			t.Fatal("old Catalog did not create a cursor")
		}
		requireSlice3Receipt(t, "old recommendation", originalObs, "ok", "")
		published := run.finish("recommend", "zh-CN", slice3Select(originalObs, ref))
		requireSlice3DishResult(t, published, "recommend", ref, 1000)
		originalMessage = published.MessageID
		originalResult = catalogIntegrationJSON(t, f.server, "GET", originalRun, "", 200)["recommendation_result"]
	}) {
		return
	}

	checkOld := func(t *testing.T, f *slice3Fixture) {
		t.Helper()
		oldSnapshot := catalogIntegrationJSON(t, f.server, "GET", originalRun, "", 200)
		if !reflect.DeepEqual(oldSnapshot["recommendation_result"], originalResult) {
			t.Fatal("Catalog switch rewrote an already published card")
		}
	}
	if !t.Run("labeled", func(t *testing.T) {
		f := openSlice3HistoryFixture(t, runtimePath, newer, phase1GuardLabelSetup)
		if bootstrapSHA(t, newer) == oldDigest {
			t.Fatal("label-only revision must change the file digest")
		}
		checkOld(t, f)
		run := f.start(t, conversation, "new", "原条件不变，换一批。")
		run.rawCatalog = true
		args := slice3Decode[map[string]any](t, []byte(replaceBaselineSearch))
		args["cursor"] = *oldCursor
		stale := run.tool("search_dishes", slice3Encode(t, args))
		requireSlice3Receipt(t, "cursor from the previous Run and digest", stale, "not_executed", "invalid_cursor")
		phase1RequireObservationCount(t, run, 0)
		receipt := run.tool("search_dishes", replaceBaselineSearch)
		requireSlice3Receipt(t, "new Catalog replacement", receipt, "ok", "")
		page := slice3Decode[preferenceSearchPage](t, receipt.Data)
		requirePreferenceBudget(t, page.Conditions, page.Items, 1500)
		if page.Conditions.RestaurantID != "r1" || len(page.Conditions.ExcludedFoods) != 0 ||
			!slices.ContainsFunc(page.Items, func(item preferenceCandidate) bool { return item.Ref == ref }) {
			t.Fatalf("new digest did not reset old exclusions while inheriting scope: %s", receipt.Data)
		}
		rejected := run.tool("finish", slice3Encode(t, map[string]any{"kind": "recommend", "locale": "zh-CN", "refs": []slice3FinishRef{slice3Select(originalObs, ref)}}))
		requireSlice3Receipt(t, "old Observation must not authorize a new Run", rejected, "not_executed", "invalid_observation")
		run.assertNoPublication()
		another := slice3Dish("r1", "f3")
		requireSlice3DishResult(t, run.finish("recommend", "zh-CN", slice3Select(receipt, another)), "recommend", another, 1200)

		history := f.start(t, conversation, "shown-on-new", "土豆盖饭当时的价格是多少？")
		shown := history.tool("get_dish_details", slice3DetailArgs(t, ref, originalMessage, "shown"))
		requireSlice3Detail(t, "shown card on a labeled Catalog", shown, ref, 1000)
		phase1GuardNoLabel(t, "shown card on a labeled Catalog", shown.Data)
		requireSlice3DishResult(t, history.finish("detail", "zh-CN", slice3Select(shown, ref)), "detail", ref, 1000)
	}) {
		return
	}

	t.Run("rollback", func(t *testing.T) {
		f := openSlice3HistoryFixture(t, runtimePath, rollback, "")
		if bootstrapSHA(t, rollback) != oldDigest {
			t.Fatal("rollback fixture does not match the original digest")
		}
		checkOld(t, f)
		run := f.start(t, conversation, "rollback", "原条件不变，换一批。")
		run.rawCatalog = true
		got := run.tool("search_dishes", replaceBaselineSearch)
		requireSlice3Receipt(t, "rolled back Catalog replacement", got, "ok", "")
		page := slice3Decode[preferenceSearchPage](t, got.Data)
		requirePreferenceBudget(t, page.Conditions, page.Items, 1500)
		if page.Conditions.RestaurantID != "r1" || !slices.Equal(page.Conditions.ExcludedFoods, []string{"f2"}) {
			t.Fatalf("rollback must only exclude published items of the restored digest: %s", got.Data)
		}
		next := slice3Dish("r1", "f3")
		requireSlice3DishResult(t, run.finish("recommend", "zh-CN", slice3Select(got, next)), "recommend", next, 1200)
	})
}

func TestPhase1LabelsGuardRejectsLabelInputFields(t *testing.T) {
	f := phase1Fixture(t, phase1GuardLabelSetup)
	run := f.start(t, f.conversation(t), "unsupported-label-arguments", "查土豆盖饭。")
	run.rawCatalog = true
	args := slice3Decode[map[string]any](t, []byte(phase1FactSearch))
	args["filter"].(map[string]any)["spice_level"] = "不辣"
	badFilter := run.tool("search_dishes", slice3Encode(t, args))
	requireSlice3Receipt(t, "a label cannot be a filter", badFilter, "not_executed", "invalid_arguments")
	phase1RequireObservationCount(t, run, 0)

	fact := run.tool("search_dishes", phase1FactSearch)
	requireSlice3Receipt(t, "independent fact using the existing filter", fact, "ok", "")
	ref := slice3Dish("r1", "f2")
	proposal := map[string]any{"kind": "search", "locale": "zh-CN", "refs": []slice3FinishRef{slice3Select(fact, ref)}}
	proposal["menu_labels"] = map[string]string{"spice_level": "不辣"}
	rejected := run.tool("finish", slice3Encode(t, proposal))
	requireSlice3Receipt(t, "finish cannot submit labels", rejected, "not_executed", "invalid_arguments")
	run.assertNoPublication()
	requireSlice3DishResult(t, run.finish("search", "zh-CN", slice3Select(fact, ref)), "search", ref, 1000)
}

func TestPhase1LabelsGuardAlternativesIsolation(t *testing.T) {
	var oldData json.RawMessage
	for _, tc := range []struct{ name, setup string }{{"old", ""}, {"labeled", phase1GuardLabelSetup}} {
		t.Run(tc.name, func(t *testing.T) {
			f := phase1Fixture(t, tc.setup)
			run := f.start(t, f.conversation(t), "alternatives", "推荐沙县小吃8元以内的正餐。")
			run.rawCatalog = true
			args := strings.NewReplacer("1500", "800", "15元以内", "8元以内").Replace(replaceBaselineScopedQuery)
			empty := run.tool("search_dishes", args)
			requireSlice3Receipt(t, "confirmed under-budget search", empty, "empty", "")
			alternatives := run.tool("search_dishes", strings.Replace(args, `"purpose":"recommend"`, `"purpose":"alternatives"`, 1))
			requireSlice3Receipt(t, "recommendation alternatives", alternatives, "ok", "")
			phase1GuardNoLabel(t, "alternatives receipt", alternatives.Data)
			page := slice3Decode[preferenceSearchPage](t, alternatives.Data)
			if page.Conditions.Budget == nil || *page.Conditions.Budget != 800 || page.Conditions.RestaurantID != "r1" || len(page.Items) == 0 {
				t.Fatalf("alternatives changed the original budget or scope: %s", alternatives.Data)
			}
			if tc.name == "old" {
				oldData = alternatives.Data
			} else if !reflect.DeepEqual(oldData, alternatives.Data) {
				t.Fatalf("label-only revision changed alternatives: old=%s, new=%s", oldData, alternatives.Data)
			}
			confirmed := run.finish("no_results", "zh-CN", slice3FinishRef{ObservationID: empty.ID})
			if confirmed.Kind != "no_results" || len(confirmed.Items) != 0 {
				t.Fatalf("unmet alternatives modified the verified empty result: %+v", confirmed)
			}
		})
	}
}
