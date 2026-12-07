package main

import (
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const replaceBaselineMenu = `
UPDATE food SET active=0 WHERE id NOT IN ('f2','f3','f7');
UPDATE food_variants SET price_fen=2000 WHERE id='f7:base';`

const replaceBaselineScopedQuery = `{"purpose":"recommend","intent":{"kind":"recommend","source_input_seq":1,
"clauses":[{"kind":"restaurant","value":"r1","strength":"hard","quote":"沙县小吃"}],
"budget":{"op":"lte","amount_fen":1500,"quote":"15元以内"}}}`

const replaceBaselineInvalidQuery = `{"purpose":"recommend","limit":99,"intent":{"kind":"recommend","source_input_seq":1,
"clauses":[{"kind":"restaurant","value":"r1","strength":"hard","quote":"沙县小吃"}],
"budget":{"op":"lte","amount_fen":1500,"quote":"15元以内"}}}`

const replaceBaselineSearch = `{"purpose":"recommend",
"changes":[{"field":"excluded_food_ids","op":"set","value":"previous_recommendations","source_input_seq":1}],
"intent":{"kind":"recommend","source_input_seq":1,
"clauses":[{"kind":"replace_batch","value":"previous_recommendations","strength":"hard","quote":"换一批"}]}}`

func TestSlice3ReplaceBatchAfterTerminalRunWithoutObservation(t *testing.T) {
	for _, status := range []string{"failed", "cancelled"} {
		for _, reopen := range []bool{false, true} {
			name := status + "/live"
			if reopen {
				name = status + "/reopened"
			}
			t.Run(name, func(t *testing.T) {
				dir := t.TempDir()
				runtime := filepath.Join(dir, "runtime.sqlite")
				var f *slice3Fixture
				var conversation string
				seed := func(t *testing.T) {
					f = openSlice3HistoryFixture(t, runtime, filepath.Join(dir, "first.sqlite"), replaceBaselineMenu)
					conversation = f.conversation(t)
					first := f.start(t, conversation, "first", "请推荐沙县小吃15元以内的正餐。")
					first.rawCatalog = true
					got := first.tool("search_dishes", replaceBaselineInvalidQuery)
					requireSlice3Receipt(t, "invalid scoped query", got, "not_executed", "invalid_arguments")
					if status == "failed" {
						for first.calls < 7 {
							got = first.tool("search_dishes", replaceBaselineInvalidQuery)
							requireSlice3Receipt(t, "scoped query remains invalid", got, "not_executed", "invalid_arguments")
						}
						first.send("search_dishes", replaceBaselineInvalidQuery)
					} else {
						catalogIntegrationJSON(t, f.server, "POST", first.path()+"/cancel", "{}", 200)
					}
					replaceBaselineRequireNoResult(t, first, status)
				}
				if reopen {
					if !t.Run("prior", seed) {
						return
					}
					f = openSlice3HistoryFixture(t, runtime, filepath.Join(dir, "second.sqlite"), replaceBaselineMenu)
				} else {
					seed(t)
				}
				replaceBaselineRequireRefused(t, f, conversation)
			})
		}
	}
}

func replaceBaselineRequireRefused(t *testing.T, f *slice3Fixture, conversation string) {
	t.Helper()
	next := f.start(t, conversation, "replace", "原条件不变，换一批。")
	next.rawCatalog = true
	got := next.tool("search_dishes", replaceBaselineSearch)
	if got.Status == "ok" {
		page := slice3Decode[preferenceSearchPage](t, got.Data)
		ref := slice3Dish("r2", "f7")
		reply := next.finish("recommend", "zh-CN", slice3Select(got, ref))
		requireSlice3DishResult(t, reply, "recommend", ref, 2000)
		t.Fatalf("replacement without a trusted task published r2/f7 at 2000 fen through SSE, Snapshot, Locate and History: budget=%v restaurant=%q",
			page.Conditions.Budget, page.Conditions.RestaurantID)
	}
	requireSlice3Receipt(t, "replacement needs the original conditions", got, "not_executed", "preference_needs_detail")
	catalogIntegrationJSON(t, f.server, "POST", next.path()+"/cancel", "{}", 200)
	replaceBaselineRequireNoResult(t, next, "cancelled")
}

func replaceBaselineRequireNoResult(t *testing.T, run *slice3Run, status string) {
	t.Helper()
	server := run.fixture.server
	stream := string(catalogIntegrationRequest(t, server, "GET", run.path()+"/events", "", 200))
	if strings.Contains(stream, "event: result\n") || !strings.Contains(stream, `"status":"`+status+`"`) {
		t.Fatalf("unexpected terminal SSE for %s: %s", run.clientID, stream)
	}
	snapshot := catalogIntegrationJSON(t, server, "GET", run.path(), "", 200)
	if snapshot["status"] != status || snapshot["recommendation_result"] != nil {
		t.Fatalf("unexpected terminal Snapshot for %s: %+v", run.clientID, snapshot)
	}
	path := "/api/v2/conversations/" + run.conversation
	located := catalogIntegrationJSON(t, server, "GET", path+"/requests/"+run.clientID, "", 200)
	if !reflect.DeepEqual(located, snapshot) {
		t.Fatalf("Locate disagrees with Snapshot: %+v", located)
	}
	history := catalogIntegrationJSON(t, server, "GET", path+"/messages", "", 200)["messages"].([]any)
	for _, msg := range history {
		message := msg.(map[string]any)
		if message["role"] == "assistant" && message["run_id"] == run.id {
			t.Fatalf("History published an assistant result for %s: %+v", run.clientID, message)
		}
	}
	remediationRequireNoEvidence(t, run)
}

func TestSlice3ReplaceBatchMissingBasisCannotDropIntent(t *testing.T) {
	for _, tc := range []struct{ name, args, code string }{
		{"valid", replaceBaselineSearch, "preference_needs_detail"},
		{"invalid_limit", strings.Replace(replaceBaselineSearch, `"purpose":"recommend",`, `"purpose":"recommend","limit":99,`, 1), "invalid_arguments"},
		{"invalid_cursor", strings.Replace(replaceBaselineSearch, `"purpose":"recommend",`, `"purpose":"recommend","cursor":"missing",`, 1), "invalid_cursor"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			f := openSlice3HistoryFixture(t, filepath.Join(dir, "runtime.sqlite"), filepath.Join(dir, "catalog.sqlite"), replaceBaselineMenu)
			run := f.start(t, f.conversation(t), "replace", "原条件不变，换一批。")
			run.rawCatalog = true
			got := run.tool("search_dishes", tc.args)
			fallback := run.tool("search_dishes", `{"purpose":"recommend","intent":{"kind":"recommend","source_input_seq":1,"clauses":[]}}`)
			if got.Status == "ok" && fallback.Code == "intent_conflict" {
				// The first call can already publish on the vulnerable baseline.
				fallback = got
			}
			if fallback.Status == "ok" {
				ref := slice3Dish("r2", "f7")
				requireSlice3DishResult(t, run.finish("recommend", "zh-CN", slice3Select(fallback, ref)), "recommend", ref, 2000)
				t.Fatal("same-revision replacement published a recommendation without the original conditions")
			}
			requireSlice3Receipt(t, "replacement refused", got, "not_executed", tc.code)
			requireSlice3Receipt(t, "omitting the replacement clause cannot authorize a card", fallback, "not_executed", "preference_needs_detail")
			got = run.tool("finish", `{"kind":"chat","locale":"zh-CN"}`)
			requireSlice3Receipt(t, "plain chat cannot clear the unresolved replacement", got, "not_executed", "preference_needs_detail")
			remediationRequireNoEvidence(t, run)
			publishPreferenceQuestion(t, run, "preference_needs_detail", "zh-CN", "原来的用餐条件")
		})
	}
}

func TestSlice3ReplaceBatchMissingBasisAcceptsNewExplicitScope(t *testing.T) {
	dir := t.TempDir()
	f := openSlice3HistoryFixture(t, filepath.Join(dir, "runtime.sqlite"), filepath.Join(dir, "catalog.sqlite"), replaceBaselineMenu)
	conversation := f.conversation(t)
	replacement := f.start(t, conversation, "replace", "换一批。")
	replacement.rawCatalog = true
	blocked := replacement.tool("search_dishes", replaceBaselineSearch)
	requireSlice3Receipt(t, "replacement omitted the original conditions", blocked, "not_executed", "preference_needs_detail")
	remediationRequireNoEvidence(t, replacement)
	publishPreferenceQuestion(t, replacement, "preference_needs_detail", "zh-CN", "原来的用餐条件")

	run := f.start(t, conversation, "new-task", "请推荐沙县小吃15元以内的正餐。")
	run.rawCatalog = true
	scoped := run.tool("search_dishes", replaceBaselineScopedQuery)
	requireSlice3Receipt(t, "fresh sourced scope can establish the task", scoped, "ok", "")
	page := slice3Decode[preferenceSearchPage](t, scoped.Data)
	requirePreferenceBudget(t, page.Conditions, page.Items, 1500)
	if page.Conditions.RestaurantID != "r1" {
		t.Fatalf("the reestablished task lost its restaurant: %s", scoped.Data)
	}
	ref := slice3Dish("r1", "f2")
	requireSlice3DishResult(t, run.finish("recommend", "zh-CN", slice3Select(scoped, ref)), "recommend", ref, 1000)
}

func TestSlice3ReplaceBatchPartialScopeCannotReplaceMissingBudget(t *testing.T) {
	dir := t.TempDir()
	f := openSlice3HistoryFixture(t, filepath.Join(dir, "runtime.sqlite"), filepath.Join(dir, "catalog.sqlite"), replaceBaselineMenu)
	run := f.start(t, f.conversation(t), "replace", "预算不变，改到兰州拉面，换一批。")
	run.rawCatalog = true
	const partial = `{"purpose":"recommend","changes":[{"field":"excluded_food_ids","op":"set","value":"previous_recommendations","source_input_seq":1}],
"intent":{"kind":"recommend","source_input_seq":1,"budget":{"op":"keep","quote":"预算不变"},"clauses":[
{"kind":"replace_batch","strength":"hard","value":"previous_recommendations","quote":"换一批"},
{"kind":"restaurant","strength":"hard","value":"r2","quote":"兰州拉面"}]}}`
	const dropped = `{"purpose":"recommend","intent":{"kind":"recommend","source_input_seq":1,
"clauses":[{"kind":"restaurant","strength":"hard","value":"r2","quote":"兰州拉面"}]}}`
	for _, args := range []string{partial, dropped} {
		got := run.tool("search_dishes", args)
		if got.Status == "ok" {
			ref := slice3Dish("r2", "f7")
			requireSlice3DishResult(t, run.finish("recommend", "zh-CN", slice3Select(got, ref)), "recommend", ref, 2000)
			t.Fatal("a new restaurant was allowed to silently discard the unknown original budget")
		}
		requireSlice3Receipt(t, "require the original scope despite a valid new restaurant", got, "not_executed", "preference_needs_detail")
	}
	remediationRequireNoEvidence(t, run)
	publishPreferenceQuestion(t, run, "preference_needs_detail", "zh-CN", "预算", "餐厅")
}

func TestSlice3ReplaceBatchRejectsFactOnlyObservation(t *testing.T) {
	f := openSlice3HistoryFixture(t, filepath.Join(t.TempDir(), "runtime.sqlite"), filepath.Join(t.TempDir(), "catalog.sqlite"), replaceBaselineMenu)
	conversation := f.conversation(t)
	fact := f.start(t, conversation, "fact", "土豆盖饭有哪几份？")
	fact.rawCatalog = true
	got := fact.tool("search_dishes", `{"purpose":"discover","filter":{"q":"土豆盖饭"},"intent":{"kind":"fact","source_input_seq":1,
"clauses":[{"kind":"dish_keyword","value":"土豆盖饭","strength":"hard","quote":"土豆盖饭"}]}}`)
	requireSlice3Receipt(t, "a fact result has a real Observation", got, "ok", "")
	ref := slice3Dish("r1", "f2")
	requireSlice3DishResult(t, fact.finish("search", "zh-CN", slice3Select(got, ref)), "search", ref, 1000)
	replaceBaselineRequireRefused(t, f, conversation)
}

func TestSlice3ReplaceBatchRejectsPendingOnlyState(t *testing.T) {
	f := openSlice3HistoryFixture(t, filepath.Join(t.TempDir(), "runtime.sqlite"), filepath.Join(t.TempDir(), "catalog.sqlite"), replaceBaselineMenu)
	conversation := f.conversation(t)
	first := f.start(t, conversation, "only-pending", "推荐，不要猪肉。")
	first.rawCatalog = true
	got := first.tool("search_dishes", `{"purpose":"recommend","intent":{"kind":"recommend","source_input_seq":1,
"clauses":[{"kind":"exclude_ingredient","value":"猪肉","strength":"hard","quote":"不要猪肉"}]}}`)
	requireSlice3Receipt(t, "unverified ingredient is checkpointed", got, "not_executed", "ingredients_unverified")
	remediationRequireNoEvidence(t, first)
	catalogIntegrationJSON(t, f.server, "POST", first.path()+"/cancel", "{}", 200)
	catalogIntegrationRequest(t, f.server, "GET", first.path()+"/events", "", 200)
	requirePreferenceChanges(t, first, 1)

	run := f.start(t, conversation, "replace", "取消不要猪肉的限制，原条件不变换一批。")
	run.rawCatalog = true
	search := strings.Replace(replaceBaselineSearch, `"clauses":[`, `"clauses":[{"kind":"release","value":"exclude_ingredient:猪肉",
"strength":"hard","quote":"取消不要猪肉的限制"},`, 1)
	got = run.tool("search_dishes", search)
	if got.Status == "ok" {
		ref := slice3Dish("r2", "f7")
		requireSlice3DishResult(t, run.finish("recommend", "zh-CN", slice3Select(got, ref)), "recommend", ref, 2000)
		t.Fatal("pending-only task metadata authorized an unscoped replacement")
	}
	requireSlice3Receipt(t, "a rejected task cannot consume the prior blocker", got, "not_executed", "ingredients_unverified")
	remediationRequireNoEvidence(t, run)
	publishPreferenceQuestion(t, run, "ingredients_unverified", "zh-CN", "食材")
}

func TestSlice3ReplaceBatchPreservesObservedTaskAfterReopen(t *testing.T) {
	for _, tc := range []struct {
		name, status, input, query, shop string
		published, catalogChanged        bool
	}{
		{"unrestricted_after_failure", "failed", "请随便推荐一道菜。", `{"purpose":"recommend","intent":{"kind":"recommend","source_input_seq":1,"clauses":[]}}`, "", false, false},
		{"unrestricted_after_cancel", "cancelled", "请随便推荐一道菜。", `{"purpose":"recommend","intent":{"kind":"recommend","source_input_seq":1,"clauses":[]}}`, "", false, false},
		{"scoped_after_failure", "failed", "请推荐沙县小吃15元以内的正餐。", replaceBaselineScopedQuery, "r1", true, false},
		{"scoped_after_cancel", "cancelled", "请推荐沙县小吃15元以内的正餐。", replaceBaselineScopedQuery, "r1", true, false},
		{"scoped_across_catalog_change", "cancelled", "请推荐沙县小吃15元以内的正餐。", replaceBaselineScopedQuery, "r1", true, true},
		{"verified_changes_after_discover", "cancelled", "请推荐沙县小吃15元以内的正餐。", strings.Replace(replaceBaselineScopedQuery, `"purpose":"recommend"`, `"purpose":"discover"`, 1), "r1", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			runtime := filepath.Join(dir, "runtime.sqlite")
			before, after := filepath.Join(dir, "before.sqlite"), filepath.Join(dir, "after.sqlite")
			var conversation string
			if !t.Run("prior", func(t *testing.T) {
				f := openSlice3HistoryFixture(t, runtime, before, replaceBaselineMenu)
				conversation = f.conversation(t)
				if tc.published {
					seed := f.start(t, conversation, "published", tc.input)
					seed.rawCatalog = true
					got := seed.tool("search_dishes", tc.query)
					requireSlice3Receipt(t, "first scoped search", got, "ok", "")
					ref := slice3Dish("r1", "f2")
					requireSlice3DishResult(t, seed.finish("recommend", "zh-CN", slice3Select(got, ref)), "recommend", ref, 1000)
				}
				prior := f.start(t, conversation, "observed", tc.input)
				prior.rawCatalog = true
				got := prior.tool("search_dishes", tc.query)
				requireSlice3Receipt(t, "recommendation task produces a real Observation", got, "ok", "")
				page := slice3Decode[preferenceSearchPage](t, got.Data)
				if page.Conditions.RestaurantID != tc.shop || len(page.Items) < 2 {
					t.Fatalf("the prior search missed its scope or unshown candidates: %s", got.Data)
				}
				if tc.status == "cancelled" {
					catalogIntegrationJSON(t, f.server, "POST", prior.path()+"/cancel", "{}", 200)
				} else {
					const bad = `{"purpose":"recommend","limit":99}`
					for prior.calls < 7 {
						got := prior.tool("search_dishes", bad)
						requireSlice3Receipt(t, "invalid subsequent query", got, "not_executed", "invalid_arguments")
					}
					prior.send("search_dishes", bad)
				}
				catalogIntegrationRequest(t, f.server, "GET", prior.path()+"/events", "", 200)
				snapshot := catalogIntegrationJSON(t, f.server, "GET", prior.path(), "", 200)
				if snapshot["status"] != tc.status {
					t.Fatalf("prior Run expected %s: %+v", tc.status, snapshot)
				}
				prior.assertNoPublication()
			}) {
				return
			}
			menu := replaceBaselineMenu
			if tc.catalogChanged {
				menu += "UPDATE food_variants SET price_fen=2999 WHERE id='f4:base';"
			}
			f := openSlice3HistoryFixture(t, runtime, after, menu)
			if (bootstrapSHA(t, before) != bootstrapSHA(t, after)) != tc.catalogChanged {
				t.Fatal("the fixture Catalog digest did not match the expected change")
			}
			next := f.start(t, conversation, "replace", "原条件不变，换一批。")
			next.rawCatalog = true
			got := next.tool("search_dishes", replaceBaselineSearch)
			requireSlice3Receipt(t, "a known task may replace its batch", got, "ok", "")
			page := slice3Decode[preferenceSearchPage](t, got.Data)
			if page.Conditions.RestaurantID != tc.shop {
				t.Fatalf("replacement changed the original restaurant: %s", got.Data)
			}
			if tc.shop == "" {
				if page.Conditions.Budget != nil || len(page.Conditions.ExcludedFoods) != 0 {
					t.Fatalf("the unrestricted task gained constraints: %s", got.Data)
				}
				ref := slice3Dish("r2", "f7")
				requireSlice3DishResult(t, next.finish("recommend", "zh-CN", slice3Select(got, ref)), "recommend", ref, 2000)
			} else {
				requirePreferenceBudget(t, page.Conditions, page.Items, 1500)
				var excluded []string
				if tc.published && !tc.catalogChanged {
					excluded = []string{"f2"}
				}
				if !slices.Equal(page.Conditions.ExcludedFoods, excluded) {
					t.Fatalf("replacement exclusions should be limited to published cards: %s", got.Data)
				}
				ref := slice3Dish("r1", "f3")
				requireSlice3DishResult(t, next.finish("recommend", "zh-CN", slice3Select(got, ref)), "recommend", ref, 1200)
			}
		})
	}
}

func TestSlice3ReplaceBatchUsesObservationFromEarlierInputRevision(t *testing.T) {
	dir := t.TempDir()
	f := openSlice3HistoryFixture(t, filepath.Join(dir, "runtime.sqlite"), filepath.Join(dir, "catalog.sqlite"), replaceBaselineMenu)
	run := f.start(t, f.conversation(t), "first", "请推荐沙县小吃15元以内的正餐。")
	run.rawCatalog = true
	got := run.tool("search_dishes", replaceBaselineScopedQuery)
	requireSlice3Receipt(t, "first input establishes a task", got, "ok", "")

	catalogIntegrationJSON(t, f.server, "POST", run.path()+"/inputs", `{"client_input_id":"replacement","text":"原条件不变，换一批。"}`, 202)
	stale := run.tool("search_dishes", replaceBaselineScopedQuery)
	requireSlice3Receipt(t, "old revision is stale after Append", stale, "not_executed", "input_changed")
	replacement := strings.ReplaceAll(replaceBaselineSearch, `"source_input_seq":1`, `"source_input_seq":2`)
	got = run.tool("search_dishes", replacement)
	if got.Status != "ok" || got.ID == "" || got.InputRev != 2 {
		t.Fatalf("supported replacement in the current input did not execute: %+v", got)
	}
	page := slice3Decode[preferenceSearchPage](t, got.Data)
	requirePreferenceBudget(t, page.Conditions, page.Items, 1500)
	if page.Conditions.RestaurantID != "r1" || len(page.Conditions.ExcludedFoods) != 0 {
		t.Fatalf("the unshown earlier Observation can establish scope without excluding any dishes: %s", got.Data)
	}
	ref := slice3Dish("r1", "f2")
	requireSlice3DishResult(t, run.finish("recommend", "zh-CN", slice3Select(got, ref)), "recommend", ref, 1000)
}

func TestSlice3ReplaceBatchMissingBasisSurvivesAppend(t *testing.T) {
	dir := t.TempDir()
	f := openSlice3HistoryFixture(t, filepath.Join(dir, "runtime.sqlite"), filepath.Join(dir, "catalog.sqlite"), replaceBaselineMenu)
	run := f.start(t, f.conversation(t), "replace", "原条件不变，换一批。")
	run.rawCatalog = true
	got := run.tool("search_dishes", replaceBaselineSearch)
	requireSlice3Receipt(t, "revision one has no prior task", got, "not_executed", "preference_needs_detail")

	catalogIntegrationJSON(t, f.server, "POST", run.path()+"/inputs", `{"client_input_id":"continue","text":"原条件不变，继续。"}`, 202)
	const continuation = `{"purpose":"recommend","intent":{"kind":"recommend","source_input_seq":2,"clauses":[]}}`
	got = run.tool("search_dishes", continuation)
	requireSlice3Receipt(t, "a stale revision cannot execute", got, "not_executed", "input_changed")
	got = run.tool("search_dishes", continuation)
	requireSlice3Receipt(t, "an empty newer scope still cannot replace an unknown task", got, "not_executed", "preference_needs_detail")
	remediationRequireNoEvidence(t, run)

	catalogIntegrationJSON(t, f.server, "POST", run.path()+"/inputs", `{"client_input_id":"restated","text":"请推荐沙县小吃15元以内的正餐。"}`, 202)
	scoped := strings.ReplaceAll(replaceBaselineScopedQuery, `"source_input_seq":1`, `"source_input_seq":3`)
	got = run.tool("search_dishes", scoped)
	requireSlice3Receipt(t, "revision two is now stale", got, "not_executed", "input_changed")
	got = run.tool("search_dishes", scoped)
	if got.Status != "ok" || got.ID == "" || got.InputRev != 3 {
		t.Fatalf("a newer input with explicit conditions could not start a recommendation: %+v", got)
	}
	page := slice3Decode[preferenceSearchPage](t, got.Data)
	requirePreferenceBudget(t, page.Conditions, page.Items, 1500)
	if page.Conditions.RestaurantID != "r1" {
		t.Fatalf("the restored scope lost its explicit restaurant: %s", got.Data)
	}
	ref := slice3Dish("r1", "f2")
	requireSlice3DishResult(t, run.finish("recommend", "zh-CN", slice3Select(got, ref)), "recommend", ref, 1000)
}
