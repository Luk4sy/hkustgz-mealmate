package main

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/catalog"
)

const phase1VariantSetup = `
INSERT INTO food_variants(id,food_id,name,position,price_fen,price_basis,active) VALUES
 ('f2:large','f2','大份',1,1600,'listed',1),
 ('f2:disabled','f2','已停用',2,1700,'listed',0);
UPDATE seed_manifest SET target_counts_json='{"restaurants":3,"foods":8,"variants":10,"review_hold":0}' WHERE id=1;
`

const phase1LabelDDL = `
CREATE TABLE food_menu_labels (
    food_id TEXT PRIMARY KEY NOT NULL REFERENCES food(id) ON UPDATE RESTRICT ON DELETE RESTRICT,
    cuisine TEXT,
    ingredients TEXT,
    spice_level TEXT CHECK (spice_level IN ('辣', '不辣', '未知', '不适用')),
    annotated_spice_level TEXT CHECK (annotated_spice_level IN ('辣', '不辣', '未知', '不适用')),
    workbook_sha256 TEXT NOT NULL CHECK (length(workbook_sha256) = 64 AND workbook_sha256 NOT GLOB '*[^0-9a-f]*'),
    annotation_row INTEGER NOT NULL CHECK (annotation_row >= 2),
    review_row INTEGER CHECK (review_row >= 2),
    review_ingredients TEXT,
    review_source_type TEXT,
    review_note TEXT,
    review_sources_json TEXT CHECK (json_type(review_sources_json) = 'array')
);
`

const phase1LabelTable = phase1LabelDDL + `
INSERT INTO food_menu_labels(food_id,cuisine,ingredients,spice_level,annotated_spice_level,workbook_sha256,annotation_row) VALUES
 ('f1','闽菜','面条','不辣','不辣',printf('%064d',1),2),
 ('f2','粤菜','土豆、米饭或藜麦','不辣','不辣',printf('%064d',1),3),
 ('f3',NULL,char(9)||'   ','未知','不辣',printf('%064d',1),4),
 ('f4','未知','不适用','不适用','不适用',printf('%064d',1),5),
 ('f6','审核暂缓标签哨兵','审核暂缓食材哨兵','辣','辣',printf('%064d',1),7),
 ('f7','川菜','土豆、牛肉','辣','辣',printf('%064d',1),8),
 ('f8','不适用','未知','未知','辣',printf('%064d',1),9);
UPDATE food_menu_labels SET review_row=2,review_ingredients='phase1-private-review-ingredients',
 review_source_type='phase1-private-review-source',review_note='phase1-private-review-note',
 review_sources_json='[{"url":"https://example.invalid/phase1-private-review-url"}]';
`

type phase1Field struct{ status, value string }

type phase1Labels map[string]phase1Field

var phase1Unknown = phase1Field{status: "unknown"}
var phase1NA = phase1Field{status: "not_applicable"}
var phase1UnknownLabels = phase1Labels{"cuisine": phase1Unknown, "ingredients": phase1Unknown, "spice_level": phase1Unknown}
var phase1F2Labels = phase1Labels{
	"cuisine": {status: "recorded", value: "粤菜"}, "ingredients": {status: "recorded", value: "土豆、米饭或藜麦"},
	"spice_level": {status: "recorded", value: "不辣"},
}
var phase1F7Labels = phase1Labels{
	"cuisine": {status: "recorded", value: "川菜"}, "ingredients": {status: "recorded", value: "土豆、牛肉"},
	"spice_level": {status: "recorded", value: "辣"},
}

type phase1Variant struct {
	ID         string `json:"variant_id"`
	Label      string `json:"label"`
	Price      int    `json:"price_fen"`
	PriceBasis string `json:"price_basis"`
	Active     bool   `json:"active"`
}

type phase1Dish struct {
	Ref        catalog.Reference `json:"ref"`
	Name       string            `json:"name"`
	Price      int               `json:"price_fen"`
	PriceBasis string            `json:"price_basis"`
	Labels     json.RawMessage   `json:"menu_labels"`
	Variants   []phase1Variant   `json:"variants"`
}

type phase1SearchPage struct {
	Items []phase1Dish `json:"items"`
	Total int          `json:"total"`
}

func phase1Fixture(t *testing.T, setup string) *slice3Fixture {
	t.Helper()
	dir := t.TempDir()
	return openSlice3HistoryFixture(t, filepath.Join(dir, "runtime.sqlite"), filepath.Join(dir, "catalog.sqlite"), setup)
}

func phase1ReadTool(t *testing.T, run *slice3Run, tool, args string) (slice3Receipt, *string) {
	t.Helper()
	id := run.send(tool, args)
	run.next = nextCatalogRequest(t, run.fixture.provider)
	wire := run.next.toolReceipt(t, id)
	out := slice3Decode[struct {
		slice3Receipt
		Cursor *string `json:"next_cursor"`
	}](t, []byte(slice3Encode(t, wire)))
	return out.slice3Receipt, out.Cursor
}

func phase1CheckLabels(t *testing.T, operation string, raw json.RawMessage, want phase1Labels) {
	t.Helper()
	if len(raw) == 0 {
		t.Errorf("%s: missing menu_labels", operation)
		return
	}
	var actual map[string]struct {
		Status string          `json:"status"`
		Value  json.RawMessage `json:"value"`
	}
	if err := json.Unmarshal(raw, &actual); err != nil || len(actual) != len(want) {
		t.Errorf("%s: unexpected menu_labels %s: %v", operation, raw, err)
		return
	}
	for key, expected := range want {
		field, exists := actual[key]
		var value *string
		if !exists || field.Status != expected.status || json.Unmarshal(field.Value, &value) != nil ||
			(expected.value == "" && value != nil) || (expected.value != "" && (value == nil || *value != expected.value)) {
			t.Errorf("%s: %s = {%s, %s}, want {%s, %q}", operation, key, field.Status, field.Value, expected.status, expected.value)
		}
	}
}

func phase1CheckNoPrivateLabelData(t *testing.T, raw []byte) {
	t.Helper()
	for _, value := range []string{"annotated_spice_level", "workbook_sha256", "annotation_row", "review_row",
		"review_ingredients", "review_source_type", "review_note", "review_sources_json", "phase1-private-review-"} {
		if strings.Contains(string(raw), value) {
			t.Errorf("tool receipt exposed private %q: %s", value, raw)
		}
	}
}

func TestPhase1LabelsREDR1FactDishPages(t *testing.T) {
	f := phase1Fixture(t, phase1VariantSetup+phase1LabelTable)
	run := f.start(t, f.conversation(t), "dish-pages", "目录收录的土豆盖饭有哪些规格？")
	run.rawCatalog = true
	args := map[string]any{
		"purpose": "discover", "limit": 2, "filter": map[string]string{"q": "土豆盖饭"},
		"intent": remediationIntent{Kind: "fact", Seq: 1, Clauses: []remediationClause{
			{"dish_keyword", "土豆盖饭", "hard", "土豆盖饭"},
		}},
	}
	first, cursor := phase1ReadTool(t, run, "search_dishes", slice3Encode(t, args))
	requireSlice3Receipt(t, "first Fact dish page", first, "ok", "")
	page := slice3Decode[phase1SearchPage](t, first.Data)
	if page.Total != 3 || len(page.Items) != 2 || cursor == nil || *cursor == "" {
		t.Fatalf("first Fact dish page changed total, items or cursor: %s, cursor=%v", first.Data, cursor)
	}
	large := catalog.Reference{RestaurantID: "r1", FoodID: "f2", VariantID: "f2:large"}
	for i, want := range []struct {
		ref   catalog.Reference
		price int
	}{{slice3Dish("r1", "f2"), 1000}, {large, 1600}} {
		item := page.Items[i]
		if item.Ref != want.ref || item.Price != want.price || item.PriceBasis != "listed" || item.Name != "土豆盖饭" {
			t.Errorf("Fact candidate %d lost its existing identity/price: %+v", i, item)
		}
		phase1CheckLabels(t, want.ref.VariantID, item.Labels, phase1F2Labels)
	}
	phase1CheckNoPrivateLabelData(t, first.Data)

	args["cursor"] = *cursor
	second, cursor := phase1ReadTool(t, run, "search_dishes", slice3Encode(t, args))
	requireSlice3Receipt(t, "second Fact dish page", second, "ok", "")
	page = slice3Decode[phase1SearchPage](t, second.Data)
	other := slice3Dish("r2", "f7")
	if page.Total != 3 || len(page.Items) != 1 || cursor != nil ||
		page.Items[0].Ref != other || page.Items[0].Price != 900 || page.Items[0].PriceBasis != "listed" {
		t.Fatalf("second page lost the same-name dish in the other restaurant: %s, cursor=%v", second.Data, cursor)
	}
	phase1CheckLabels(t, "second page f7:base", page.Items[0].Labels, phase1F7Labels)
	phase1CheckNoPrivateLabelData(t, second.Data)
	requireSlice3DishResult(t, run.finish("search", "zh-CN", slice3Select(second, other)), "search", other, 900)
}

func TestPhase1LabelsREDR2CurrentDishDetails(t *testing.T) {
	f := phase1Fixture(t, phase1VariantSetup+phase1LabelTable)
	run := f.start(t, f.conversation(t), "current-detail", "看看两家店的土豆盖饭多少钱。")
	run.rawCatalog = true
	bound := run.tool("search_dishes", `{"purpose":"discover","intent":{"kind":"fact","source_input_seq":1,"clauses":[]}}`)
	requireSlice3Receipt(t, "bind Fact before exact detail", bound, "ok", "")

	large := catalog.Reference{RestaurantID: "r1", FoodID: "f2", VariantID: "f2:large"}
	first := run.tool("get_dish_details", slice3AllVariantArgs(t, large, "", "current"))
	requireSlice3Receipt(t, "current detail with all active variants", first, "ok", "")
	all := slice3Decode[phase1Dish](t, first.Data)
	wantVariants := []phase1Variant{{"f2:base", "标准份", 1000, "listed", true}, {"f2:large", "大份", 1600, "listed", true}}
	if all.Ref != large || all.Name != "土豆盖饭" || !slices.Equal(all.Variants, wantVariants) {
		t.Errorf("detail changed dish or variant facts: %s", first.Data)
	}
	phase1CheckLabels(t, "current detail f2 (all)", all.Labels, phase1F2Labels)
	phase1CheckNoPrivateLabelData(t, first.Data)

	other := slice3Dish("r2", "f7")
	second := run.tool("get_dish_details", slice3DetailArgs(t, other, "", "current"))
	requireSlice3Detail(t, "other restaurant's same-name dish", second, other, 900)
	phase1CheckLabels(t, "current detail f7 (original)", slice3Decode[phase1Dish](t, second.Data).Labels, phase1F7Labels)
	phase1CheckNoPrivateLabelData(t, second.Data)

	wrongRestaurant := catalog.Reference{RestaurantID: "r2", FoodID: "f2", VariantID: "f2:base"}
	wrongVariant := catalog.Reference{RestaurantID: "r1", FoodID: "f2", VariantID: "f7:base"}
	for _, ref := range []catalog.Reference{wrongRestaurant, wrongVariant} {
		got := run.tool("get_dish_details", slice3DetailArgs(t, ref, "", "current"))
		requireSlice3Receipt(t, "reject cross-restaurant or cross-food identity", got, "not_executed", "entity_conflict")
	}
	phase1RequireObservationCount(t, run, 3)
	requireSlice3DishResult(t, run.finish("detail", "zh-CN", slice3Select(first, large)), "detail", large, 1600)
}

func TestPhase1LabelsREDR3RestaurantMenuPages(t *testing.T) {
	f := phase1Fixture(t, phase1VariantSetup+phase1LabelTable+`
UPDATE restaurant SET active=0 WHERE id='r3';
UPDATE food SET active=0 WHERE id IN ('f4','f5');
UPDATE food SET review_hold=1 WHERE id='f6';
UPDATE seed_manifest SET target_counts_json='{"restaurants":3,"foods":8,"variants":10,"review_hold":1}' WHERE id=1;
`)
	run := f.start(t, f.conversation(t), "restaurant-menu", "沙县小吃的目录都有哪些菜？")
	run.rawCatalog = true
	bound := run.tool("search_restaurants", `{"purpose":"discover","restaurant_ids":["r1"],
"intent":{"kind":"fact","source_input_seq":1,"clauses":[{"kind":"restaurant","value":"r1","strength":"hard","quote":"沙县小吃"}]}}`)
	requireSlice3Receipt(t, "find exact restaurant before paging menu", bound, "ok", "")
	if strings.Contains(string(bound.Data), `"menu_labels"`) {
		t.Errorf("restaurant lookup exposed food labels: %s", bound.Data)
	}

	args := map[string]any{"ref": map[string]string{"restaurant_id": "r1", "obs_id": bound.ID}, "limit": 1}
	wantPages := []struct {
		food, category string
		variants       []phase1Variant
		labels         phase1Labels
	}{
		{"f2", "盖饭", []phase1Variant{{"f2:base", "标准份", 1000, "listed", true}, {"f2:large", "大份", 1600, "listed", true}}, phase1F2Labels},
		{"f3", "盖饭", []phase1Variant{{"f3:base", "标准份", 1200, "listed", true}}, phase1UnknownLabels},
		{"f1", "面食", []phase1Variant{{"f1:base", "标准份", 1500, "listed", true}}, phase1Labels{
			"cuisine": {status: "recorded", value: "闽菜"}, "ingredients": {status: "recorded", value: "面条"},
			"spice_level": {status: "recorded", value: "不辣"},
		}},
	}
	var first slice3Receipt
	for i, want := range wantPages {
		got, cursor := phase1ReadTool(t, run, "get_restaurant_menu", slice3Encode(t, args))
		requireSlice3Receipt(t, "read one page of the authorized menu", got, "ok", "")
		if i == 0 {
			first = got
		}
		page := slice3Decode[struct {
			Restaurant catalog.Reference `json:"restaurant"`
			Total      int               `json:"total"`
			Scope      string            `json:"total_scope"`
			Groups     []struct {
				Category string       `json:"category"`
				Items    []phase1Dish `json:"items"`
			} `json:"groups"`
		}](t, got.Data)
		if page.Restaurant.RestaurantID != "r1" || page.Total != 3 || page.Scope != "active_visible_food_records" ||
			len(page.Groups) != 1 || len(page.Groups[0].Items) != 1 {
			t.Fatalf("menu page %d changed scope, total or projection: %s", i+1, got.Data)
		}
		group := page.Groups[0]
		dish := group.Items[0]
		if group.Category != want.category || dish.Ref != (catalog.Reference{RestaurantID: "r1", FoodID: want.food}) ||
			!reflect.DeepEqual(dish.Variants, want.variants) {
			t.Errorf("menu page %d changed item order or active variants: %s", i+1, got.Data)
		}
		phase1CheckLabels(t, "restaurant menu "+want.food, dish.Labels, want.labels)
		phase1CheckNoPrivateLabelData(t, got.Data)
		if i == len(wantPages)-1 {
			if cursor != nil {
				t.Errorf("final menu page returned an extra cursor: %q", *cursor)
			}
		} else {
			if cursor == nil || *cursor == "" {
				t.Fatal("menu continuation cursor is missing")
			}
			args = map[string]any{"restaurant_id": "r1", "limit": 1, "cursor": *cursor}
		}
	}
	wrong := run.tool("get_restaurant_menu", `{"restaurant_id":"r2"}`)
	requireSlice3Receipt(t, "different restaurant outside the bound Fact", wrong, "not_executed", "entity_conflict")
	inactive := run.tool("get_restaurant_menu", `{"restaurant_id":"r3"}`)
	requireSlice3Receipt(t, "inactive restaurant cannot expose a menu", inactive, "not_executed", "invalid_restaurant_id")
	phase1RequireObservationCount(t, run, 4)
	root := catalog.Reference{RestaurantID: "r1"}
	result := run.finish("detail", "zh-CN", slice3Select(first, root))
	if result.Kind != "detail" || len(result.Items) != 1 || result.Items[0].Reference != root {
		t.Fatalf("verified menu did not support the original restaurant result: %+v", result)
	}
}

func TestPhase1LabelsREDR4LabelStatesAndLegacyCatalog(t *testing.T) {
	const core = `UPDATE food SET active=0 WHERE id NOT IN ('f3','f4','f5','f8');`
	for _, tc := range []struct {
		name, labels string
		want         map[string]phase1Labels
	}{
		{"labeled", phase1LabelTable, map[string]phase1Labels{
			"f4": {"cuisine": phase1Unknown, "ingredients": phase1NA, "spice_level": phase1NA},
			"f8": {"cuisine": phase1NA, "ingredients": phase1Unknown, "spice_level": phase1Unknown},
		}},
		{"legacy", "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := phase1Fixture(t, core+tc.labels)
			run := f.start(t, f.conversation(t), tc.name, "目录收录了哪些菜？")
			run.rawCatalog = true
			got := run.tool("search_dishes", `{"purpose":"discover","limit":5,"intent":{"kind":"fact","source_input_seq":1,"clauses":[]}}`)
			requireSlice3Receipt(t, "optional label table does not change successful core reads", got, "ok", "")
			page := slice3Decode[phase1SearchPage](t, got.Data)
			if page.Total != 4 || len(page.Items) != 4 {
				t.Fatalf("expected all four visible dishes: %s", got.Data)
			}
			var foods []string
			for _, dish := range page.Items {
				foods = append(foods, dish.Ref.FoodID)
				want, listed := tc.want[dish.Ref.FoodID]
				if !listed {
					want = phase1UnknownLabels
				}
				phase1CheckLabels(t, tc.name+" "+dish.Ref.FoodID, dish.Labels, want)
			}
			slices.Sort(foods)
			if !slices.Equal(foods, []string{"f3", "f4", "f5", "f8"}) {
				t.Errorf("optional labels changed visible identities: %v", foods)
			}
			phase1CheckNoPrivateLabelData(t, got.Data)
			ref := slice3Dish("r1", "f3")
			requireSlice3DishResult(t, run.finish("search", "zh-CN", slice3Select(got, ref)), "search", ref, 1200)
		})
	}
}

func phase1RequireObservationCount(t *testing.T, run *slice3Run, want int) {
	t.Helper()
	var count int
	err := run.fixture.service.runtimeDB.QueryRowContext(t.Context(),
		"SELECT count(*) FROM v2_catalog_observation WHERE run_id=?", run.id).Scan(&count)
	if err != nil || count != want {
		t.Errorf("expected %d successful observations, got count=%d err=%v", want, count, err)
	}
}
