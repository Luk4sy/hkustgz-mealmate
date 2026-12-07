package runs

import (
	"fmt"
	"strings"
	"testing"
)

func TestFinishDetailExplainsNonFixedPrice(t *testing.T) {
	for _, tc := range []struct {
		name, variant, locale, evidence, limitation string
	}{
		{"starting", "v2-start", "zh-CN", "8 元起", "无法确认实际售价"},
		{"reference", "v2", "en", "8 yuan (reference price)", "actual selling price is unverified"},
		{"unknown", "v2-unknown", "zh-CN", "价格", "未收录"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newCatalogFixture(t).newRun(t, "student")
			ref := fmt.Sprintf(`{"restaurant_id":"r2","food_id":"f2","variant_id":%q}`, tc.variant)
			observed := r.call(t, "get_dish_details", fmt.Sprintf(`{"ref":%s,"as_of":"current","variants":"original"}`, ref))
			expectStatus(t, observed, "ok", "")
			finished := r.call(t, "finish", fmt.Sprintf(`{"kind":"detail","locale":%q,"refs":[{"obs_id":%q,"entity_ref":%s}]}`,
				tc.locale, observed.ID, ref))
			requireSuccessfulFinish(t, r, finished, "detail")
			snapshot, err := r.fixture.manager.Snapshot(t.Context(), r.worker.owner, r.worker.id)
			if err != nil || !strings.Contains(snapshot.Text, tc.evidence) || !strings.Contains(snapshot.Text, tc.limitation) {
				t.Fatalf("fixed selling price reading must explain the actual Catalog evidence: %q (%v)", snapshot.Text, err)
			}
		})
	}
}

func TestFinishRestaurantHoursDisclosesCatalogSchedule(t *testing.T) {
	r := newCatalogFixture(t).newRun(t, "student")
	observed := r.call(t, "search_restaurants", `{"purpose":"discover","restaurant_ids":["r1"],
	 "filter":{"at":"2026-11-30T12:30:00+08:00"}}`)
	expectStatus(t, observed, "ok", "")
	finished := r.call(t, "finish", fmt.Sprintf(`{"kind":"search","locale":"zh-CN","refs":[{"obs_id":%q,
	 "entity_ref":{"restaurant_id":"r1"}}]}`, observed.ID))
	requireSuccessfulFinish(t, r, finished, "search")
	snapshot, err := r.fixture.manager.Snapshot(t.Context(), r.worker.owner, r.worker.id)
	if err != nil || snapshot.Recommendation == nil || len(snapshot.Recommendation.Items) != 1 ||
		snapshot.Recommendation.Items[0].HoursState == nil || *snapshot.Recommendation.Items[0].HoursState != "open" {
		t.Fatalf("fixture did not verify a recorded opening interval: %+v (%v)", snapshot, err)
	}
	if !strings.Contains(snapshot.Text, "收录的营业时段") || !strings.Contains(snapshot.Text, "无法确认店家实时") {
		t.Fatalf("confirmed schedule was presented without the real-time limitation: %q", snapshot.Text)
	}
}

func TestFinishMenuDishDetailDisclosesRequestedSchedule(t *testing.T) {
	r := newCatalogFixture(t).newRun(t, "student")
	observed := r.call(t, "get_restaurant_menu", `{"restaurant_id":"r1","at":"2026-11-30T12:30:00+08:00"}`)
	expectStatus(t, observed, "ok", "")
	finished := r.call(t, "finish", fmt.Sprintf(`{"kind":"detail","locale":"zh-CN","refs":[{"obs_id":%q,
	  "entity_ref":{"restaurant_id":"r1","food_id":"f1","variant_id":"v1"}}]}`, observed.ID))
	requireSuccessfulFinish(t, r, finished, "detail")
	snapshot, err := r.fixture.manager.Snapshot(t.Context(), r.worker.owner, r.worker.id)
	if err != nil || snapshot.Recommendation == nil || len(snapshot.Recommendation.Items) != 1 ||
		snapshot.Recommendation.Items[0].FoodID != "f1" {
		t.Fatalf("fixture did not finish the dish selected from a schedule-bound menu: %+v (%v)", snapshot, err)
	}
	if !strings.Contains(snapshot.Text, "无法确认店家实时") {
		t.Fatalf("the selected dish hid the restaurant schedule limitation: %q", snapshot.Text)
	}
}
