package main

import (
	"path/filepath"
	"slices"
	"testing"
)

func TestSlice3RemediationTaskStateAfterCancelledUpdate(t *testing.T) {
	f := newPreferenceFixture(t)
	conversation := f.conversation(t)
	_, _ = seedPreferenceLunch(t, f, conversation, "original", "沙县小吃最多15元。",
		1500, "", "r1", slice3Dish("r1", "f2"), 1000)

	update := f.start(t, conversation, "update", "预算改成11元以内。")
	update.rawCatalog = true
	change := remediationIntent{Kind: "recommend", Seq: 1,
		Budget: &remediationBudget{Op: "lte", Amount: remediationFen(1100), Quote: "11元以内"}}
	receipt := update.tool("search_dishes", slice3Encode(t, remediationSearch(change, nil)))
	requireSlice3Receipt(t, "updated task condition is accepted before cancellation", receipt, "ok", "")
	page := slice3Decode[preferenceSearchPage](t, receipt.Data)
	saved := requirePreferenceChanges(t, update, 1, "max_price_fen")
	requirePreferenceBudget(t, saved, page.Items, 1100)

	catalogIntegrationJSON(t, f.server, "POST", update.path()+"/cancel", "{}", 200)
	catalogIntegrationRequest(t, f.server, "GET", update.path()+"/events", "", 200)
	cancelled := catalogIntegrationJSON(t, f.server, "GET", update.path(), "", 200)
	if cancelled["status"] != "cancelled" {
		t.Fatalf("expected cancellation, got %v", cancelled)
	}
	update.assertNoPublication()

	replacement := f.start(t, conversation, "replace", "再换一批。")
	replacement.rawCatalog = true
	intent := remediationIntent{Kind: "recommend", Seq: 1, Clauses: []remediationClause{
		{"replace_batch", "previous_recommendations", "hard", "换一批"},
	}}
	got := replacement.tool("search_dishes", slice3Encode(t, remediationSearch(intent, nil,
		preferenceSet("excluded_food_ids", "previous_recommendations"))))
	requireSlice3Receipt(t, "replacement uses the new cancelled-run budget", got, "empty", "")
	page = slice3Decode[preferenceSearchPage](t, got.Data)
	if page.Conditions.Budget == nil || *page.Conditions.Budget != 1100 || page.Conditions.RestaurantID != "r1" || !slices.Equal(page.Conditions.ExcludedFoods, []string{"f2"}) {
		t.Fatalf("cancelled update lost the original shop or included unshown items in the exclusion list: %s", got.Data)
	}
	final := replacement.finish("no_results", "zh-CN", slice3FinishRef{ObservationID: got.ID})
	if final.Kind != "no_results" || len(final.Items) != 0 {
		t.Fatalf("unexpected result after applying the cancelled-run budget: %+v", final)
	}

	other := f.start(t, f.conversation(t), "unrelated", "推荐一道菜。")
	other.rawCatalog = true
	independent := remediationIntent{Kind: "recommend", Seq: 1}
	got = other.tool("search_dishes", slice3Encode(t, remediationSearch(independent, nil)))
	requireSlice3Receipt(t, "another conversation has independent conditions", got, "ok", "")
	page = slice3Decode[preferenceSearchPage](t, got.Data)
	if page.Conditions.Budget != nil || page.Conditions.RestaurantID != "" || len(page.Conditions.ExcludedFoods) != 0 {
		t.Fatalf("task constraints leaked between conversations: %s", got.Data)
	}
}

func TestSlice3RemediationTaskStateAfterCatalogDigestChange(t *testing.T) {
	dir := t.TempDir()
	runtimePath := filepath.Join(dir, "runtime.sqlite")
	before := filepath.Join(dir, "before.sqlite")
	after := filepath.Join(dir, "after.sqlite")
	var conversation string
	if !t.Run("commit_and_exclude", func(t *testing.T) {
		f := openSlice3HistoryFixture(t, runtimePath, before, preferenceMenuSetup)
		conversation = f.conversation(t)
		_, _ = seedPreferenceLunch(t, f, conversation, "original", "沙县小吃最多15元。",
			1500, "", "r1", slice3Dish("r1", "f2"), 1000)
		run := f.start(t, conversation, "exclude", "再换一批。")
		run.rawCatalog = true
		intent := remediationIntent{Kind: "recommend", Seq: 1, Clauses: []remediationClause{
			{"replace_batch", "previous_recommendations", "hard", "换一批"},
		}}
		got := run.tool("search_dishes", slice3Encode(t, remediationSearch(intent, nil,
			preferenceSet("excluded_food_ids", "previous_recommendations"))))
		requireSlice3Receipt(t, "replace the first published dish", got, "ok", "")
		requireSlice3DishResult(t, run.finish("recommend", "zh-CN",
			slice3Select(got, slice3Dish("r1", "f3"))), "recommend", slice3Dish("r1", "f3"), 1200)
	}) {
		return
	}
	f := openSlice3HistoryFixture(t, runtimePath, after, preferenceMenuSetup+"UPDATE restaurant SET active=0 WHERE id='r1';")
	if bootstrapSHA(t, before) == bootstrapSHA(t, after) {
		t.Fatal("Catalog digest must change in this fixture")
	}

	resumed := f.start(t, conversation, "resume", "原条件不变继续推荐。")
	resumed.rawCatalog = true
	intent := remediationIntent{Kind: "recommend", Seq: 1}
	got := resumed.tool("search_dishes", slice3Encode(t, remediationSearch(intent, nil)))
	requireSlice3Receipt(t, "a removed prior restaurant cannot become an unscoped recommendation", got, "not_executed", "invalid_restaurant_id")
	remediationRequireNoEvidence(t, resumed)
	catalogIntegrationJSON(t, f.server, "POST", resumed.path()+"/cancel", "{}", 200)
	catalogIntegrationRequest(t, f.server, "GET", resumed.path()+"/events", "", 200)

	replaced := f.start(t, conversation, "switch-shop", "换成兰州拉面，预算不变。")
	replaced.rawCatalog = true
	intent.Clauses = []remediationClause{{"restaurant", "r2", "hard", "兰州拉面"}}
	intent.Budget = &remediationBudget{Op: "keep", Quote: "预算不变"}
	got = replaced.tool("search_dishes", slice3Encode(t, remediationSearch(intent, nil)))
	requireSlice3Receipt(t, "an explicit valid shop replaces the old scope, retaining budget", got, "ok", "")
	page := slice3Decode[preferenceSearchPage](t, got.Data)
	requirePreferenceBudget(t, page.Conditions, page.Items, 1500)
	if page.Conditions.RestaurantID != "r2" || len(page.Conditions.ExcludedFoods) != 0 ||
		len(page.Items) != 2 || page.Items[0].Ref.RestaurantID != "r2" || page.Items[1].Ref != slice3Dish("r2", "f7") {
		t.Fatalf("replacement used an old exclusion or unrelated item: %s", got.Data)
	}
	ref := slice3Dish("r2", "f7")
	requireSlice3DishResult(t, replaced.finish("recommend", "zh-CN", slice3Select(got, ref)), "recommend", ref, 900)
}

func TestSlice3RemediationPendingConditionAfterCancellation(t *testing.T) {
	f := newPreferenceFixture(t)
	conversation := f.conversation(t)
	_, _ = seedPreferenceLunch(t, f, conversation, "original", "沙县小吃最多15元。",
		1500, "", "r1", slice3Dish("r1", "f2"), 1000)
	cancel := func(run *slice3Run) {
		t.Helper()
		catalogIntegrationJSON(t, f.server, "POST", run.path()+"/cancel", "{}", 200)
		catalogIntegrationRequest(t, f.server, "GET", run.path()+"/events", "", 200)
		snapshot := catalogIntegrationJSON(t, f.server, "GET", run.path(), "", 200)
		if snapshot["status"] != "cancelled" {
			t.Fatalf("expected cancelled Run, got %v", snapshot)
		}
		run.assertNoPublication()
	}

	restrict := f.start(t, conversation, "new-restriction", "不要猪肉，继续推荐。")
	restrict.rawCatalog = true
	intent := remediationIntent{Kind: "recommend", Seq: 1, Clauses: []remediationClause{
		{"exclude_ingredient", "猪肉", "hard", "不要猪肉"},
	}}
	blocked := restrict.tool("search_dishes", slice3Encode(t, remediationSearch(intent, nil)))
	requireSlice3Receipt(t, "hard request cannot be verified by the fixture Catalog", blocked, "not_executed", "ingredients_unverified")
	remediationRequireNoEvidence(t, restrict)
	cancel(restrict)
	state := requirePreferenceChanges(t, restrict, 1)
	if state.Budget == nil || *state.Budget != 1500 || state.RestaurantID != "r1" {
		t.Fatalf("saving unresolved intent lost existing conditions: %+v", state)
	}
	var count int
	err := f.service.runtimeDB.QueryRowContext(t.Context(), `
SELECT COUNT(*) FROM v2_constraint_state s, json_each(s.state_json, '$.pending_intent') p
WHERE s.run_id=? AND json_extract(p.value,'$.kind')='exclude_ingredient'
  AND json_extract(p.value,'$.value')='猪肉' AND json_extract(p.value,'$.run_id')=?
  AND json_extract(p.value,'$.source_input_seq')=1`, restrict.id, restrict.id).Scan(&count)
	if err != nil || count != 1 {
		t.Fatalf("cancelled Run did not persist the unresolved condition and original provenance: %d %v", count, err)
	}

	release := f.start(t, conversation, "aborted-release", "取消不吃猪肉这个限制。")
	release.rawCatalog = true
	intent.Clauses = []remediationClause{{"release", "exclude_ingredient:猪肉", "hard", "取消不吃猪肉这个限制"}}
	got := release.tool("search_dishes", slice3Encode(t, remediationSearch(intent, nil)))
	requireSlice3Receipt(t, "the release may be used by its current Run", got, "ok", "")
	cancel(release)

	continued := f.start(t, conversation, "keep-restriction", "按原来要求继续推荐。")
	continued.rawCatalog = true
	intent.Clauses = nil
	blocked = continued.tool("search_dishes", slice3Encode(t, remediationSearch(intent, nil)))
	requireSlice3Receipt(t, "a cancelled release cannot drop the prior hard requirement", blocked, "not_executed", "ingredients_unverified")
	publishPreferenceQuestion(t, continued, "ingredients_unverified", "zh-CN", "食材")

	explicit := f.start(t, conversation, "committed-release", "取消不吃猪肉这个限制。")
	explicit.rawCatalog = true
	intent.Clauses = []remediationClause{{"release", "exclude_ingredient:猪肉", "hard", "取消不吃猪肉这个限制"}}
	got = explicit.tool("search_dishes", slice3Encode(t, remediationSearch(intent, nil)))
	requireSlice3Receipt(t, "an explicit valid release can complete", got, "ok", "")
	ref := slice3Dish("r1", "f2")
	requireSlice3DishResult(t, explicit.finish("recommend", "zh-CN", slice3Select(got, ref)), "recommend", ref, 1000)
	requirePendingMetadataOnly(t, explicit, false)

	next := f.start(t, conversation, "after-committed-release", "继续推荐吧。")
	next.rawCatalog = true
	intent.Clauses = nil
	got = next.tool("search_dishes", slice3Encode(t, remediationSearch(intent, nil)))
	requireSlice3Receipt(t, "a committed release no longer guards later Runs", got, "ok", "")
	requireSlice3DishResult(t, next.finish("recommend", "zh-CN", slice3Select(got, ref)), "recommend", ref, 1000)
}

func TestSlice3RemediationPendingConditionAfterFailure(t *testing.T) {
	f := newPreferenceFixture(t)
	conversation := f.conversation(t)
	failed := f.start(t, conversation, "failed-hard", "不要猪肉，继续推荐。")
	failed.rawCatalog = true
	intent := remediationIntent{Kind: "recommend", Seq: 1, Clauses: []remediationClause{
		{"exclude_ingredient", "猪肉", "hard", "不要猪肉"},
	}}
	got := failed.tool("search_dishes", slice3Encode(t, remediationSearch(intent, nil)))
	requireSlice3Receipt(t, "the user's hard constraint requires evidence", got, "not_executed", "ingredients_unverified")
	remediationRequireNoEvidence(t, failed)
	const wrongFinish = `{"kind":"chat","locale":"zh-CN"}`
	for failed.calls < 7 {
		got = failed.tool("finish", wrongFinish)
		requireSlice3Receipt(t, "block publication on the unresolved condition", got, "not_executed", "ingredients_unverified")
	}
	failed.send("finish", wrongFinish)
	catalogIntegrationRequest(t, f.server, "GET", failed.path()+"/events", "", 200)
	snapshot := catalogIntegrationJSON(t, f.server, "GET", failed.path(), "", 200)
	if snapshot["status"] != "failed" {
		t.Fatalf("expected failed Run, got %v", snapshot)
	}
	failed.assertNoPublication()
	requirePreferenceChanges(t, failed, 1)
	var pending int
	if err := f.service.runtimeDB.QueryRowContext(t.Context(), `
SELECT COUNT(*) FROM v2_constraint_state s, json_each(s.state_json, '$.pending_intent') p
WHERE s.run_id=? AND json_extract(p.value,'$.run_id')=?
  AND json_extract(p.value,'$.source_input_seq')=1
  AND json_extract(p.value,'$.value')='猪肉'`, failed.id, failed.id).Scan(&pending); err != nil || pending != 1 {
		t.Fatalf("failed Run did not preserve sourced pending state: %d %v", pending, err)
	}

	next := f.start(t, conversation, "after-failed-hard", "按原来条件推荐。")
	next.rawCatalog = true
	intent.Clauses = nil
	got = next.tool("search_dishes", slice3Encode(t, remediationSearch(intent, nil)))
	requireSlice3Receipt(t, "later Run inherits failed Run's hard constraint", got, "not_executed", "ingredients_unverified")
	remediationRequireNoEvidence(t, next)
	publishPreferenceQuestion(t, next, "ingredients_unverified", "zh-CN", "食材")
}

func TestSlice3RemediationCommittedBudgetClearsOlderBlocker(t *testing.T) {
	for _, tc := range []struct {
		name   string
		append bool
	}{
		{"same_run", true},
		{"prior_run", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPreferenceFixture(t)
			conversation := f.conversation(t)
			run := f.start(t, conversation, "missing-base", "预算提高两块。")
			run.rawCatalog = true
			intent := remediationIntent{Kind: "recommend", Seq: 1,
				Budget: &remediationBudget{Op: "raise", Delta: remediationFen(200), Quote: "预算提高两块"}}
			got := run.tool("search_dishes", slice3Encode(t, remediationSearch(intent, nil)))
			requireSlice3Receipt(t, "relative budget needs a base", got, "not_executed", "budget_base_missing")

			const explicit = "预算改为15元以内。"
			if tc.append {
				catalogIntegrationJSON(t, f.server, "POST", run.path()+"/inputs",
					slice3Encode(t, map[string]string{"client_input_id": "new-cap", "text": explicit}), 202)
				stale := run.tool("finish", `{"kind":"chat","locale":"zh-CN"}`)
				requireSlice3Receipt(t, "the original revision cannot publish", stale, "not_executed", "input_changed")
				intent.Seq = 2
			} else {
				publishPreferenceQuestion(t, run, "budget_base_missing", "zh-CN", "预算")
				run = f.start(t, conversation, "new-cap", explicit)
				run.rawCatalog = true
			}

			intent.Budget = &remediationBudget{Op: "lte", Amount: remediationFen(1500), Quote: "15元以内"}
			got = run.tool("search_dishes", slice3Encode(t, remediationSearch(intent, nil)))
			if got.Status != "ok" || got.ID == "" || got.InputRev != intent.Seq || got.Code != "" {
				t.Fatalf("the replacement cap must commit with an Observation for input %d: %+v", intent.Seq, got)
			}
			saved := requirePreferenceChanges(t, run, 1, "max_price_fen")
			initial := slice3Decode[preferenceSearchPage](t, got.Data)
			requirePreferenceBudget(t, saved, initial.Items, 1500)
			catalogIntegrationJSON(t, f.server, "POST", run.path()+"/cancel", "{}", 200)
			catalogIntegrationRequest(t, f.server, "GET", run.path()+"/events", "", 200)
			run.assertNoPublication()

			next := f.start(t, conversation, "keep-cap", "按原来条件继续推荐。")
			next.rawCatalog = true
			intent = remediationIntent{Kind: "recommend", Seq: 1}
			got = next.tool("search_dishes", slice3Encode(t, remediationSearch(intent, nil)))
			requireSlice3Receipt(t, "the resolved blocker must not revive after cancellation", got, "ok", "")
			page := slice3Decode[preferenceSearchPage](t, got.Data)
			requirePreferenceBudget(t, page.Conditions, page.Items, 1500)
			ref := slice3Dish("r1", "f2")
			requireSlice3DishResult(t, next.finish("recommend", "zh-CN", slice3Select(got, ref)), "recommend", ref, 1000)
		})
	}
}
