package main

import (
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/catalog"
	"trpc.group/trpc-go/trpc-agent-go/model"
)

func openSlice3HistoryFixture(t *testing.T, runtime, menu, setup string) *slice3Fixture {
	t.Helper()
	t.Setenv("MEALMATE_DEV_TOKEN", bootstrapToken)
	createBootstrapCatalog(t, menu, slice3Menu+setup)
	args := appendCatalogArgs([]string{"-catalog-agent", "-db", runtime,
		"-listen", "127.0.0.1:0", "-provider", "http://127.0.0.1:1/v1"}, menu, bootstrapSHA(t, menu))
	provider := &catalogTestModel{requests: make(chan catalogModelRequest, 8)}
	service, err := openDevelopmentService(t.Context(), args, func(string, string) model.Model { return provider })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := service.close(); err != nil {
			t.Error(err)
		}
	})
	server := httptest.NewServer(service.server.Handler)
	server.Client().Timeout = 5 * time.Second
	t.Cleanup(server.Close)
	return &slice3Fixture{service: service, server: server, provider: provider}
}

func TestSlice3HistoricalSourceBoundaries(t *testing.T) {
	dir := t.TempDir()
	f := openSlice3HistoryFixture(t, filepath.Join(dir, "runtime.sqlite"), filepath.Join(dir, "menu.sqlite"), `
INSERT INTO food_variants(id,food_id,name,position,price_fen,price_basis)
VALUES ('f2:large','f2','大份',1,1600,'listed');
UPDATE seed_manifest SET target_counts_json='{"restaurants":3,"foods":8,"variants":9,"review_hold":0}' WHERE id=1;`)
	conversation := f.conversation(t)
	otherConversation := f.conversation(t)
	want := slice3Dish("r1", "f2")
	notInSource := slice3Dish("r1", "f3")
	first := f.start(t, conversation, "first", "推荐一道沙县盖饭。")
	observed := first.tool("search_dishes", `{"purpose":"recommend","limit":5,"filter":{"restaurant_id":"r1","category":"盖饭"}}`)
	shown := first.finish("recommend", "zh-CN", slice3Select(observed, want))

	// f3 is in the newer result; valid references must resolve the exact source.
	later := f.start(t, conversation, "later", "再推荐一道沙县盖饭。")
	observed = later.tool("search_dishes", `{"purpose":"recommend","limit":5,"filter":{"restaurant_id":"r1","category":"盖饭"}}`)
	later.finish("recommend", "zh-CN", slice3Select(observed, notInSource))
	wrongVariant := want
	wrongVariant.VariantID = "f2:large"
	for _, tc := range []struct {
		name, conversation, source, asOf, code string
		ref                                    catalog.Reference
	}{
		{"cross_conversation", otherConversation, shown.MessageID, "current", "source_not_available", want},
		{"same_name_other_restaurant", conversation, shown.MessageID, "current", "entity_conflict", slice3Dish("r2", "f7")},
		{"wrong_restaurant_for_food", conversation, shown.MessageID, "shown", "entity_conflict", slice3Dish("r2", "f2")},
		{"valid_variant_not_shown", conversation, shown.MessageID, "current", "entity_conflict", wrongVariant},
		{"missing_source_message", conversation, "unknown-assistant-message", "current", "source_not_available", want},
		{"user_message_is_not_a_source", conversation, first.id + "-1", "current", "source_not_available", want},
		{"source_omitted_for_shown", conversation, "", "shown", "source_not_available", want},
		{"product_only_in_newer_result", conversation, shown.MessageID, "current", "entity_conflict", notInSource},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := f.start(t, tc.conversation, tc.name, "这份土豆盖饭多少钱？")
			args := slice3DetailArgs(t, tc.ref, tc.source, tc.asOf)
			bad := run.tool("get_dish_details", args)
			requireSlice3Receipt(t, tc.name, bad, "not_executed", tc.code)
			var persisted int
			err := f.service.runtimeDB.QueryRowContext(t.Context(),
				"SELECT count(*) FROM v2_catalog_observation WHERE run_id=?", run.id).Scan(&persisted)
			if err != nil || persisted != 0 {
				t.Fatalf("rejection stored evidence: count=%d err=%v", persisted, err)
			}
			run.assertNoPublication()
			// Correct the reference within the same SDK invocation. The other
			// conversation can still use the ordinary exact Catalog lookup.
			correctedSource := shown.MessageID
			if tc.conversation != conversation {
				correctedSource = ""
			}
			valid := run.tool("get_dish_details", slice3DetailArgs(t, want, correctedSource, "current"))
			requireSlice3Detail(t, "corrected card", valid, want, 1000)
			requireSlice3DishResult(t, run.finish("detail", "zh-CN", slice3Select(valid, want)), "detail", want, 1000)
		})
	}
}

func newSlice3HistoryAfterCatalogChange(t *testing.T) (*slice3Fixture, string, string) {
	t.Helper()
	dir := t.TempDir()
	runtime := filepath.Join(dir, "runtime.sqlite")
	known, unknown := slice3Dish("r1", "f2"), slice3Dish("r1", "f3")
	var conversation, source string
	if !t.Run("publish_original_cards", func(t *testing.T) {
		f := openSlice3HistoryFixture(t, runtime, filepath.Join(dir, "original.sqlite"), `
UPDATE food_variants SET name=NULL,price_fen=NULL,price_basis=NULL WHERE id='f3:base';`)
		conversation = f.conversation(t)
		run := f.start(t, conversation, "original", "推荐两道沙县盖饭。")
		observed := run.tool("search_dishes", `{"purpose":"recommend","limit":5,"filter":{"restaurant_id":"r1","category":"盖饭"}}`)
		result := run.finish("recommend", "zh-CN", slice3Select(observed, known), slice3Select(observed, unknown))
		if len(result.Items) != 2 || result.Items[1].Reference != unknown || result.Items[1].PriceFen != nil {
			t.Fatalf("fixture did not publish the original unknown price: %+v", result)
		}
		requireSlice3Item(t, result.Items[0], known, 1000)
		source = result.MessageID
	}) {
		t.FailNow()
	}
	f := openSlice3HistoryFixture(t, runtime, filepath.Join(dir, "replacement.sqlite"), `
UPDATE restaurant SET name='沙县新店名' WHERE id='r1';
UPDATE food SET name='土豆饭新版' WHERE id='f2';
UPDATE food_variants SET name='新规格',price_fen=1850,position=1 WHERE id='f2:base';
INSERT INTO food_variants(id,food_id,name,position,price_fen,price_basis)
VALUES ('f2:new','f2','新的默认规格',0,800,'listed');
DELETE FROM food_variants WHERE id='f3:base';
INSERT INTO food_variants(id,food_id,name,position,price_fen,price_basis)
VALUES ('f3:new','f3','仅在新目录',0,1200,'listed');
UPDATE seed_manifest SET target_counts_json='{"restaurants":3,"foods":8,"variants":9,"review_hold":0}' WHERE id=1;`)
	return f, conversation, source
}

func TestSlice3HistoricalSnapshotSurvivesCatalogChange(t *testing.T) {
	known, unknown := slice3Dish("r1", "f2"), slice3Dish("r1", "f3")
	t.Run("shown_facts_and_order", func(t *testing.T) {
		f, conversation, source := newSlice3HistoryAfterCatalogChange(t)
		run := f.start(t, conversation, "compare-shown", "比较上次显示的第一道和第二道的规格、餐厅和价格。")
		var bound bool
		for _, message := range run.next.Request.Messages {
			var prior struct {
				Source string       `json:"source_message_id"`
				Items  []slice3Item `json:"items"`
			}
			if message.Role == model.RoleAssistant && json.Unmarshal([]byte(message.Content), &prior) == nil &&
				prior.Source == source && len(prior.Items) == 2 &&
				prior.Items[0].Reference == known && prior.Items[1].Reference == unknown {
				bound = true
			}
		}
		if !bound {
			t.Error("model context lost the exact source message and card order across restart")
		}
		asShown := run.tool("get_dish_details", slice3DetailArgs(t, known, source, "shown"))
		requireSlice3Detail(t, "shown price must survive Catalog replacement", asShown, known, 1000)
		facts := slice3Decode[map[string]any](t, asShown.Data)
		if facts["name"] != "土豆盖饭" || facts["restaurant_name"] != "沙县小吃" ||
			facts["variants"].([]any)[0].(map[string]any)["label"] != "标准份" {
			t.Fatalf("shown replaced original facts: %s", asShown.Data)
		}
		asUnknown := run.tool("get_dish_details", slice3DetailArgs(t, unknown, source, "shown"))
		requireSlice3Receipt(t, "shown missing values", asUnknown, "ok", "")
		missing := slice3Decode[struct {
			Variants []struct {
				Label *string `json:"label"`
				Price *int64  `json:"price_fen"`
			} `json:"variants"`
		}](t, asUnknown.Data)
		if len(missing.Variants) != 1 || missing.Variants[0].Label != nil || missing.Variants[0].Price != nil {
			t.Fatalf("shown filled historically missing facts: %s", asUnknown.Data)
		}
		withoutVariant := known
		withoutVariant.VariantID = ""
		current := run.tool("get_dish_details", slice3DetailArgs(t, withoutVariant, source, "current"))
		requireSlice3Detail(t, "current price for the historical variant comes from the newly opened Catalog", current, known, 1850)
		result := run.publish(slice3Encode(t, map[string]any{"kind": "compare", "locale": "zh-CN",
			"refs":       []slice3FinishRef{slice3Select(asUnknown, unknown), slice3Select(asShown, known)},
			"comparison": map[string]any{"dimensions": []string{"restaurant", "price", "variant"}}}))
		if result.Kind != "compare" || len(result.Items) != 2 ||
			result.Items[1].Reference != unknown || result.Items[1].PriceFen != nil {
			t.Fatalf("compare did not preserve source order and unknown price: %+v", result)
		}
		requireSlice3Item(t, result.Items[0], known, 1000)
		for _, fact := range []string{"沙县小吃", "标准份", "10 元", "未知"} {
			if !strings.Contains(result.Text, fact) {
				t.Errorf("comparison omitted verified fact or unknown marker %q: %q", fact, result.Text)
			}
		}
		for _, changed := range []string{"沙县新店名", "新规格", "18.50", "12 元"} {
			if strings.Contains(result.Text, changed) {
				t.Errorf("comparison substituted a current Catalog fact %q: %q", changed, result.Text)
			}
		}

	})
	t.Run("all_current_after_original_variant_removal", func(t *testing.T) {
		f, conversation, source := newSlice3HistoryAfterCatalogChange(t)
		run := f.start(t, conversation, "removed-variant", "上次那道番茄盖饭现在有哪些规格？")
		asCurrent := run.tool("get_dish_details", slice3AllVariantArgs(t, unknown, source, "current"))
		requireSlice3Receipt(t, "all current variants of the verified dish", asCurrent, "ok", "")
		data := slice3Decode[struct {
			Ref      catalog.Reference `json:"ref"`
			Variants []struct {
				ID    string `json:"variant_id"`
				Price *int64 `json:"price_fen"`
			} `json:"variants"`
		}](t, asCurrent.Data)
		if data.Ref.FoodID != unknown.FoodID || data.Ref.RestaurantID != unknown.RestaurantID ||
			len(data.Variants) != 1 || data.Variants[0].ID != "f3:new" ||
			data.Variants[0].Price == nil || *data.Variants[0].Price != 1200 {
			t.Fatalf("wrong current variants after original removal: %s", asCurrent.Data)
		}
		replacement := unknown
		replacement.VariantID = "f3:new"
		requireSlice3DishResult(t, run.finish("detail", "zh-CN", slice3Select(asCurrent, replacement)), "detail", replacement, 1200)
	})
	t.Run("all_shown_uses_the_explicit_cards_facts", func(t *testing.T) {
		f, conversation, source := newSlice3HistoryAfterCatalogChange(t)
		run := f.start(t, conversation, "compare-time", "对比原来的土豆盖饭和当前新的规格。")
		before := run.tool("get_dish_details", slice3DetailArgs(t, known, source, "shown"))
		requireSlice3Detail(t, "earlier variant", before, known, 1000)
		today := run.tool("get_dish_details", slice3AllVariantArgs(t, known, source, "current"))
		requireSlice3Receipt(t, "current variants", today, "ok", "")
		newVariant := known
		newVariant.VariantID = "f2:new"
		both := run.publish(slice3Encode(t, map[string]any{"kind": "compare", "locale": "zh-CN",
			"refs":       []slice3FinishRef{slice3Select(before, known), slice3Select(today, newVariant)},
			"comparison": map[string]any{"dimensions": []string{"price", "restaurant"}}}))
		if len(both.Items) != 2 {
			t.Fatalf("expected historical and current cards: %+v", both)
		}
		requireSlice3Item(t, both.Items[0], known, 1000)
		requireSlice3Item(t, both.Items[1], newVariant, 800)

		followup := f.start(t, conversation, "both-variants", "上次对比的新版土豆饭，显示的所有规格是什么？")
		shown := followup.tool("get_dish_details", slice3AllVariantArgs(t, newVariant, both.MessageID, "shown"))
		requireSlice3Receipt(t, "variants from the comparison", shown, "ok", "")
		data := slice3Decode[struct {
			Ref        catalog.Reference `json:"ref"`
			Name       string            `json:"name"`
			Restaurant string            `json:"restaurant_name"`
			Variants   []struct {
				ID string `json:"variant_id"`
			} `json:"variants"`
		}](t, shown.Data)
		if data.Ref != newVariant || data.Name != "土豆饭新版" || data.Restaurant != "沙县新店名" ||
			len(data.Variants) != 2 || data.Variants[0].ID != known.VariantID || data.Variants[1].ID != newVariant.VariantID {
			t.Fatalf("explicit card did not retain its own facts and original variant ordering: %s", shown.Data)
		}
		requireSlice3DishResult(t, followup.finish("detail", "zh-CN", slice3Select(shown, newVariant)), "detail", newVariant, 800)
	})

	t.Run("same_entity_with_conflicting_displayed_prices_is_ambiguous", func(t *testing.T) {
		f, conversation, source := newSlice3HistoryAfterCatalogChange(t)
		run := f.start(t, conversation, "duplicate", "对比原来的土豆盖饭和现在沙县的这道饭。")
		restaurant := run.tool("search_restaurants", `{"purpose":"discover","restaurant_ids":["r1"],
			"changes":[{"field":"food_id","op":"set","value":"f2","source_input_seq":1}]}`)
		requireSlice3Receipt(t, "current restaurant and variants", restaurant, "ok", "")
		historical := run.tool("get_dish_details", slice3DetailArgs(t, known, source, "shown"))
		requireSlice3Detail(t, "earlier variant", historical, known, 1000)
		displayed := run.publish(slice3Encode(t, map[string]any{"kind": "compare", "locale": "zh-CN",
			"refs": []slice3FinishRef{slice3Select(historical, known),
				slice3Select(restaurant, catalog.Reference{RestaurantID: "r1"})},
			"comparison": map[string]any{"dimensions": []string{"price", "restaurant"}}}))
		snapshot := catalogIntegrationJSON(t, f.server, "GET", run.path(), "", 200)
		items := snapshot["recommendation_result"].(map[string]any)["items"].([]any)
		current := items[1].(map[string]any)["representatives"].([]any)
		if !slices.ContainsFunc(current, func(raw any) bool {
			item := raw.(map[string]any)
			return item["variant_id"] == known.VariantID && item["price_fen"] == float64(1850)
		}) {
			t.Fatalf("fixture must contain the same variant with a new price: %+v", current)
		}
		followup := f.start(t, conversation, "disambiguate", "再说一下刚刚显示的规格价格。")
		bad := followup.tool("get_dish_details", slice3DetailArgs(t, known, displayed.MessageID, "shown"))
		requireSlice3Receipt(t, "the same entity has two different displayed prices", bad, "not_executed", "entity_conflict")
		followup.assertNoPublication()
		distinct := known
		distinct.VariantID = "f2:new"
		corrected := followup.tool("get_dish_details", slice3DetailArgs(t, distinct, displayed.MessageID, "shown"))
		requireSlice3Detail(t, "another displayed variant remains unambiguous", corrected, distinct, 800)
		requireSlice3DishResult(t, followup.finish("detail", "zh-CN", slice3Select(corrected, distinct)), "detail", distinct, 800)
	})
}

func slice3AllVariantArgs(t *testing.T, ref catalog.Reference, source, asOf string) string {
	t.Helper()
	args := slice3Decode[map[string]any](t, []byte(slice3DetailArgs(t, ref, source, asOf)))
	args["variants"] = "all"
	return slice3Encode(t, args)
}

func TestSlice3ShownObservationDoesNotAuthorizeNewRecommendation(t *testing.T) {
	dir := t.TempDir()
	f := openSlice3HistoryFixture(t, filepath.Join(dir, "runtime.sqlite"), filepath.Join(dir, "menu.sqlite"), `
INSERT INTO food_variants(id,food_id,name,position,price_fen,price_basis)
VALUES ('f2:large','f2','大份',1,1600,'listed');
UPDATE seed_manifest SET target_counts_json='{"restaurants":3,"foods":8,"variants":9,"review_hold":0}' WHERE id=1;`)
	conversation := f.conversation(t)
	ref := slice3Dish("r1", "f2")
	first := f.start(t, conversation, "old-card", "给我推荐一份沙县盖饭。")
	menu := first.tool("search_dishes", `{"purpose":"recommend","filter":{"q":"土豆盖饭"}}`)
	old := first.finish("recommend", "zh-CN", slice3Select(menu, ref))

	run := f.start(t, conversation, "read-card", "上次那份的规格和价格是什么？")
	decl := run.next.Request.Tools["get_dish_details"].Declaration()
	asOf := decl.InputSchema.Properties["as_of"]
	if asOf == nil || !slices.Contains(asOf.Enum, any("shown")) {
		t.Fatal("SDK model request did not advertise the shown mode")
	}
	args := slice3Encode(t, map[string]any{"as_of": "shown", "variants": "all", "ref": map[string]any{
		"restaurant_id": ref.RestaurantID, "food_id": ref.FoodID, "source_message_id": old.MessageID,
	}})
	facts := run.tool("get_dish_details", args)
	requireSlice3Receipt(t, "all displayed variants", facts, "ok", "")
	data := slice3Decode[struct {
		Variants []struct {
			ID string `json:"variant_id"`
		} `json:"variants"`
	}](t, facts.Data)
	if len(data.Variants) != 1 || data.Variants[0].ID != ref.VariantID {
		t.Fatalf("historical all variants included more than the displayed variant: %s", facts.Data)
	}
	proposal := slice3Encode(t, map[string]any{"kind": "recommend", "locale": "zh-CN",
		"refs": []slice3FinishRef{slice3Select(facts, ref)}})
	rejected := run.tool("finish", proposal)
	requireSlice3Receipt(t, "shown evidence cannot authorize a current recommendation", rejected, "not_executed", "invalid_observation")
	run.assertNoPublication()
	result := run.finish("detail", "zh-CN", slice3Select(facts, ref))
	requireSlice3DishResult(t, result, "detail", ref, 1000)
	if !strings.Contains(result.Text, "原卡显示") || !strings.Contains(result.Text, "10 元") {
		t.Fatalf("displayed detail did not identify its price as historical: %q", result.Text)
	}
}
