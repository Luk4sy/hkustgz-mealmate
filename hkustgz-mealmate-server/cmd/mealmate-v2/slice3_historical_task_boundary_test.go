package main

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const historicalTaskAInput = "请推荐沙县小吃15元以内的正餐。"
const historicalTaskBInput = "请推荐兰州拉面20元以内的正餐。"
const historicalTaskBQuery = `{"purpose":"recommend","intent":{"kind":"recommend","source_input_seq":1,
"clauses":[{"kind":"restaurant","value":"r2","strength":"hard","quote":"兰州拉面"}],
"budget":{"op":"lte","amount_fen":2000,"quote":"20元以内"}}}`
const historicalTaskMenu = replaceBaselineMenu + `
INSERT INTO food(id,code,restaurant_id,name,category,review_hold,meal_role,review_status)
VALUES ('f9','f9','r2','鸡肉盖饭','盖饭',0,'main_meal','confirmed');
INSERT INTO food_variants(id,food_id,name,position,price_fen,price_basis)
VALUES ('f9:base','f9','标准份',0,1800,'listed');
UPDATE seed_manifest SET target_counts_json='{"restaurants":3,"foods":9,"variants":9,"review_hold":0}' WHERE id=1;`

func TestSlice3HistoricalTaskBoundaryAfterUnobservedTask(t *testing.T) {
	for _, status := range []string{"failed", "cancelled"} {
		t.Run(status, func(t *testing.T) {
			dir := t.TempDir()
			runtime := filepath.Join(dir, "runtime.sqlite")
			var conversation string
			if !t.Run("seed", func(t *testing.T) {
				f := openSlice3HistoryFixture(t, runtime, filepath.Join(dir, "initial.sqlite"), historicalTaskMenu)
				conversation = f.conversation(t)
				publishHistoricalTaskA(t, f, conversation)
				settleUnobservedHistoricalTaskB(t, f, conversation, status)
			}) {
				return
			}
			if !t.Run("reopen", func(t *testing.T) {
				f := openSlice3HistoryFixture(t, runtime, filepath.Join(dir, "reopened.sqlite"), historicalTaskMenu)
				requireHistoricalTaskClarification(t, f, conversation, "replace")
			}) {
				return
			}
			f := openSlice3HistoryFixture(t, runtime, filepath.Join(dir, "reopened-again.sqlite"), historicalTaskMenu)
			requireHistoricalTaskClarification(t, f, conversation, "replace-again")
		})
	}
}

func TestSlice3HistoricalTaskBoundaryPositiveControls(t *testing.T) {
	for _, tc := range []struct {
		name, restaurant, food string
		budget, price          int64
		exclusions             []string
	}{
		{"task_A_only", "r1", "f3", 1500, 1200, []string{"f2"}},
		{"fact_after_task_A", "r1", "f3", 1500, 1200, []string{"f2"}},
		{"task_B_observed_without_publication", "r2", "f7", 2000, 2000, []string{"f2"}},
		{"task_B_published", "r2", "f9", 2000, 1800, []string{"f2", "f7"}},
		{"task_B_corrected_cursor_and_quote", "r2", "f9", 2000, 1800, []string{"f2", "f7"}},
		{"task_B_corrected_cursor_with_replacement", "r2", "f9", 2000, 1800, []string{"f2", "f7"}},
		{"explicit_task_after_failed_B", "r2", "f9", 2000, 1800, []string{"f2", "f7"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			runtime := filepath.Join(dir, "runtime.sqlite")
			var conversation string
			if !t.Run("seed", func(t *testing.T) {
				f := openSlice3HistoryFixture(t, runtime, filepath.Join(dir, "initial.sqlite"), historicalTaskMenu)
				conversation = f.conversation(t)
				publishHistoricalTaskA(t, f, conversation)
				switch tc.name {
				case "fact_after_task_A":
					fact := f.start(t, conversation, "fact", "兰州拉面有土豆盖饭吗？")
					fact.rawCatalog = true
					got := fact.tool("search_dishes", `{"purpose":"discover","filter":{"q":"土豆盖饭"},"intent":{"kind":"fact","source_input_seq":1,
"clauses":[{"kind":"restaurant","value":"r2","strength":"hard","quote":"兰州拉面"},
{"kind":"dish_keyword","value":"土豆盖饭","strength":"hard","quote":"土豆盖饭"}]}}`)
					requireSlice3Receipt(t, "independent fact lookup", got, "ok", "")
					ref := slice3Dish("r2", "f7")
					requireSlice3DishResult(t, fact.finish("search", "zh-CN", slice3Select(got, ref)), "search", ref, 2000)
				case "task_B_observed_without_publication", "task_B_published", "task_B_corrected_cursor_and_quote", "task_B_corrected_cursor_with_replacement":
					publishHistoricalTaskB(t, f, conversation, "task-b", tc.name != "task_B_observed_without_publication",
						strings.HasPrefix(tc.name, "task_B_corrected_cursor"), tc.name == "task_B_corrected_cursor_with_replacement")
				case "explicit_task_after_failed_B":
					settleUnobservedHistoricalTaskB(t, f, conversation, "failed")
				}
			}) {
				return
			}
			if tc.name == "explicit_task_after_failed_B" {
				if !t.Run("explicit_request", func(t *testing.T) {
					f := openSlice3HistoryFixture(t, runtime, filepath.Join(dir, "explicit.sqlite"), historicalTaskMenu)
					publishHistoricalTaskB(t, f, conversation, "explicit-task", true, false, false)
				}) {
					return
				}
			}
			f := openSlice3HistoryFixture(t, runtime, filepath.Join(dir, "reopened.sqlite"), historicalTaskMenu)
			next := f.start(t, conversation, "replace", "原条件不变，换一批。")
			next.rawCatalog = true
			got := next.tool("search_dishes", replaceBaselineSearch)
			requireSlice3Receipt(t, "latest observed recommendation task may replace its batch", got, "ok", "")
			page := slice3Decode[preferenceSearchPage](t, got.Data)
			requirePreferenceBudget(t, page.Conditions, page.Items, tc.budget)
			if page.Conditions.RestaurantID != tc.restaurant || !slices.Equal(page.Conditions.ExcludedFoods, tc.exclusions) {
				t.Fatalf("expected restaurant %s with only published foods %v excluded, got %s", tc.restaurant, tc.exclusions, got.Data)
			}
			ref := slice3Dish(tc.restaurant, tc.food)
			requireSlice3DishResult(t, next.finish("recommend", "zh-CN", slice3Select(got, ref)), "recommend", ref, tc.price)
		})
	}
}

func publishHistoricalTaskA(t *testing.T, f *slice3Fixture, conversation string) {
	t.Helper()
	run := f.start(t, conversation, "task-a", historicalTaskAInput)
	run.rawCatalog = true
	got := run.tool("search_dishes", replaceBaselineScopedQuery)
	requireSlice3Receipt(t, "task A lookup", got, "ok", "")
	page := slice3Decode[preferenceSearchPage](t, got.Data)
	requirePreferenceBudget(t, page.Conditions, page.Items, 1500)
	if page.Conditions.RestaurantID != "r1" || len(page.Items) != 2 {
		t.Fatalf("task A needs two observed candidates in r1: %s", got.Data)
	}
	ref := slice3Dish("r1", "f2")
	requireSlice3DishResult(t, run.finish("recommend", "zh-CN", slice3Select(got, ref)), "recommend", ref, 1000)
}

func publishHistoricalTaskB(t *testing.T, f *slice3Fixture, conversation, clientID string, publish, correctCursor, replaceBatch bool) {
	t.Helper()
	input, query := historicalTaskBInput, historicalTaskBQuery
	if replaceBatch {
		input += "换一批。"
		query = strings.Replace(query, `"clauses":[`, `"clauses":[{"kind":"replace_batch","value":"previous_recommendations","strength":"hard","quote":"换一批"},`, 1)
		query = strings.Replace(query, `"intent":`, `"changes":[{"field":"excluded_food_ids","op":"set","value":"previous_recommendations","source_input_seq":1}],"intent":`, 1)
	}
	run := f.start(t, conversation, clientID, input)
	run.rawCatalog = true
	if correctCursor {
		invalid := strings.Replace(query, `"purpose":"recommend",`, `"purpose":"recommend","cursor":"missing",`, 1)
		invalid = strings.Replace(invalid, `"quote":"兰州拉面"`, `"quote":"兰州拉面20元以内"`, 1)
		failed := run.tool("search_dishes", invalid)
		requireSlice3Receipt(t, "the first request did not establish B", failed, "not_executed", "invalid_cursor")
		remediationRequireNoEvidence(t, run)
	}
	got := run.tool("search_dishes", query)
	requireSlice3Receipt(t, "task B lookup", got, "ok", "")
	page := slice3Decode[preferenceSearchPage](t, got.Data)
	requirePreferenceBudget(t, page.Conditions, page.Items, 2000)
	if page.Conditions.RestaurantID != "r2" || len(page.Items) != 2 {
		t.Fatalf("task B needs two observed candidates in r2: %s", got.Data)
	}
	if publish {
		ref := slice3Dish("r2", "f7")
		requireSlice3DishResult(t, run.finish("recommend", "zh-CN", slice3Select(got, ref)), "recommend", ref, 2000)
		return
	}
	catalogIntegrationJSON(t, f.server, "POST", run.path()+"/cancel", "{}", 200)
	catalogIntegrationRequest(t, f.server, "GET", run.path()+"/events", "", 200)
	run.assertNoPublication()
}

func settleUnobservedHistoricalTaskB(t *testing.T, f *slice3Fixture, conversation, status string) {
	t.Helper()
	run := f.start(t, conversation, "task-b", historicalTaskBInput)
	run.rawCatalog = true
	invalid := strings.Replace(historicalTaskBQuery, `"purpose":"recommend",`, `"purpose":"recommend","cursor":"missing",`, 1)
	got := run.tool("search_dishes", invalid)
	requireSlice3Receipt(t, "task B search with an invalid cursor", got, "not_executed", "invalid_cursor")
	if status == "cancelled" {
		catalogIntegrationJSON(t, f.server, "POST", run.path()+"/cancel", "{}", 200)
	} else {
		for run.calls < 7 {
			got = run.tool("search_dishes", invalid)
			requireSlice3Receipt(t, "task B cursor remains invalid", got, "not_executed", "invalid_cursor")
		}
		run.send("search_dishes", invalid)
	}
	replaceBaselineRequireNoResult(t, run, status)
}

func requireHistoricalTaskClarification(t *testing.T, f *slice3Fixture, conversation, clientID string) {
	t.Helper()
	next := f.start(t, conversation, clientID, "原条件不变，换一批。")
	next.rawCatalog = true
	got := next.tool("search_dishes", replaceBaselineSearch)
	if got.Status == "ok" {
		page := slice3Decode[preferenceSearchPage](t, got.Data)
		requirePreferenceBudget(t, page.Conditions, page.Items, 1500)
		ref := slice3Dish("r1", "f3")
		requireSlice3DishResult(t, next.finish("recommend", "zh-CN", slice3Select(got, ref)), "recommend", ref, 1200)
		t.Fatal("replacement crossed unobserved task B and published older r1/f3 (1200 fen) under task A's 1500-fen limit in SSE, Snapshot, Locate and History")
	}
	requireSlice3Receipt(t, "replacement must ask for the latest task conditions", got, "not_executed", "preference_needs_detail")
	remediationRequireNoEvidence(t, next)
	publishPreferenceQuestion(t, next, "preference_needs_detail", "zh-CN", "原来的用餐条件")
}

func TestSlice3HistoricalTaskBoundaryAfterAppend(t *testing.T) {
	dir := t.TempDir()
	f := openSlice3HistoryFixture(t, filepath.Join(dir, "runtime.sqlite"), filepath.Join(dir, "catalog.sqlite"), historicalTaskMenu)
	run := f.start(t, f.conversation(t), "appended-tasks", historicalTaskAInput)
	run.rawCatalog = true
	got := run.tool("search_dishes", replaceBaselineScopedQuery)
	requireSlice3Receipt(t, "task A lookup", got, "ok", "")

	catalogIntegrationJSON(t, f.server, "POST", run.path()+"/inputs", slice3Encode(t, map[string]string{
		"client_input_id": "task-b", "text": historicalTaskBInput,
	}), 202)
	invalid := strings.Replace(historicalTaskBQuery, `"purpose":"recommend",`, `"purpose":"recommend","cursor":"missing",`, 1)
	invalid = strings.ReplaceAll(invalid, `"source_input_seq":1`, `"source_input_seq":2`)
	got = run.tool("search_dishes", invalid)
	requireSlice3Receipt(t, "task A model call becomes stale", got, "not_executed", "input_changed")
	got = run.tool("search_dishes", invalid)
	requireSlice3Receipt(t, "task B search receives the invalid cursor rejection", got, "not_executed", "invalid_cursor")

	catalogIntegrationJSON(t, f.server, "POST", run.path()+"/inputs", `{"client_input_id":"replace","text":"原条件不变，换一批。"}`, 202)
	replace := strings.ReplaceAll(replaceBaselineSearch, `"source_input_seq":1`, `"source_input_seq":3`)
	got = run.tool("search_dishes", replace)
	requireSlice3Receipt(t, "task B model call becomes stale", got, "not_executed", "input_changed")
	got = run.tool("search_dishes", replace)
	if got.Status == "ok" {
		page := slice3Decode[preferenceSearchPage](t, got.Data)
		requirePreferenceBudget(t, page.Conditions, page.Items, 1500)
		ref := slice3Dish("r1", "f2")
		requireSlice3DishResult(t, run.finish("recommend", "zh-CN", slice3Select(got, ref)), "recommend", ref, 1000)
		t.Fatal("replacement crossed a newer task boundary within the Run and published the first input's r1/f2 at 1000 fen")
	}
	requireSlice3Receipt(t, "replacement must obtain the latest task conditions", got, "not_executed", "preference_needs_detail")
	run.assertNoPublication()
	var observations int
	err := f.service.runtimeDB.QueryRowContext(t.Context(), `
SELECT count(*) FROM v2_catalog_observation WHERE run_id=? AND input_rev>1`, run.id).Scan(&observations)
	if err != nil || observations != 0 {
		t.Fatalf("unobserved task or replacement created evidence: count=%d err=%v", observations, err)
	}
	result := run.publish(slice3Encode(t, preferenceDialogue("preference_needs_detail", "zh-CN", 3)))
	if result.Kind != "clarify" || len(result.Items) != 0 || len(result.Alternatives) != 0 || !strings.Contains(result.Text, "原来的用餐条件") {
		t.Fatalf("replacement did not produce the existing card-free clarification: %+v", result)
	}
}
