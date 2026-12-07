package main

import (
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/catalog"
	"trpc.group/trpc-go/trpc-agent-go/model"
)

// These regressions exercise the three review findings through HTTP, SDK, and SQLite.
func TestSlice3RemediationReviewEarlyIntentBinding(t *testing.T) {
	const input = "请推荐沙县小吃15元以内的正餐。"
	correct := remediationIntent{
		Kind:    "recommend",
		Seq:     1,
		Clauses: []remediationClause{{"restaurant", "r1", "hard", "沙县小吃"}},
		Budget:  &remediationBudget{Op: "lte", Amount: remediationFen(1500), Quote: "15元以内"},
	}
	args := slice3Encode(t, remediationSearch(correct, nil))
	f := newPreferenceFixture(t)
	for _, tc := range []struct {
		name, firstArgs, code string
	}{
		{"invalid_cursor", `{"purpose":"recommend","cursor":"not-issued","intent":{"kind":"fact","source_input_seq":1,"clauses":[]}}`, "invalid_cursor"},
		{"invalid_arguments", `{"purpose":"recommend","limit":99,"intent":{"kind":"fact","source_input_seq":1,"clauses":[]}}`, "invalid_arguments"},
		{"invalid_intent_source", `{"purpose":"recommend","intent":{"kind":"fact","source_input_seq":2,"clauses":[]}}`, "invalid_intent_source"},
		{"condition_not_authorized", `{"purpose":"recommend","intent":{"kind":"fact","source_input_seq":1,"clauses":[]}}`, "condition_not_authorized"},
		{"entity_conflict", `{"purpose":"recommend","filter":{"restaurant_id":"r2"},"intent":{
			"kind":"recommend","source_input_seq":1,"clauses":[{"kind":"restaurant","value":"r1","strength":"hard","quote":"沙县小吃"}]}}`, "entity_conflict"},
		{"same_parameters_fresh_run", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := f.start(t, f.conversation(t), tc.name, input)
			run.rawCatalog = true
			if tc.firstArgs != "" {
				first := run.tool("search_dishes", tc.firstArgs)
				requireSlice3Receipt(t, "first tool rejection", first, "not_executed", tc.code)
				remediationRequireNoEvidence(t, run)
			}

			callID := run.send("search_dishes", args)
			run.next = nextCatalogRequest(t, f.provider)
			got := slice3Decode[slice3Receipt](t, []byte(slice3Encode(t, run.next.toolReceipt(t, callID))))
			requireSlice3Receipt(t, "corrected declaration in the same input", got, "ok", "")
			page := slice3Decode[preferenceSearchPage](t, got.Data)
			requirePreferenceBudget(t, page.Conditions, page.Items, 1500)
			if page.Conditions.RestaurantID != "r1" || len(page.Items) == 0 {
				t.Fatalf("corrected query lost the requested restaurant or candidates: %s", got.Data)
			}
			for _, candidate := range page.Items {
				if candidate.Ref.RestaurantID != "r1" {
					t.Fatalf("corrected query returned a candidate from another restaurant: %+v", candidate)
				}
			}
			state := requirePreferenceChanges(t, run, 1, "max_price_fen", "restaurant_id")
			if state.RestaurantID != "r1" || state.Budget == nil || *state.Budget != 1500 {
				t.Fatalf("corrected constraints were not persisted: %+v", state)
			}

			replaySlice3IntentObservation(t, run, callID, args, got)

			// A successfully observed declaration stays bound even when a later
			// proposal tries to replace it. Finalizing the original Observation
			// also checks its persisted Intent SHA and the single SDK invocation.
			conflict := run.tool("search_restaurants", `{"purpose":"discover","intent":{"kind":"fact","source_input_seq":1,"clauses":[]}}`)
			requireSlice3Receipt(t, "accepted Intent cannot be replaced", conflict, "not_executed", "intent_conflict")
			requirePreferenceChanges(t, run, 1, "max_price_fen", "restaurant_id")
			var observations int
			if err := f.service.runtimeDB.QueryRowContext(t.Context(),
				"SELECT count(*) FROM v2_catalog_observation WHERE run_id=?", run.id).Scan(&observations); err != nil || observations != 1 {
				t.Fatalf("rejected proposals must leave exactly one corrected Observation: count=%d err=%v", observations, err)
			}
			ref := slice3Dish("r1", "f2")
			requireSlice3DishResult(t, run.finish("recommend", "zh-CN", slice3Select(got, ref)), "recommend", ref, 1000)
		})
	}
}

func TestSlice3RemediationReviewReplacementAfterFailedFirstRun(t *testing.T) {
	dir := t.TempDir()
	f := openSlice3HistoryFixture(t, filepath.Join(dir, "runtime.sqlite"), filepath.Join(dir, "catalog.sqlite"), `
UPDATE food SET active=0 WHERE id NOT IN ('f2','f3','f7');
UPDATE food_variants SET price_fen=2000 WHERE id='f7:base';`)
	conversation := f.conversation(t)
	first := f.start(t, conversation, "initial", "请推荐沙县小吃15元以内的正餐。")
	first.rawCatalog = true
	intent := remediationIntent{
		Kind:    "recommend",
		Seq:     1,
		Clauses: []remediationClause{{"restaurant", "r1", "hard", "沙县小吃"}},
		Budget:  &remediationBudget{Op: "lte", Amount: remediationFen(1500), Quote: "15元以内"},
	}
	seen := first.tool("search_dishes", slice3Encode(t, remediationSearch(intent, nil)))
	requireSlice3Receipt(t, "the first Run executed the user's actual meal constraints", seen, "ok", "")
	initial := slice3Decode[preferenceSearchPage](t, seen.Data)
	requirePreferenceBudget(t, initial.Conditions, initial.Items, 1500)
	saved := requirePreferenceChanges(t, first, 1, "max_price_fen", "restaurant_id")
	if saved.RestaurantID != "r1" || initial.Total != 2 || !slices.EqualFunc(initial.Items,
		[]catalog.Reference{slice3Dish("r1", "f2"), slice3Dish("r1", "f3")},
		func(item preferenceCandidate, ref catalog.Reference) bool { return item.Ref == ref }) {
		t.Fatalf("initial scope was not saved or returned as expected: state=%+v data=%s", saved, seen.Data)
	}

	// Exhaust the same SDK Run with rejected finalizations. This leaves the
	// first Run's accepted constraints and observation in SQLite, without a result.
	foreign := slice3Dish("r2", "f7")
	rejected := slice3Encode(t, map[string]any{"kind": "recommend", "locale": "zh-CN",
		"refs": []slice3FinishRef{slice3Select(seen, foreign)}})
	for first.calls < 7 {
		bad := first.tool("finish", rejected)
		requireSlice3Receipt(t, "the first Run declines the foreign dish", bad, "not_executed", "invalid_observation")
	}
	first.send("finish", rejected)
	catalogIntegrationRequest(t, f.server, "GET", first.path()+"/events", "", 200)
	failed := catalogIntegrationJSON(t, f.server, "GET", first.path(), "", 200)
	if failed["status"] != "failed" || failed["error_code"] != "runner_failed" || failed["model_calls"] != float64(8) {
		t.Fatalf("initial Run did not settle in the intended failure: %v", failed)
	}
	first.assertNoPublication()

	next := f.start(t, conversation, "replacement", "原条件不变，换一批。")
	next.rawCatalog = true
	replace := remediationIntent{Kind: "recommend", Seq: 1, Clauses: []remediationClause{
		{"replace_batch", "previous_recommendations", "hard", "换一批"},
	}}
	got := next.tool("search_dishes", slice3Encode(t, remediationSearch(replace, nil,
		preferenceSet("excluded_food_ids", "previous_recommendations"))))
	requireSlice3Receipt(t, "replacement proceeds after the failed first Run", got, "ok", "")
	page := slice3Decode[preferenceSearchPage](t, got.Data)
	requirePreferenceBudget(t, page.Conditions, page.Items, 1500)
	saved = requirePreferenceChanges(t, next, 1, "excluded_food_ids")
	if page.Conditions.RestaurantID != "r1" || saved.RestaurantID != "r1" ||
		saved.Budget == nil || *saved.Budget != 1500 ||
		len(page.Conditions.ExcludedFoods) != 0 || len(page.Conditions.ExcludedRestaurants) != 0 ||
		page.Total != 2 || !slices.EqualFunc(page.Items,
		[]catalog.Reference{slice3Dish("r1", "f2"), slice3Dish("r1", "f3")},
		func(item preferenceCandidate, ref catalog.Reference) bool { return item.Ref == ref }) {
		t.Fatalf("replacement lost the authorized task scope or excluded an unpublished dish: state=%+v page=%s", saved, got.Data)
	}
	bad := next.tool("finish", slice3Encode(t, map[string]any{
		"kind": "recommend", "locale": "zh-CN", "refs": []slice3FinishRef{slice3Select(got, foreign)},
	}))
	requireSlice3Receipt(t, "replacement cannot publish a foreign and over-budget dish", bad, "not_executed", "invalid_observation")
	next.assertNoPublication()
	ref := slice3Dish("r1", "f2")
	requireSlice3DishResult(t, next.finish("recommend", "zh-CN", slice3Select(got, ref)), "recommend", ref, 1000)

	third := f.start(t, conversation, "published-replacement", "再换一批。")
	third.rawCatalog = true
	another := third.tool("search_dishes", slice3Encode(t, remediationSearch(replace, nil,
		preferenceSet("excluded_food_ids", "previous_recommendations"))))
	requireSlice3Receipt(t, "replacement excludes the successfully published dish", another, "ok", "")
	page = slice3Decode[preferenceSearchPage](t, another.Data)
	requirePreferenceBudget(t, page.Conditions, page.Items, 1500)
	ref = slice3Dish("r1", "f3")
	if page.Conditions.RestaurantID != "r1" || !slices.Equal(page.Conditions.ExcludedFoods, []string{"f2"}) ||
		page.Total != 1 || len(page.Items) != 1 || page.Items[0].Ref != ref {
		t.Fatalf("only the published replacement should be excluded: %s", another.Data)
	}
	requireSlice3DishResult(t, third.finish("recommend", "zh-CN", slice3Select(another, ref)), "recommend", ref, 1200)
}

func TestSlice3RemediationReviewRestaurantDiscoveryFinish(t *testing.T) {
	const question = "学校目前有什么餐厅？"

	t.Run("publish_first_fact_search", func(t *testing.T) {
		f := newSlice3Fixture(t)
		run := f.start(t, f.conversation(t), "restaurant-list", question)
		run.rawCatalog = true

		// The controlled provider follows the example from the actual SDK system
		// message. Hard-coding a fact call here would also pass on the old prompt.
		var args string
		for _, msg := range run.next.Request.Messages {
			if msg.Role != model.RoleSystem {
				continue
			}
			_, afterQuestion, found := strings.Cut(msg.Content, question)
			if !found {
				continue
			}
			for line := range strings.SplitSeq(afterQuestion, "\n") {
				call, ok := strings.CutPrefix(line, "search_restaurants(")
				if wire, complete := strings.CutSuffix(call, ")"); ok && complete {
					args = wire
					break
				}
			}
			if args != "" {
				break
			}
		}
		if args == "" {
			t.Fatal("the SDK instruction lacks a complete first-call example for an ordinary restaurant list")
		}
		search, available := run.next.Request.Tools["search_restaurants"]
		if !available {
			t.Fatal("the SDK request does not advertise search_restaurants")
		}
		decl := search.Declaration()
		intent := decl.InputSchema.Properties["intent"]
		if !strings.Contains(decl.Description, "finish search") ||
			!strings.Contains(decl.Description, "internal entity resolution") ||
			intent == nil || !strings.Contains(intent.Description, "kind=fact") ||
			slices.Contains(decl.InputSchema.Required, "intent") {
			t.Fatalf("the SDK tool does not distinguish public fact search from internal entity resolution: %+v", decl)
		}

		found := run.tool("search_restaurants", args)
		requireSlice3Receipt(t, "first user-facing restaurant discovery", found, "ok", "")
		refs := reviewRestaurantSearchRefs(t, found)
		requireReviewRestaurantResult(t, run.finish("search", "zh-CN", refs...), refs)

		var count, bound int
		err := f.service.runtimeDB.QueryRowContext(t.Context(), `
SELECT count(*), count(CASE WHEN length(json_extract(scope_json, '$.intent_sha256'))=64 THEN 1 END)
FROM v2_catalog_observation WHERE run_id=? AND tool='search_restaurants'`, run.id).Scan(&count, &bound)
		if err != nil || count != 1 || bound != 1 || run.calls != 2 {
			t.Fatalf("expected a single bound query and a finish: observations=%d bound=%d calls=%d err=%v",
				count, bound, run.calls, err)
		}
	})

	t.Run("internal_discovery_cannot_publish", func(t *testing.T) {
		f := newSlice3Fixture(t)
		run := f.start(t, f.conversation(t), "internal-discovery", question)
		run.rawCatalog = true
		unbound := run.tool("search_restaurants", `{"purpose":"discover","limit":5}`)
		requireSlice3Receipt(t, "internal restaurant resolution", unbound, "ok", "")
		refs := reviewRestaurantSearchRefs(t, unbound)
		proposal := slice3Encode(t, map[string]any{"kind": "search", "locale": "zh-CN", "refs": refs})
		bad := run.tool("finish", proposal)
		requireSlice3Receipt(t, "finish cannot publish internal discovery", bad, "not_executed", "input_assessment_required")
		run.assertNoPublication()

		bound := run.tool("search_restaurants", `{"purpose":"discover","limit":5,
			"intent":{"kind":"fact","source_input_seq":1,"clauses":[]}}`)
		requireSlice3Receipt(t, "query with a fact intent", bound, "ok", "")
		if unbound.ID == bound.ID || !reflect.DeepEqual(unbound.Data, bound.Data) {
			t.Fatalf("the repeated query should preserve facts in a separate Observation: before=%s after=%s", unbound.Data, bound.Data)
		}
		old := run.tool("finish", proposal)
		requireSlice3Receipt(t, "old evidence cannot be upgraded after a declaration", old, "not_executed", "invalid_observation")
		run.assertNoPublication()

		factRefs := reviewRestaurantSearchRefs(t, bound)
		requireReviewRestaurantResult(t, run.finish("search", "zh-CN", factRefs...), factRefs)
	})
}

func TestSlice3RemediationReviewInternalDiscoveryCannotPublishComparison(t *testing.T) {
	f := newSlice3Fixture(t)
	run := f.start(t, f.conversation(t), "internal-only", "比较这两家餐厅。")
	run.rawCatalog = true
	unbound := run.tool("search_restaurants", `{"purpose":"discover","limit":5}`)
	requireSlice3Receipt(t, "the internal resolver may look up restaurants", unbound, "ok", "")
	ref := reviewRestaurantSearchRefs(t, unbound)[:2]
	id := run.send("finish", slice3Encode(t, map[string]any{
		"kind": "compare", "locale": "zh-CN", "refs": ref,
		"comparison": map[string]any{"dimensions": []string{"hours"}},
	}))

	deadline := time.NewTimer(4 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case request := <-f.provider.requests:
			run.next = request
			wire := request.toolReceipt(t, id)
			got := slice3Decode[slice3Receipt](t, []byte(slice3Encode(t, wire)))
			requireSlice3Receipt(t, "unbound restaurant evidence cannot publish comparisons", got, "not_executed", "invalid_observation")
			run.assertNoPublication()
			return
		case <-tick.C:
			snapshot := catalogIntegrationJSON(t, f.server, "GET", run.path(), "", 200)
			if snapshot["status"] != "running" {
				t.Fatalf("unbound restaurant evidence unexpectedly settled the Run: %v", snapshot)
			}
		case <-deadline.C:
			t.Fatal("no rejection or publication from the comparison proposal")
		}
	}
}

func reviewRestaurantSearchRefs(t *testing.T, receipt slice3Receipt) []slice3FinishRef {
	t.Helper()
	list := slice3Decode[struct {
		Total int `json:"total"`
		Items []struct {
			RestaurantID string `json:"restaurant_id"`
		} `json:"items"`
	}](t, receipt.Data)
	if list.Total != 3 || len(list.Items) != 3 {
		t.Fatalf("expected all three visible restaurants: %s", receipt.Data)
	}
	refs := make([]slice3FinishRef, 0, len(list.Items))
	for _, item := range list.Items {
		refs = append(refs, slice3Select(receipt, catalog.Reference{RestaurantID: item.RestaurantID}))
	}
	return refs
}

func requireReviewRestaurantResult(t *testing.T, result slice3Published, refs []slice3FinishRef) {
	t.Helper()
	if result.Kind != "search" || !slices.EqualFunc(result.Items, refs,
		func(item slice3Item, ref slice3FinishRef) bool { return item.Reference == *ref.Entity }) {
		t.Fatalf("the final search did not publish all three observed restaurants: %+v", result)
	}
}
