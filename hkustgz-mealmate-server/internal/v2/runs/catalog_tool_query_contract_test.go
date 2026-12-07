package runs

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"testing"
)

type dishToolItem struct {
	Ref        contractEntityRef `json:"ref"`
	Name       string            `json:"name"`
	Price      *int64            `json:"price_fen"`
	PriceBasis *string           `json:"price_basis"`
	Match      []string          `json:"match"`
	Evidence   []json.RawMessage `json:"evidence"`
	Unmet      []json.RawMessage `json:"unmet"`
}

type dishToolData struct {
	Items   []dishToolItem `json:"items"`
	Filters struct {
		Purpose  string `json:"purpose"`
		MaxPrice *int64 `json:"max_price_fen"`
		Version  int    `json:"constraint_version"`
	} `json:"effective_filters"`
}

func dishes(t *testing.T, receipt catalogWireReceipt) dishToolData {
	t.Helper()
	var data dishToolData
	decodeContractJSON(t, receipt.Data, &data)
	if data.Items == nil {
		t.Errorf("candidate items must be an array: %s", receipt.Data)
	}
	for _, item := range data.Items {
		if item.Ref.RestaurantID == "" || item.Ref.FoodID == "" || item.Ref.VariantID == "" {
			t.Errorf("incomplete dish reference: %+v", item.Ref)
		}
	}
	return data
}

func dishVariantIDs(data dishToolData) []string {
	out := make([]string, 0, len(data.Items))
	for _, item := range data.Items {
		out = append(out, item.Ref.VariantID)
	}
	return out
}

func wantIDs(t *testing.T, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("IDs %v, want %v", got, want)
	}
}

func TestSearchDishesDiscoverIncludesVisibleAddons(t *testing.T) {
	r := newCatalogFixture(t).newRun(t, "student")
	got := r.call(t, "search_dishes", `{"purpose":"discover","filter":{"q":"加料"}}`)
	expectStatus(t, got, "ok", "")
	data := dishes(t, got)
	wantIDs(t, dishVariantIDs(data), []string{"va"})
	if data.Filters.Purpose != "discover" || slices.Contains(data.Items[0].Match, "main_meal") {
		t.Fatalf("discovery mislabeled an add-on: %s", got.Data)
	}
}

func TestSearchDishesRecommendEligibility(t *testing.T) {
	r := newCatalogFixture(t).newRun(t, "student")
	got := r.call(t, "search_dishes", `{"purpose":"recommend","filter":{"restaurant_id":"r1"},"limit":5}`)
	expectStatus(t, got, "ok", "")
	wantIDs(t, dishVariantIDs(dishes(t, got)), []string{"v1", "v1-large", "v1-free", "vv"})
}

func TestSearchDishesUnknownEligibilityFields(t *testing.T) {
	r := newCatalogFixture(t).newRun(t, "student")
	got := r.call(t, "search_dishes", `{"purpose":"recommend","filter":{"restaurant_id":"r1","q":"BEEF BOWL"},"limit":1}`)
	expectStatus(t, got, "ok", "")
	data := dishes(t, got)
	wantIDs(t, dishVariantIDs(data), []string{"v1"})
	if data.Items[0].Ref != standardDish {
		t.Fatalf("confirmed meal with unknown classification fields did not retain identity: %+v", data.Items[0])
	}
}

func TestSearchDishesPriceBasis(t *testing.T) {
	r := newCatalogFixture(t).newRun(t, "student")
	browse := r.call(t, "search_dishes", `{"purpose":"discover","filter":{"restaurant_id":"r2"}}`)
	expectStatus(t, browse, "ok", "")
	data := dishes(t, browse)
	wantIDs(t, dishVariantIDs(data), []string{"v2", "v2-start", "v2-unknown"})
	for i, basis := range []string{"reference", "starting_at"} {
		row := data.Items[i]
		if row.Price == nil || *row.Price != 800 || row.PriceBasis == nil || *row.PriceBasis != basis {
			t.Errorf("non-listed price changed: %+v", row)
		}
	}
	if row := data.Items[2]; row.Price != nil || row.PriceBasis != nil {
		t.Fatalf("unknown price was assigned a value: %+v", row)
	}
	var fields struct {
		Items []map[string]json.RawMessage `json:"items"`
	}
	decodeContractJSON(t, browse.Data, &fields)
	if string(fields.Items[2]["price_fen"]) != "null" || string(fields.Items[2]["price_basis"]) != "null" {
		t.Fatalf("unknown price fields must be explicit JSON null: %s", browse.Data)
	}
	want := r.call(t, "search_dishes", `{"purpose":"recommend","filter":{"restaurant_id":"r2","max_price_fen":1500}}`)
	expectStatus(t, want, "insufficient_evidence", "")
	wantIDs(t, dishVariantIDs(dishes(t, want)), nil)
}

func TestSearchDishesPriceBoundary(t *testing.T) {
	r := newCatalogFixture(t).newRun(t, "student")
	got := r.call(t, "search_dishes", `{"purpose":"recommend","filter":{"q":"牛肉饭","max_price_fen":1500}}`)
	expectStatus(t, got, "ok", "")
	data := dishes(t, got)
	wantIDs(t, dishVariantIDs(data), []string{"v1", "v1-free"})
	for i, price := range []int64{1500, 0} {
		row := data.Items[i]
		if row.Price == nil || *row.Price != price || row.PriceBasis == nil || *row.PriceBasis != "listed" || !slices.Contains(row.Match, "budget") {
			t.Errorf("missing listed-price budget evidence: %+v", row)
		}
	}
}

func TestSearchDishesUnknownPriceIsInsufficient(t *testing.T) {
	r := newCatalogFixture(t).newRun(t, "student")
	got := r.call(t, "search_dishes", `{"purpose":"recommend","filter":{"restaurant_id":"r2","q":"牛肉饭","max_price_fen":1500}}`)
	expectStatus(t, got, "insufficient_evidence", "")
	expectWarnings(t, got, "price_unknown", "price_not_listed")
	wantIDs(t, dishVariantIDs(dishes(t, got)), nil)
}

func TestSearchDishesEmptyVsInsufficient(t *testing.T) {
	for _, tc := range []struct{ name, args, status string }{
		{"absent_name", `{"purpose":"recommend","filter":{"q":"不存在的商品","max_price_fen":1500}}`, "empty"},
		{"known_over_budget", `{"purpose":"recommend","filter":{"q":"鸡肉粉","max_price_fen":1500}}`, "empty"},
		{"missing_evidence", `{"purpose":"recommend","filter":{"restaurant_id":"r2","max_price_fen":1500}}`, "insufficient_evidence"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newCatalogFixture(t).newRun(t, "student")
			got := r.call(t, "search_dishes", tc.args)
			expectStatus(t, got, tc.status, "")
			wantIDs(t, dishVariantIDs(dishes(t, got)), nil)
		})
	}
	t.Run("unavailable_is_not_empty", func(t *testing.T) {
		fixture := newCatalogFixture(t)
		r := fixture.newRun(t, "student")
		if err := fixture.menu.Close(); err != nil {
			t.Fatal(err)
		}
		got, err := r.execute(t, r.proposal(t, "search_dishes", `{"purpose":"discover"}`))
		if err == nil {
			expectStatus(t, got, "not_executed", "catalog_unavailable")
		}
		expectObservationCount(t, r, 0)
	})
}

func TestSearchDishesKeywordAndAlias(t *testing.T) {
	for _, tc := range []struct {
		name, query, status string
		ids                 []string
	}{
		{"stored_name", "牛肉饭", "ok", []string{"v1", "v1-large", "v1-free", "v2", "v2-start"}},
		{"approved_case_insensitive_alias", "beef bowl", "ok", []string{"v1", "v1-large", "v1-free"}},
		{"collector_note_is_not_alias", "internal-note-only", "empty", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newCatalogFixture(t).newRun(t, "student")
			got := r.call(t, "search_dishes", fmt.Sprintf(`{"purpose":"discover","filter":{"q":%q},"limit":5}`, tc.query))
			expectStatus(t, got, tc.status, "")
			wantIDs(t, dishVariantIDs(dishes(t, got)), tc.ids)
		})
	}
}

func TestSearchDishesStableCursor(t *testing.T) {
	r := newCatalogFixture(t).newRun(t, "student")
	var cursor *string
	var all []string
	for page := 0; page < 3; page++ {
		rawCursor, _ := json.Marshal(cursor)
		args := fmt.Sprintf(`{"purpose":"recommend","filter":{"q":"牛肉饭","restaurant_id":"r1"},"limit":1,"cursor":%s}`, rawCursor)
		got := r.call(t, "search_dishes", args)
		expectStatus(t, got, "ok", "")
		all = append(all, dishVariantIDs(dishes(t, got))...)
		cursor = got.NextCursor
		if (page < 2) != (cursor != nil) {
			t.Fatalf("unexpected cursor after page %d: %s", page+1, got.raw)
		}
	}
	wantIDs(t, all, []string{"v1", "v1-large", "v1-free"})
}

func TestSearchDishesCursorBindsFilterAndDigest(t *testing.T) {
	for _, name := range []string{"filter", "purpose", "revision", "digest", "constraint_version", "limit", "malformed", "other_run", "version_before_filter", "version_before_conflicting_filter"} {
		t.Run(name, func(t *testing.T) {
			fixture := newCatalogFixture(t)
			r := fixture.newRun(t, "student")
			first := r.call(t, "search_dishes", `{"purpose":"recommend","filter":{"q":"牛肉饭"},"limit":1}`)
			expectStatus(t, first, "ok", "")
			if first.NextCursor == nil {
				t.Fatal("expected more than one page of matching dishes")
			}
			purpose, q, limit, code := "recommend", "牛肉饭", 1, "invalid_cursor"
			cursor := *first.NextCursor
			observations := 1
			switch name {
			case "filter":
				q = "鸡肉粉"
			case "purpose":
				purpose = "discover"
			case "revision":
				r.acceptInput(t)
				code = "stale_cursor"
			case "digest":
				fixture.menu, fixture.digest, _ = openContractCatalog(t, "换名目录餐厅")
				code = "stale_cursor"
			case "constraint_version":
				updated := r.call(t, "search_dishes", budgetSearch)
				expectStatus(t, updated, "ok", "")
				if updated.InputRev != first.InputRev || dishes(t, updated).Filters.Version <= dishes(t, first).Filters.Version {
					t.Fatal("constraint update must invalidate the cursor without advancing the input revision")
				}
				observations++
				code = "stale_cursor"
			case "limit":
				limit = 2
			case "malformed":
				cursor = "malformed cursor"
			case "other_run":
				r = fixture.newRun(t, "student")
				observations = 0
			case "version_before_filter":
				r.acceptInput(t)
				q = "鸡肉粉"
				code = "stale_cursor"
			case "version_before_conflicting_filter":
				updated := r.call(t, "search_dishes", `{"purpose":"recommend","changes":[{"field":"q","op":"set","value":"牛肉饭","source_input_seq":1}]}`)
				expectStatus(t, updated, "ok", "")
				observations++
				q = "鸡肉粉"
				code = "stale_cursor"
			}
			args := fmt.Sprintf(`{"purpose":%q,"filter":{"q":%q},"limit":%d,"cursor":%q}`, purpose, q, limit, cursor)
			got := r.call(t, "search_dishes", args)
			expectStatus(t, got, "not_executed", code)
			expectObservationCount(t, r, observations)
		})
	}
}

func TestSearchDishesAlternativesPreserveConstraints(t *testing.T) {
	r := newCatalogFixture(t).newRun(t, "student")
	const search = `{"purpose":"recommend","filter":{"q":"鸡肉粉"},"changes":[{"field":"max_price_fen","op":"set","value":1500,"source_input_seq":1}]}`
	const alternatives = `{"purpose":"alternatives","filter":{"q":"鸡肉粉"}}`
	before := r.call(t, "search_dishes", alternatives)
	expectStatus(t, before, "not_executed", "")
	noMatch := r.call(t, "search_dishes", search)
	expectStatus(t, noMatch, "empty", "")
	got := r.call(t, "search_dishes", alternatives)
	expectStatus(t, got, "ok", "")
	data := dishes(t, got)
	wantIDs(t, dishVariantIDs(data), []string{"vv"})
	if len(data.Items[0].Unmet) == 0 {
		t.Fatalf("alternative did not explain its unmet budget: %s", got.Data)
	}
	still := r.call(t, "search_dishes", `{"purpose":"recommend","filter":{"q":"鸡肉粉"}}`)
	expectStatus(t, still, "empty", "")
	filters := dishes(t, still).Filters
	if filters.MaxPrice == nil || *filters.MaxPrice != 1500 || filters.Version != dishes(t, noMatch).Filters.Version {
		t.Fatalf("alternatives changed the original constraints: %s", still.Data)
	}
}

type restaurantToolItem struct {
	ID      string              `json:"restaurant_id"`
	Address *string             `json:"address"`
	Area    *string             `json:"area"`
	Hours   *string             `json:"hours_state"`
	Refs    []contractEntityRef `json:"eligible_dish_refs"`
	Count   int                 `json:"menu_count"`
	Scope   string              `json:"menu_count_scope"`
}

func restaurants(t *testing.T, got catalogWireReceipt) []restaurantToolItem {
	t.Helper()
	var data struct {
		Items []restaurantToolItem `json:"items"`
	}
	decodeContractJSON(t, got.Data, &data)
	if data.Items == nil {
		t.Errorf("restaurant items must be an array: %s", got.Data)
	}
	return data.Items
}

func TestSearchRestaurantsExactIDs(t *testing.T) {
	r := newCatalogFixture(t).newRun(t, "student")
	got := r.call(t, "search_restaurants", `{"purpose":"discover","filter":{"q":"北面馆"},"restaurant_ids":["r2"]}`)
	expectStatus(t, got, "ok", "")
	list := restaurants(t, got)
	if len(list) != 1 || list[0].ID != "r2" {
		t.Fatalf("exact ID admitted a same-name restaurant: %s", got.Data)
	}
	missing := r.call(t, "search_restaurants", `{"purpose":"discover","filter":{"q":"北面馆"},"restaurant_ids":["missing"]}`)
	if missing.Status == "not_executed" {
		var rejected struct {
			Items []restaurantToolItem `json:"items"`
		}
		decodeContractJSON(t, missing.Data, &rejected)
		if len(rejected.Items) != 0 {
			t.Fatalf("rejected exact-ID lookup returned substitute restaurants: %s", missing.Data)
		}
	} else {
		expectStatus(t, missing, "empty", "")
		if list := restaurants(t, missing); len(list) != 0 {
			t.Fatalf("unknown ID used fuzzy fallback: %+v", list)
		}
	}
}

func TestSearchRestaurantsBudgetRequiresEligibleDish(t *testing.T) {
	r := newCatalogFixture(t).newRun(t, "student")
	got := r.call(t, "search_restaurants", `{"purpose":"recommend","filter":{"category":"盖饭","max_price_fen":1500}}`)
	expectStatus(t, got, "ok", "")
	list := restaurants(t, got)
	if len(list) != 1 || list[0].ID != "r1" || len(list[0].Refs) == 0 {
		t.Fatalf("incorrect budget-compatible restaurants: %s", got.Data)
	}
	for _, ref := range list[0].Refs {
		if ref.RestaurantID != "r1" || ref.FoodID != "f1" || (ref.VariantID != "v1" && ref.VariantID != "v1-free") {
			t.Fatalf("budget claim was backed by an ineligible variant: %+v", ref)
		}
	}
}

func TestSearchRestaurantsHoursUnknown(t *testing.T) {
	r := newCatalogFixture(t).newRun(t, "student")
	got := r.call(t, "search_restaurants", `{"purpose":"discover","restaurant_ids":["r2"],"filter":{"at":"2026-11-30T04:00:00Z"}}`)
	if got.Status == "insufficient_evidence" {
		expectWarnings(t, got, "hours_unknown")
		for _, row := range restaurants(t, got) {
			if row.Hours == nil || *row.Hours != "unknown" {
				t.Fatalf("insufficient schedule evidence mislabeled a restaurant: %s", got.Data)
			}
		}
		return
	}
	expectStatus(t, got, "ok", "")
	list := restaurants(t, got)
	if len(list) != 1 || list[0].Hours == nil || *list[0].Hours != "unknown" {
		t.Fatalf("missing hours not shown as unknown: %s", got.Data)
	}
}

func TestSearchRestaurantsUsesShanghaiSchedule(t *testing.T) {
	r := newCatalogFixture(t).newRun(t, "student")
	got := r.call(t, "search_restaurants", `{"purpose":"discover","restaurant_ids":["r1"],"filter":{"at":"2026-11-30T04:00:00Z"}}`)
	expectStatus(t, got, "ok", "")
	rows := restaurants(t, got)
	if len(rows) != 1 || rows[0].Hours == nil || *rows[0].Hours != "open" ||
		rows[0].Address == nil || *rows[0].Address != "东区一楼" || rows[0].Area != nil {
		t.Fatalf("expected Monday noon in Shanghai and stored location, got %s", got.Data)
	}
}

func TestSearchRestaurantsMenuCountScope(t *testing.T) {
	r := newCatalogFixture(t).newRun(t, "student")
	got := r.call(t, "search_restaurants", `{"purpose":"discover","restaurant_ids":["r3","r2"]}`)
	expectStatus(t, got, "ok", "")
	list := restaurants(t, got)
	if len(list) != 2 || list[0].ID != "r2" || list[0].Count != 1 || list[1].ID != "r3" || list[1].Count != 0 {
		t.Fatalf("expected one food with three variants plus an empty restaurant: %s", got.Data)
	}
	for _, row := range list {
		if row.Scope != "active_visible_food_records" || row.Area != nil || row.Hours != nil {
			t.Errorf("menu count or missing business facts were projected incorrectly: %+v", row)
		}
	}
}

type detailData struct {
	Ref      contractEntityRef `json:"ref"`
	Variants []struct {
		ID    string `json:"variant_id"`
		Price *int64 `json:"price_fen"`
	} `json:"variants"`
	Description json.RawMessage   `json:"description"`
	ImageURL    json.RawMessage   `json:"image_url"`
	Sources     []json.RawMessage `json:"source_refs"`
}

func TestGetDishDetailsExactIdentity(t *testing.T) {
	r := newCatalogFixture(t).newRun(t, "student")
	got := r.call(t, "get_dish_details", `{"ref":{"restaurant_id":"r2","food_id":"f1"},"as_of":"current"}`)
	expectStatus(t, got, "not_executed", "entity_conflict")
	expectObservationCount(t, r, 0)
}

func TestGetDishDetailsVariantOwnership(t *testing.T) {
	for _, tc := range []struct {
		name, args, code string
		variants         []string
	}{
		{"wrong_owner", `{"ref":{"restaurant_id":"r1","food_id":"f1","variant_id":"v2"}}`, "entity_conflict", nil},
		{"inactive_original", `{"ref":{"restaurant_id":"r1","food_id":"f1","variant_id":"v1-disabled"}}`, "unavailable", nil},
		{"exact_original", `{"ref":{"restaurant_id":"r1","food_id":"f1","variant_id":"v1-large"}}`, "", []string{"v1-large"}},
		{"primary", `{"ref":{"restaurant_id":"r1","food_id":"f1"}}`, "", []string{"v1"}},
		{"all_active", `{"ref":{"restaurant_id":"r1","food_id":"f1"},"variants":"all"}`, "", []string{"v1", "v1-large", "v1-free"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newCatalogFixture(t).newRun(t, "student")
			got := r.call(t, "get_dish_details", tc.args)
			if tc.code != "" {
				expectStatus(t, got, "not_executed", tc.code)
				expectObservationCount(t, r, 0)
				return
			}
			expectStatus(t, got, "ok", "")
			var data detailData
			decodeContractJSON(t, got.Data, &data)
			var ids []string
			for _, v := range data.Variants {
				ids = append(ids, v.ID)
			}
			wantIDs(t, ids, tc.variants)
			if string(data.Description) != "null" || string(data.ImageURL) != "null" || data.Ref.RestaurantID != "r1" || data.Ref.FoodID != "f1" || data.Sources == nil {
				t.Fatalf("unexpected detail facts: %s", got.Data)
			}
		})
	}
}

func TestGetDishDetailsShownUnavailable(t *testing.T) {
	r := newCatalogFixture(t).newRun(t, "student")
	got := r.call(t, "get_dish_details", `{"ref":{"restaurant_id":"r1","food_id":"f1","variant_id":"v1","source_message_id":"legacy-text-only"},"as_of":"shown"}`)
	expectStatus(t, got, "not_executed", "source_not_available")
	expectObservationCount(t, r, 0)
}

type menuData struct {
	Groups []struct {
		Category json.RawMessage `json:"category"`
		Items    []struct {
			Ref      contractEntityRef `json:"ref"`
			Variants []struct {
				ID string `json:"variant_id"`
			} `json:"variants"`
		} `json:"items"`
	} `json:"groups"`
	Total int    `json:"total"`
	Scope string `json:"total_scope"`
}

func TestGetRestaurantMenuEntityConflict(t *testing.T) {
	for _, tc := range []struct{ name, refID, explicitID, code string }{
		{"matching_ref_only", "r1", "", ""},
		{"explicit_id_conflict", "r1", "r2", "entity_conflict"},
		{"unobserved_restaurant", "r2", "", "invalid_observation"},
		{"foreign_run_observation", "r1", "", "invalid_observation"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newCatalogFixture(t)
			r := fixture.newRun(t, "student")
			search := r.call(t, "search_restaurants", `{"purpose":"discover","restaurant_ids":["r1"]}`)
			expectStatus(t, search, "ok", "")
			if search.ID == "" {
				t.Fatal("expected a restaurant search Observation")
			}
			observations := 1
			if tc.name == "foreign_run_observation" {
				r = fixture.newRun(t, "student")
				observations = 0
			}
			args := fmt.Sprintf(`{"ref":{"restaurant_id":%q,"obs_id":%q}}`, tc.refID, search.ID)
			if tc.explicitID != "" {
				args = fmt.Sprintf(`{"restaurant_id":%q,"ref":{"restaurant_id":%q,"obs_id":%q}}`, tc.explicitID, tc.refID, search.ID)
			}
			if tc.code != "" {
				if err := fixture.menu.Close(); err != nil {
					t.Fatal(err)
				}
				got := r.call(t, "get_restaurant_menu", args)
				expectStatus(t, got, "not_executed", tc.code)
				expectObservationCount(t, r, observations)
				return
			}
			got := r.call(t, "get_restaurant_menu", args)
			expectStatus(t, got, "ok", "")
			var data struct {
				Restaurant struct {
					ID string `json:"restaurant_id"`
				} `json:"restaurant"`
			}
			decodeContractJSON(t, got.Data, &data)
			if data.Restaurant.ID != "r1" {
				t.Fatalf("menu did not inherit the observed restaurant: %s", got.Data)
			}
		})
	}
}

func TestGetRestaurantMenuStablePagination(t *testing.T) {
	r := newCatalogFixture(t).newRun(t, "student")
	var cursor *string
	var foods, allVariants []string
	for page := 0; page < 10; page++ {
		rawCursor, _ := json.Marshal(cursor)
		got := r.call(t, "get_restaurant_menu", fmt.Sprintf(`{"restaurant_id":"r1","limit":2,"cursor":%s}`, rawCursor))
		expectStatus(t, got, "ok", "")
		var data menuData
		decodeContractJSON(t, got.Data, &data)
		if data.Total != 6 || data.Scope != "active_visible_food_records" || len(data.Groups) == 0 {
			t.Fatalf("bad grouped menu page or count: %s", got.Data)
		}
		var pageFoods []string
		for _, group := range data.Groups {
			for _, item := range group.Items {
				if item.Ref.RestaurantID != "r1" || item.Ref.FoodID == "" {
					t.Fatalf("incorrect menu item identity: %+v", item.Ref)
				}
				pageFoods = append(pageFoods, item.Ref.FoodID)
				var itemVariants []string
				for _, v := range item.Variants {
					itemVariants = append(itemVariants, v.ID)
				}
				if item.Ref.FoodID == "f1" {
					wantIDs(t, itemVariants, []string{"v1", "v1-large", "v1-free"})
				}
				allVariants = append(allVariants, itemVariants...)
			}
		}
		if len(pageFoods) == 0 || len(pageFoods) > 2 {
			t.Fatalf("food page size outside limit 2: %v", pageFoods)
		}
		foods = append(foods, pageFoods...)
		cursor = got.NextCursor
		if cursor == nil {
			if page == 0 {
				t.Fatal("expected more than one menu page")
			}
			break
		}
	}
	if cursor != nil {
		t.Fatal("menu cursor did not reach the end")
	}
	wantIDs(t, foods, []string{"fa", "fs", "fc", "fp", "f1", "fv"})
	wantIDs(t, allVariants, []string{"va", "vs", "vc", "vp", "v1", "v1-large", "v1-free", "vv"})
}

func TestGetRestaurantMenuPageSizeDefaultsAndMaximum(t *testing.T) {
	fixture := newCatalogFixture(t, func(db *sql.DB) {
		sqlExec(t, db, `
WITH RECURSIVE page_rows(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM page_rows WHERE n<50)
INSERT INTO food(id,code,restaurant_id,name,category,review_hold,meal_role,review_status,active)
SELECT printf('page-%02d',n),printf('page-%02d',n),'r1',printf('分页菜%02d',n),'餐单分页',0,'main_meal','confirmed',1
FROM page_rows;
INSERT INTO food_variants(id,food_id,name,position,price_fen,price_basis,active)
SELECT id||'-standard',id,'标准份',1,1500,'listed',1 FROM food WHERE id LIKE 'page-%';
INSERT INTO food_variants(id,food_id,name,position,price_fen,price_basis,active) VALUES
 ('page-01-old','page-01','停用规格',0,1200,'listed',0),
 ('page-01-large','page-01','大份',2,1800,'listed',1);`)
	})
	for _, tc := range []struct {
		name string
		args string
		want int
	}{
		{"default_20_foods", `{"restaurant_id":"r1"}`, 20},
		{"maximum_50_foods", `{"restaurant_id":"r1","limit":50}`, 50},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := fixture.newRun(t, "student")
			got := r.call(t, "get_restaurant_menu", tc.args)
			expectStatus(t, got, "ok", "")
			var data menuData
			decodeContractJSON(t, got.Data, &data)
			if data.Total != 56 || data.Scope != "active_visible_food_records" || got.NextCursor == nil {
				t.Fatalf("menu needs a food count of 56 and a cursor: %s", got.raw)
			}
			wantFoods := []string{"fa", "fs", "fc", "fp", "f1", "fv"}
			for n := 1; len(wantFoods) < tc.want; n++ {
				wantFoods = append(wantFoods, fmt.Sprintf("page-%02d", n))
			}
			var foods, firstExtraVariants []string
			for _, group := range data.Groups {
				for _, item := range group.Items {
					foods = append(foods, item.Ref.FoodID)
					if item.Ref.FoodID == "page-01" {
						for _, v := range item.Variants {
							firstExtraVariants = append(firstExtraVariants, v.ID)
						}
					}
				}
			}
			wantIDs(t, foods, wantFoods)
			wantIDs(t, firstExtraVariants, []string{"page-01-standard", "page-01-large"})
		})
	}
}

func TestGetRestaurantMenuNullCategory(t *testing.T) {
	r := newCatalogFixture(t).newRun(t, "student")
	got := r.call(t, "get_restaurant_menu", `{"restaurant_id":"r1"}`)
	expectStatus(t, got, "ok", "")
	var data menuData
	decodeContractJSON(t, got.Data, &data)
	if len(data.Groups) == 0 || string(data.Groups[0].Category) != "null" || len(data.Groups[0].Items) != 1 || data.Groups[0].Items[0].Ref.FoodID != "fa" {
		t.Fatalf("NULL category did not remain NULL in the first group: %s", got.Data)
	}
}

func TestCatalogToolSchemasRejectInvalidInputs(t *testing.T) {
	for _, tc := range []struct{ name, tool, args string }{
		{"dish_unknown_field", "search_dishes", `{"purpose":"discover","filter":{"unrecognized_key":"a"}}`},
		{"fractional_price", "search_dishes", `{"purpose":"discover","filter":{"max_price_fen":15.01}}`},
		{"invalid_purpose", "search_dishes", `{"purpose":"guess"}`},
		{"dish_too_many", "search_dishes", `{"purpose":"discover","limit":6}`},
		{"restaurant_bad_id_array", "search_restaurants", `{"purpose":"discover","restaurant_ids":[42]}`},
		{"missing_time_offset", "search_restaurants", `{"purpose":"discover","filter":{"at":"2026-11-30T12:00:00"}}`},
		{"details_missing_ref", "get_dish_details", `{"variants":"all"}`},
		{"menu_missing_identity", "get_restaurant_menu", `{"at":"2026-11-30T12:00:00+08:00"}`},
		{"menu_ref_missing_observation", "get_restaurant_menu", `{"ref":{"restaurant_id":"r1"}}`},
		{"menu_ref_with_historical_card", "get_restaurant_menu", `{"ref":{"restaurant_id":"r1","obs_id":"o1","source_message_id":"old-card"}}`},
		{"menu_too_many", "get_restaurant_menu", `{"restaurant_id":"r1","limit":51}`},
		{"finish_model_price", "finish", `{"kind":"recommend","refs":[],"locale":"zh-CN","price_fen":1}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newCatalogFixture(t)
			r := fixture.newRun(t, "student")
			if err := fixture.menu.Close(); err != nil {
				t.Fatal(err)
			}
			got := r.call(t, tc.tool, tc.args)
			expectStatus(t, got, "not_executed", "invalid_arguments")
			expectObservationCount(t, r, 0)
		})
	}
}
