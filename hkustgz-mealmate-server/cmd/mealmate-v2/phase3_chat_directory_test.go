package main

import (
	"slices"
	"testing"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/catalog"
)

const phase3DirectoryFirstPage = `{"purpose":"discover","intent":{"kind":"fact","source_input_seq":1,"clauses":[]},"limit":2}`

func TestPhase3ChatDirectorySearch(t *testing.T) {
	for _, tc := range []struct {
		name     string
		allPages bool
		explicit bool
		want     []string
	}{
		{name: "first page observation", want: []string{"r2", "r3", "r1"}},
		{name: "all page observations", allPages: true, want: []string{"r2", "r3", "r1"}},
		{name: "explicit subset", explicit: true, want: []string{"r2"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSlice3Fixture(t)
			run := f.start(t, f.conversation(t), "directory", "学校目前有什么餐厅？")
			run.rawCatalog = true
			first := run.tool("search_restaurants", phase3DirectoryFirstPage)
			requireSlice3Receipt(t, "first page", first, "ok", "")
			page := slice3Decode[struct {
				Total int                 `json:"total"`
				Items []catalog.Reference `json:"items"`
			}](t, first.Data)
			if page.Total != 3 || len(page.Items) != 2 {
				t.Fatalf("expected a partial page of a three-restaurant directory, got %+v", page)
			}
			refs := []slice3FinishRef{{ObservationID: first.ID}}
			if tc.explicit {
				refs[0] = slice3Select(first, catalog.Reference{RestaurantID: "r2"})
			}
			if tc.allPages {
				var cursor string
				if err := f.service.runtimeDB.QueryRowContext(t.Context(), `SELECT next_cursor FROM v2_catalog_observation WHERE id=?`, first.ID).Scan(&cursor); err != nil {
					t.Fatal(err)
				}
				last := run.tool("search_restaurants", slice3Encode(t, map[string]any{"purpose": "discover", "limit": 2, "cursor": cursor}))
				requireSlice3Receipt(t, "last page", last, "ok", "")
				refs = append(refs, slice3FinishRef{ObservationID: last.ID})
			}
			result := run.finish("search", "zh-CN", refs...)
			var ids []string
			for _, item := range result.Items {
				if item.FoodID != "" || item.VariantID != "" {
					t.Fatalf("directory unexpectedly contains a dish: %+v", item)
				}
				ids = append(ids, item.RestaurantID)
			}
			if result.Kind != "search" || !slices.Equal(ids, tc.want) {
				t.Fatalf("published %s IDs %v, want search IDs %v", result.Kind, ids, tc.want)
			}
		})
	}
}

func TestPhase3ChatDirectoryRejectsMixedScope(t *testing.T) {
	f := newSlice3Fixture(t)
	run := f.start(t, f.conversation(t), "mixed-scope", "学校目前有什么餐厅？")
	run.rawCatalog = true
	all := run.tool("search_restaurants", phase3DirectoryFirstPage)
	requireSlice3Receipt(t, "directory page", all, "ok", "")
	filtered := run.tool("search_restaurants", `{"purpose":"discover","restaurant_ids":["r2"]}`)
	requireSlice3Receipt(t, "filtered result", filtered, "ok", "")
	proposal := slice3Encode(t, map[string]any{"kind": "search", "locale": "zh-CN", "refs": []slice3FinishRef{
		{ObservationID: all.ID}, {ObservationID: filtered.ID},
	}})
	requireSlice3Receipt(t, "mixed scopes", run.tool("finish", proposal), "not_executed", "invalid_observation")
	run.assertNoPublication()
	result := run.finish("search", "zh-CN", slice3FinishRef{ObservationID: filtered.ID})
	if len(result.Items) != 1 || result.Items[0].RestaurantID != "r2" {
		t.Fatalf("filtered Observation lost its exact scope: %+v", result.Items)
	}
}
