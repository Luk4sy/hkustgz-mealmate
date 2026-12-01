package main

import (
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"trpc.group/trpc-go/trpc-agent-go/model"
)

func TestSlice3RemediationPendingConditionAfterRestart(t *testing.T) {
	dir := t.TempDir()
	runtimePath := filepath.Join(dir, "runtime.sqlite")
	firstCatalog := filepath.Join(dir, "catalog-before.sqlite")
	var conversation, sourceMessageID string
	originalDish := slice3Dish("r1", "f2")
	if !t.Run("commit_clarification", func(t *testing.T) {
		f := openSlice3HistoryFixture(t, runtimePath, firstCatalog, preferenceMenuSetup)
		conversation = f.conversation(t)
		_, shown := seedPreferenceLunch(t, f, conversation, "base", "沙县小吃午饭最多15元。",
			1500, "", "r1", originalDish, 1000)
		sourceMessageID = shown.MessageID

		run := f.start(t, conversation, "pork", "最好清淡一点，不要猪肉，这次上限5元。")
		intent := remediationIntent{
			Kind: "recommend", Seq: 1,
			Clauses: []remediationClause{
				{"prefer_taste", "清淡", "soft", "最好清淡一点"},
				{"exclude_ingredient", "猪肉", "hard", "不要猪肉"},
			},
			Budget: &remediationBudget{Op: "lte", Amount: remediationFen(500), Quote: "上限5元"},
		}
		blocked := run.tool("search_dishes", slice3Encode(t, remediationSearch(intent, nil)))
		requireSlice3Receipt(t, "hard exclusion takes precedence over a soft taste preference",
			blocked, "not_executed", "ingredients_unverified")
		wrongQuestion := run.tool("finish", slice3Encode(t, preferenceDialogue("budget_base_missing", "zh-CN", 1)))
		requireSlice3Receipt(t, "a pending ingredient exclusion needs the matching clarification",
			wrongQuestion, "not_executed", "ingredients_unverified")
		remediationRequireNoEvidence(t, run)
		publishPreferenceQuestion(t, run, "ingredients_unverified", "zh-CN", "食材")
	}) {
		return
	}

	secondCatalog := filepath.Join(dir, "catalog-after.sqlite")
	f := openSlice3HistoryFixture(t, runtimePath, secondCatalog, preferenceMenuSetup)
	if bootstrapSHA(t, firstCatalog) != bootstrapSHA(t, secondCatalog) {
		t.Fatal("restart fixture must keep the same Catalog digest")
	}
	chicken := slice3Dish("r1", "f4")
	chickenFilter := map[string]string{"q": "鸡肉盖饭"}

	continueMeal := f.start(t, conversation, "continue", "那继续找一份吧。")
	unmodified := remediationIntent{Kind: "recommend", Seq: 1}
	blocked := continueMeal.tool("search_dishes", slice3Encode(t, remediationSearch(unmodified, chickenFilter)))
	requireSlice3Receipt(t, "a committed clarification survives Runtime restart",
		blocked, "not_executed", "ingredients_unverified")
	remediationRequireNoEvidence(t, continueMeal)
	publishPreferenceQuestion(t, continueMeal, "ingredients_unverified", "zh-CN", "食材")

	price := f.start(t, conversation, "price", "之前那份沙县小吃的土豆盖饭现在多少钱？")
	otherRestaurant := slice3Dish("r2", "f7")
	wrong := price.tool("get_dish_details", slice3DetailArgs(t, otherRestaurant, sourceMessageID, "current"))
	requireSlice3Receipt(t, "the pending condition does not change historical source binding",
		wrong, "not_executed", "entity_conflict")
	remediationRequireNoEvidence(t, price)
	fact := price.tool("get_dish_details", slice3DetailArgs(t, originalDish, sourceMessageID, "current"))
	requireSlice3Detail(t, "an independent price lookup still reads the exact historical dish", fact, originalDish, 1000)
	requireSlice3DishResult(t, price.finish("detail", "zh-CN", slice3Select(fact, originalDish)), "detail", originalDish, 1000)
	requirePreferenceChanges(t, price, 0)

	afterFact := f.start(t, conversation, "after-fact", "再找一道吧。")
	blocked = afterFact.tool("search_dishes", slice3Encode(t, remediationSearch(unmodified, chickenFilter)))
	requireSlice3Receipt(t, "price lookup does not discharge the exclusion", blocked, "not_executed", "ingredients_unverified")
	remediationRequireNoEvidence(t, afterFact)
	publishPreferenceQuestion(t, afterFact, "ingredients_unverified", "zh-CN", "食材")

	reconfirm := f.start(t, conversation, "reconfirm", "我还是不要猪肉，继续推荐。")
	confirmed := remediationIntent{Kind: "recommend", Seq: 1, Clauses: []remediationClause{
		{"exclude_ingredient", "猪肉", "hard", "还是不要猪肉"},
	}}
	blocked = reconfirm.tool("search_dishes", slice3Encode(t, remediationSearch(confirmed, chickenFilter)))
	requireSlice3Receipt(t, "repeating the exclusion does not supply composition evidence",
		blocked, "not_executed", "ingredients_unverified")
	remediationRequireNoEvidence(t, reconfirm)
	publishPreferenceQuestion(t, reconfirm, "ingredients_unverified", "zh-CN", "食材")

	const releaseQuote = "取消不吃猪肉这个限制"
	release := f.start(t, conversation, "release", releaseQuote+"，还是想吃清淡一点的。查鸡肉盖饭。")
	released := remediationIntent{Kind: "recommend", Seq: 1, Clauses: []remediationClause{
		{"release", "exclude_ingredient:猪肉", "hard", "现在可以吃猪肉"},
		{"prefer_taste", "清淡", "soft", "想吃清淡一点的"},
		{"dish_keyword", "鸡肉盖饭", "hard", "鸡肉盖饭"},
	}}
	invalid := release.tool("search_dishes", slice3Encode(t, remediationSearch(released, chickenFilter)))
	requireSlice3Receipt(t, "a release requires an exact current input quote",
		invalid, "not_executed", "invalid_intent_source")
	remediationRequireNoEvidence(t, release)

	released.Clauses[0].Quote = releaseQuote
	allowed := release.tool("search_dishes", slice3Encode(t, remediationSearch(released, chickenFilter)))
	requireSlice3Receipt(t, "explicitly releasing the pending exclusion allows a recommendation", allowed, "ok", "")
	page := slice3Decode[preferenceSearchPage](t, allowed.Data)
	if page.Conditions.Budget == nil || *page.Conditions.Budget != 1500 ||
		page.Total != 1 || len(page.Items) != 1 || page.Items[0].Ref != chicken ||
		!slices.Contains(allowed.Warnings, "preference_evidence_unknown") {
		t.Fatalf("release changed the candidates or suppressed the soft evidence warning: %s %v", allowed.Data, allowed.Warnings)
	}
	requireSlice3DishResult(t, release.finish("recommend", "zh-CN", slice3Select(allowed, chicken)), "recommend", chicken, 1300)
	requirePendingMetadataOnly(t, release, false)

	next := f.start(t, conversation, "after-release", "按刚才的条件继续推荐。")
	got := next.tool("search_dishes", slice3Encode(t, remediationSearch(unmodified, chickenFilter)))
	requireSlice3Receipt(t, "the committed release persists into the next Run", got, "ok", "")
	requireSlice3DishResult(t, next.finish("recommend", "zh-CN", slice3Select(got, chicken)), "recommend", chicken, 1300)
}

func TestSlice3RemediationAppendRequiresCurrentIntent(t *testing.T) {
	f := newPreferenceFixture(t)
	conversation := f.conversation(t)
	seedPreferenceLunch(t, f, conversation, "base", "沙县小吃午饭最多15元，只找测试正餐。",
		1500, "测试正餐", "r1", slice3Dish("r1", "p1499"), 1499)

	run := f.start(t, conversation, "append-budget", preferenceRelativeBudget)
	run.rawCatalog = true
	oldIntent := remediationIntent{Kind: "recommend", Seq: 1, Budget: &remediationBudget{
		Op: "raise", Delta: remediationFen(200), Ceiling: remediationFen(1800), Quote: preferenceRelativeBudget,
	}}
	args := slice3Encode(t, remediationSearch(oldIntent, nil))
	callID := run.send("search_dishes", args)
	run.next = nextCatalogRequest(t, f.provider)
	firstWire := run.next.toolReceipt(t, callID)
	first := slice3Decode[slice3Receipt](t, []byte(slice3Encode(t, firstWire)))
	requireSlice3Receipt(t, "the first input computes a 1700-fen budget", first, "ok", "")
	page := slice3Decode[preferenceSearchPage](t, first.Data)
	requirePreferenceBudget(t, page.Conditions, page.Items, 1700)

	run.next.answer(t, callID, "search_dishes", args)
	run.calls++
	run.next = nextCatalogRequest(t, f.provider)
	var replay map[string]any
	for _, message := range run.next.Request.Messages {
		if message.Role == model.RoleTool && message.ToolID == callID {
			replay = slice3Decode[map[string]any](t, []byte(message.Content))
		}
	}
	if !reflect.DeepEqual(firstWire, replay) {
		t.Fatalf("same SDK Call ID returned a different receipt: %v -> %v", firstWire, replay)
	}
	var observations int
	if err := f.service.runtimeDB.QueryRowContext(t.Context(),
		"SELECT count(*) FROM v2_catalog_observation WHERE run_id=?", run.id).Scan(&observations); err != nil || observations != 1 {
		t.Fatalf("same SDK Call ID created another Observation: count=%d err=%v", observations, err)
	}
	requirePreferenceChanges(t, run, 1, "max_price_fen")

	const amendment = "预算改成不到15元。"
	queued := catalogIntegrationJSON(t, f.server, "POST", run.path()+"/inputs",
		slice3Encode(t, map[string]string{"client_input_id": "append-2", "text": amendment}), 202)
	if queued["seq"] != float64(2) {
		t.Fatalf("the amendment did not become input 2: %v", queued)
	}
	again := catalogIntegrationJSON(t, f.server, "POST", run.path()+"/inputs",
		slice3Encode(t, map[string]string{"client_input_id": "append-2", "text": amendment}), 202)
	if again["seq"] != queued["seq"] {
		t.Fatalf("the duplicate client input advanced the revision: %+v", again)
	}
	const latest = "还是选不到15元的正餐。"
	third := catalogIntegrationJSON(t, f.server, "POST", run.path()+"/inputs",
		slice3Encode(t, map[string]string{"client_input_id": "append-3", "text": latest}), 202)
	if third["seq"] != float64(3) {
		t.Fatalf("successive append did not advance to revision 3: %+v", third)
	}

	oldFinish := run.tool("finish", slice3Encode(t, map[string]any{
		"kind": "recommend", "locale": "zh-CN",
		"refs": []slice3FinishRef{slice3Select(first, slice3Dish("r1", "p1700"))},
	}))
	requireSlice3Receipt(t, "the older input cannot publish after an append", oldFinish, "not_executed", "input_changed")
	run.assertNoPublication()

	stale := run.tool("search_dishes", args)
	requireSlice3Receipt(t, "a declaration cannot reuse the prior input sequence", stale, "not_executed", "invalid_intent_source")
	unassessed := run.tool("search_dishes", `{"purpose":"recommend","filter":{"q":"预算边界餐1499"}}`)
	requireSlice3Receipt(t, "a new input requires its own declaration", unassessed, "not_executed", "input_assessment_required")
	requirePreferenceChanges(t, run, 1, "max_price_fen")

	current := remediationIntent{Kind: "recommend", Seq: 3, Budget: &remediationBudget{
		Op: "lt", Amount: remediationFen(1500), Quote: "不到15元",
	}}
	got := run.tool("search_dishes", slice3Encode(t, remediationSearch(current, nil)))
	if got.Status != "ok" || got.Code != "" || got.InputRev != 3 || got.ID == "" {
		t.Fatalf("new declaration did not produce evidence bound to input 3: %+v", got)
	}
	page = slice3Decode[preferenceSearchPage](t, got.Data)
	requirePreferenceBudget(t, page.Conditions, page.Items, 1499)
	result := run.finish("recommend", "zh-CN", slice3Select(got, slice3Dish("r1", "p1499")))
	requireSlice3DishResult(t, result, "recommend", slice3Dish("r1", "p1499"), 1499)
	saved := requirePreferenceChanges(t, run, 2, "max_price_fen", "max_price_fen")
	if saved.Budget == nil || *saved.Budget != 1499 {
		t.Fatalf("the amended budget was not saved: %+v", saved)
	}
}

func TestSlice3RemediationNoMealToFactPivot(t *testing.T) {
	f := newPreferenceFixture(t)
	run := f.start(t, f.conversation(t), "meal", "给我推荐沙县小吃15元以内的正餐。")
	intent := remediationIntent{Kind: "recommend", Seq: 1,
		Clauses: []remediationClause{{"restaurant", "r1", "hard", "沙县小吃"}},
		Budget:  &remediationBudget{Op: "lte", Amount: remediationFen(1500), Quote: "15元以内"}}
	good := run.tool("search_dishes", slice3Encode(t, remediationSearch(intent, nil)))
	requireSlice3Receipt(t, "assessed recommendation", good, "ok", "")
	wrong := run.tool("get_restaurant_menu", `{"restaurant_id":"r2"}`)
	requireSlice3Receipt(t, "another restaurant cannot replace the bound restaurant", wrong, "not_executed", "entity_conflict")
	ref := slice3Dish("r1", "f2")
	menu := run.tool("get_restaurant_menu", `{"restaurant_id":"r1"}`)
	requireSlice3Receipt(t, "read supporting menu facts", menu, "ok", "")
	pivot := run.tool("finish", slice3Encode(t, map[string]any{
		"kind": "detail", "locale": "zh-CN", "refs": []slice3FinishRef{slice3Select(menu, ref)},
	}))
	requireSlice3Receipt(t, "a fact result cannot replace the active meal intent", pivot, "not_executed", "condition_not_authorized")
	run.assertNoPublication()
	requireSlice3DishResult(t, run.finish("recommend", "zh-CN", slice3Select(good, ref)), "recommend", ref, 1000)
}

func TestSlice3RemediationSoftPreferenceCannotNarrowRestaurantSearch(t *testing.T) {
	f := newPreferenceFixture(t)
	conversation := f.conversation(t)
	ref := slice3Dish("r1", "f2")
	seedPreferenceLunch(t, f, conversation, "base", "沙县小吃，15元以内。", 1500, "", "r1", ref, 1000)
	run := f.start(t, conversation, "soft", "条件不变，最好清淡点。")
	intent := remediationIntent{Kind: "recommend", Seq: 1, Clauses: []remediationClause{{"prefer_taste", "清淡", "soft", "最好清淡点"}}}
	args := remediationSearch(intent, nil)
	args["restaurant_ids"] = []string{"r2"}
	bad := run.tool("search_restaurants", slice3Encode(t, args))
	requireSlice3Receipt(t, "soft intent cannot silently replace a restaurant by ID", bad, "not_executed", "condition_not_authorized")
	delete(args, "restaurant_ids")
	args["filter"] = map[string]string{"q": "兰州拉面"}
	bad = run.tool("search_restaurants", slice3Encode(t, args))
	requireSlice3Receipt(t, "contradictory restaurant name cannot yield a true empty query", bad, "not_executed", "entity_conflict")
	remediationRequireNoEvidence(t, run)

	delete(args, "filter")
	got := run.tool("search_dishes", slice3Encode(t, args))
	requireSlice3Receipt(t, "keep original scope", got, "ok", "")
	requireSlice3DishResult(t, run.finish("recommend", "zh-CN", slice3Select(got, ref)), "recommend", ref, 1000)
}

func TestSlice3RemediationDeclaredReplacementCannotBeOmitted(t *testing.T) {
	f := newPreferenceFixture(t)
	conversation := f.conversation(t)
	old := slice3Dish("r1", "f2")
	seedPreferenceLunch(t, f, conversation, "old", "找一份15元以内的午饭。", 1500, "", "", old, 1000)
	run := f.start(t, conversation, "new", "预算不变，换一批。")
	intent := remediationIntent{Kind: "recommend", Seq: 1, Clauses: []remediationClause{
		{"replace_batch", "previous_recommendations", "hard", "换一批"},
	}}
	bad := run.tool("search_dishes", slice3Encode(t, remediationSearch(intent, nil)))
	requireSlice3Receipt(t, "missing execution of declared replacement", bad, "not_executed", "condition_not_authorized")
	remediationRequireNoEvidence(t, run)
	allowed := run.tool("search_dishes", slice3Encode(t, remediationSearch(intent, nil,
		preferenceSet("excluded_food_ids", "previous_recommendations"))))
	requireSlice3Receipt(t, "corrected replacement", allowed, "ok", "")
	page := slice3Decode[preferenceSearchPage](t, allowed.Data)
	if len(page.Items) == 0 || slices.ContainsFunc(page.Items, func(c preferenceCandidate) bool { return c.Ref.FoodID == old.FoodID }) {
		t.Fatalf("the replacement did not preserve the historical exclusion: %s", allowed.Data)
	}
	choice := page.Items[0]
	requireSlice3DishResult(t, run.finish("recommend", "zh-CN", slice3Select(allowed, choice.Ref)), "recommend", choice.Ref, *choice.Price)
}

func TestSlice3RemediationFactIntentRejectsEarlierUnboundScope(t *testing.T) {
	f := newPreferenceFixture(t)
	run := f.start(t, f.conversation(t), "fact", "查沙县小吃的菜单资料。")
	old := run.tool("get_restaurant_menu", `{"restaurant_id":"r2"}`)
	requireSlice3Receipt(t, "independent unbound evidence", old, "ok", "")
	intent := remediationIntent{Kind: "fact", Seq: 1, Clauses: []remediationClause{{"restaurant", "r1", "hard", "沙县小吃"}}}
	args := remediationSearch(intent, nil)
	args["purpose"] = "discover"
	found := run.tool("search_restaurants", slice3Encode(t, args))
	requireSlice3Receipt(t, "bound factual scope", found, "ok", "")
	bad := run.tool("finish", slice3Encode(t, map[string]any{
		"kind": "detail", "locale": "zh-CN", "refs": []slice3FinishRef{slice3Select(old, slice3Dish("r2", "f7"))},
	}))
	requireSlice3Receipt(t, "unbound evidence cannot bypass current fact scope", bad, "not_executed", "invalid_observation")
	run.assertNoPublication()
	good := run.tool("get_restaurant_menu", `{"restaurant_id":"r1"}`)
	requireSlice3Receipt(t, "read the declared restaurant", good, "ok", "")
	ref := slice3Dish("r1", "f2")
	requireSlice3DishResult(t, run.finish("detail", "zh-CN", slice3Select(good, ref)), "detail", ref, 1000)
}

func TestSlice3RemediationFactDetailsCannotDiscardDeclaredCategory(t *testing.T) {
	f := newPreferenceFixture(t)
	run := f.start(t, f.conversation(t), "category-fact", "沙县小吃有哪些盖饭？")
	intent := remediationIntent{Kind: "fact", Seq: 1, Clauses: []remediationClause{
		{"restaurant", "r1", "hard", "沙县小吃"},
		{"category", "盖饭", "hard", "盖饭"},
	}}
	args := remediationSearch(intent, map[string]string{"category": "盖饭"})
	args["purpose"] = "discover"
	found := run.tool("search_dishes", slice3Encode(t, args))
	requireSlice3Receipt(t, "scoped category lookup", found, "ok", "")
	ref := slice3Dish("r1", "f2")
	outside := run.tool("get_dish_details", slice3DetailArgs(t, slice3Dish("r1", "f1"), "", "current"))
	requireSlice3Receipt(t, "exact detail lacks category verification", outside, "not_executed", "condition_not_authorized")
	run.assertNoPublication()
	requireSlice3DishResult(t, run.finish("search", "zh-CN", slice3Select(found, ref)), "search", ref, 1000)
}

func TestSlice3RemediationExplicitHardConditionSurvivesRejectedScope(t *testing.T) {
	for _, tc := range []struct {
		name, tool, code string
		scope            map[string]any
	}{
		{"id", "search_dishes", "invalid_restaurant_id", map[string]any{"filter": map[string]string{"restaurant_id": "unknown-restaurant"}}},
		{"cursor", "search_dishes", "invalid_cursor", map[string]any{"cursor": "unknown-cursor"}},
		{"id_list", "search_restaurants", "invalid_arguments", map[string]any{"restaurant_ids": []string{""}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPreferenceFixture(t)
			run := f.start(t, f.conversation(t), "invalid-scope", "不用猪肉的正餐。")
			run.rawCatalog = true
			intent := remediationIntent{Kind: "recommend", Seq: 1, Clauses: []remediationClause{
				{"exclude_ingredient", "猪肉", "hard", "不用猪肉"},
			}}
			args := remediationSearch(intent, nil)
			for key, value := range tc.scope {
				args[key] = value
			}
			bad := run.tool(tc.tool, slice3Encode(t, args))
			requireSlice3Receipt(t, "invalid explicit scope", bad, "not_executed", tc.code)
			rewrite := run.tool("search_dishes", `{"purpose":"recommend","filter":{"q":"鸡肉"}}`)
			requireSlice3Receipt(t, "the accepted hard declaration survives a rejected query", rewrite, "not_executed", "ingredients_unverified")
			remediationRequireNoEvidence(t, run)
			publishPreferenceQuestion(t, run, "ingredients_unverified", "zh-CN", "食材")
		})
	}
}

func TestSlice3RemediationAppendDoesNotCommitEarlierRelease(t *testing.T) {
	f := newPreferenceFixture(t)
	conversation := f.conversation(t)
	pending := f.start(t, conversation, "hard", "不要猪肉。")
	statement := remediationIntent{Kind: "recommend", Seq: 1, Clauses: []remediationClause{
		{"exclude_ingredient", "猪肉", "hard", "不要猪肉"},
	}}
	blocked := pending.tool("search_dishes", slice3Encode(t, remediationSearch(statement, nil)))
	requireSlice3Receipt(t, "originate the unresolved exclusion", blocked, "not_executed", "ingredients_unverified")
	publishPreferenceQuestion(t, pending, "ingredients_unverified", "zh-CN", "食材")

	const quote = "取消不吃猪肉这个限制"
	run := f.start(t, conversation, "release", quote+"，给我推荐一份。")
	run.rawCatalog = true
	release := remediationIntent{Kind: "recommend", Seq: 1, Clauses: []remediationClause{
		{"release", "exclude_ingredient:猪肉", "hard", quote},
	}}
	found := run.tool("search_dishes", slice3Encode(t, remediationSearch(release, nil)))
	requireSlice3Receipt(t, "release can be staged against input 1", found, "ok", "")
	catalogIntegrationJSON(t, f.server, "POST", run.path()+"/inputs",
		`{"client_input_id":"reconsider","text":"等一下，还是不吃猪肉。"}`, 202)

	stale := run.tool("finish", `{"kind":"chat","locale":"zh-CN"}`)
	requireSlice3Receipt(t, "input 1 cannot publish after an append", stale, "not_executed", "input_changed")
	unassessed := run.tool("finish", `{"kind":"chat","locale":"zh-CN"}`)
	requireSlice3Receipt(t, "input 2 did not authorize the earlier uncommitted release",
		unassessed, "not_executed", "ingredients_unverified")
	run.assertNoPublication()

	confirmed := remediationIntent{Kind: "recommend", Seq: 2, Clauses: []remediationClause{
		{"exclude_ingredient", "猪肉", "hard", "还是不吃猪肉"},
	}}
	stillBlocked := run.tool("search_dishes", slice3Encode(t, remediationSearch(confirmed, nil)))
	if stillBlocked.Status != "not_executed" || stillBlocked.Code != "ingredients_unverified" || stillBlocked.InputRev != 2 || stillBlocked.ID != "" {
		t.Fatalf("the exclusion was lost after rebinding: %+v", stillBlocked)
	}
	reply := run.publish(slice3Encode(t, preferenceDialogue("ingredients_unverified", "zh-CN", 2)))
	if reply.Kind != "clarify" || len(reply.Items)+len(reply.Alternatives) != 0 {
		t.Fatalf("unexpected publication after a reconfirmed exclusion: %+v", reply)
	}
}

func TestSlice3RemediationReleaseDoesNotDefineHealthPreference(t *testing.T) {
	f := newPreferenceFixture(t)
	conversation := f.conversation(t)
	first := f.start(t, conversation, "pending", "不要猪肉。")
	pending := remediationIntent{Kind: "recommend", Seq: 1, Clauses: []remediationClause{
		{"exclude_ingredient", "猪肉", "hard", "不要猪肉"},
	}}
	got := first.tool("search_dishes", slice3Encode(t, remediationSearch(pending, nil)))
	requireSlice3Receipt(t, "blocked hard extraction", got, "not_executed", "ingredients_unverified")
	publishPreferenceQuestion(t, first, "ingredients_unverified", "zh-CN", "食材")

	const release = "取消不吃猪肉这个限制"
	run := f.start(t, conversation, "release-for-health", release+"。想吃健康一点的。")
	intent := remediationIntent{Kind: "recommend", Seq: 1, Clauses: []remediationClause{
		{"release", "exclude_ingredient:猪肉", "hard", release},
		{"prefer_health", "健康", "soft", "想吃健康一点的"},
	}}
	got = run.tool("search_dishes", slice3Encode(t, remediationSearch(intent, nil)))
	requireSlice3Receipt(t, "a released exclusion supplies no searchable preference", got, "not_executed", "preference_needs_detail")
	remediationRequireNoEvidence(t, run)
	reply := run.publish(slice3Encode(t, preferenceDialogue("preference_needs_detail", "zh-CN", 1)))
	if reply.Kind != "clarify" || len(reply.Items)+len(reply.Alternatives) != 0 {
		t.Fatalf("undefined health preference published a result: %+v", reply)
	}
	requirePendingMetadataOnly(t, run, false)
}

func TestSlice3RemediationFactCannotUseSoftPreferenceAsKeyword(t *testing.T) {
	f := newPreferenceFixture(t)
	run := f.start(t, f.conversation(t), "fact-soft", "看一下菜单，最好清淡一些。")
	intent := remediationIntent{Kind: "fact", Seq: 1, Clauses: []remediationClause{
		{"prefer_taste", "清淡", "soft", "最好清淡一些"},
	}}
	args := remediationSearch(intent, map[string]string{"q": "清淡"})
	args["purpose"] = "discover"
	bad := run.tool("search_dishes", slice3Encode(t, args))
	requireSlice3Receipt(t, "a soft preference cannot make a factual search falsely empty", bad, "not_executed", "condition_not_authorized")
	remediationRequireNoEvidence(t, run)
	delete(args, "filter")
	got := run.tool("search_dishes", slice3Encode(t, args))
	requireSlice3Receipt(t, "the unfiltered catalog is still available", got, "ok", "")
	page := slice3Decode[preferenceSearchPage](t, got.Data)
	gotItem := page.Items[0]
	if gotItem.Price == nil || !slices.Contains(got.Warnings, "preference_evidence_unknown") {
		t.Fatalf("expected listed data and the additive preference evidence warning: %s %+v", got.Data, got.Warnings)
	}
	requireSlice3DishResult(t, run.finish("search", "zh-CN", slice3Select(got, gotItem.Ref)), "search", gotItem.Ref, *gotItem.Price)
}

func TestSlice3RemediationUncommittedHardClauseSurvivesMultipleAppends(t *testing.T) {
	f := newPreferenceFixture(t)
	run := f.start(t, f.conversation(t), "three-revisions", "不要猪肉。")
	run.rawCatalog = true
	first := remediationIntent{Kind: "recommend", Seq: 1, Clauses: []remediationClause{
		{"exclude_ingredient", "猪肉", "hard", "不要猪肉"},
	}}
	blocked := run.tool("search_dishes", slice3Encode(t, remediationSearch(first, nil)))
	requireSlice3Receipt(t, "a live food exclusion needs evidence", blocked, "not_executed", "ingredients_unverified")

	const quote = "取消不吃猪肉这个限制"
	catalogIntegrationJSON(t, f.server, "POST", run.path()+"/inputs",
		slice3Encode(t, map[string]string{"client_input_id": "release", "text": quote}), 202)
	stale := run.tool("finish", `{"kind":"chat","locale":"zh-CN"}`)
	requireSlice3Receipt(t, "input 1 is no longer current", stale, "not_executed", "input_changed")

	second := remediationIntent{Kind: "recommend", Seq: 2, Clauses: []remediationClause{
		{"release", "exclude_ingredient:猪肉", "hard", quote},
	}}
	candidate := run.tool("search_dishes", slice3Encode(t, remediationSearch(second, nil)))
	if candidate.Status != "ok" || candidate.InputRev != 2 {
		t.Fatalf("expected a typed release scoped to input 2: %+v", candidate)
	}
	catalogIntegrationJSON(t, f.server, "POST", run.path()+"/inputs",
		`{"client_input_id":"continue","text":"继续找一份。"}`, 202)
	stale = run.tool("finish", `{"kind":"chat","locale":"zh-CN"}`)
	if stale.Status != "not_executed" || stale.Code != "input_changed" || stale.InputRev != 2 {
		t.Fatalf("input 2 still had publication authority: %+v", stale)
	}

	fact := run.tool("get_restaurant_menu", `{"restaurant_id":"r1"}`)
	if fact.Status != "not_executed" || fact.Code != "ingredients_unverified" || fact.InputRev != 3 || fact.ID != "" {
		t.Fatalf("uncommitted release enabled an unbound fact read after append: %+v", fact)
	}

	third := remediationIntent{Kind: "recommend", Seq: 3}
	blocked = run.tool("search_dishes", slice3Encode(t, remediationSearch(third, nil)))
	if blocked.Status != "not_executed" || blocked.Code != "ingredients_unverified" || blocked.InputRev != 3 || blocked.ID != "" {
		t.Fatalf("uncommitted release erased a live exclusion: %+v", blocked)
	}
	run.assertNoPublication()
	result := run.publish(slice3Encode(t, preferenceDialogue("ingredients_unverified", "zh-CN", 3)))
	if result.Kind != "clarify" || len(result.Items)+len(result.Alternatives) != 0 {
		t.Fatalf("expected a committed clarification after append: %+v", result)
	}
	requirePendingMetadataOnly(t, run, true)
}
