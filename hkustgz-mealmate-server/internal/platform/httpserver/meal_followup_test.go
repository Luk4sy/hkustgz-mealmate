package httpserver

import (
	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/platform/store"
	"strings"
	"testing"
	"time"
)

func followupMenu(t *testing.T) *dialogueRun {
	d := newDialogueRunWithClock(t, func() time.Time { return time.Date(2026, 11, 25, 4, 0, 0, 0, time.UTC) })
	d.seedMenu()
	d.sql("UPDATE food SET active=0 WHERE id NOT IN ('n1','n2','r4')")
	d.sql("UPDATE food SET name='牛肉面' WHERE id IN ('n1','n2','r4')")
	d.sql(`UPDATE food SET variants_json=json_set(variants_json,'$[0].addons',json('[{"name":"加蛋","price_yuan":2}]')) WHERE id='r4'`)
	d.send("first", "午饭15元以内吃面", "recommendation", askTool("search_menu", "{}"), say(`{"variant_ids":["n2-v","r4-v","n1-v"]}`))
	d.sql("UPDATE food SET active=1,name='新面' WHERE id IN ('r1','n1','unknown')")
	d.sql("UPDATE food SET variants_json=json_set(variants_json,'$[0].price_yuan',12) WHERE id='unknown'")
	return d
}
func TestMealFollowupScope(t *testing.T) {
	d := followupMenu(t)
	q := "第一家在哪？第二个加蛋多少钱？"
	r := d.send("both", q, "answer", askTool("lookup_fact", `{"kind":"snapshot","positions":[1,2]}`))
	for _, s := range []string{"学生活动中心二层", "14.00", "2.00", "16.00", "1.00"} {
		if !strings.Contains(r.Text, s) {
			t.Fatal(r.Text)
		}
	}
	if st := d.searchState(); st == nil || st.Budget == nil || *st.Budget != 15 {
		t.Fatal(st)
	}
	missing := d.send("missing", "第一个加蛋多少钱？", "answer", askTool("lookup_fact", `{"kind":"snapshot","positions":[1]}`))
	if !strings.Contains(missing.Text, "未记录") || strings.Contains(missing.Text, "16.00") {
		t.Fatal(missing.Text)
	}
}
func TestChangeRestaurant(t *testing.T) {
	d := followupMenu(t)
	d.send("price", "第二个多少钱？", "answer", askTool("lookup_fact", `{"kind":"snapshot","positions":[2]}`))
	got := d.send("switch", "换一家", "recommendation", askTool("search_menu", "{}"), say(`{"variant_ids":["unknown-v"]}`))
	if len(got.Cards) != 1 || got.Cards[0].ID != "unknown-v" {
		t.Fatal(got)
	}
	d = followupMenu(t)
	d.send("switch", "换一家", "no_results", askTool("search_menu", "{}"))
}

func TestVenuePriceComparison(t *testing.T) {
	d := followupMenu(t)
	a := d.send("compare", "这两家哪家便宜？", "answer", askTool("lookup_fact", `{"kind":"compare"}`))
	for _, s := range []string{"牛肉面", "标准份", "13.00", "14.00", "1.00"} {
		if !strings.Contains(a.Text, s) {
			t.Fatal(a.Text)
		}
	}
	d.sql("UPDATE food SET name='不同菜' WHERE restaurant_id='r'")
	a = d.send("ranges", "这两家哪家便宜？", "answer", askTool("lookup_fact", `{"kind":"compare"}`))
	if !strings.Contains(a.Text, "价格范围") {
		t.Fatal(a.Text)
	}
}
func TestSwitchWithTighterBudget(t *testing.T) {
	d := followupMenu(t)
	d.send("price", "第二个多少钱？", "answer", askTool("lookup_fact", `{"kind":"snapshot","positions":[2]}`))
	d.send("switch", "这餐最多 10 元，换一家", "no_results", askTool("search_menu", `{}`))
	st := d.searchState()
	if st == nil || st.Budget == nil || *st.Budget != 10 {
		t.Fatal(st)
	}
	d.send("batch", "换一批", "no_results", askTool("search_menu", "{}"))
}

func TestSwitchPrefersFocusedDishAfterRestart(t *testing.T) {
	d := followupMenu(t)
	d.sql("UPDATE food SET active=1, name='牛肉面',variants_json=json_set(variants_json,'$[0].price_yuan',12) WHERE id='expensive'")
	d.send("focus", "第二个多少钱？", "answer", askTool("lookup_fact", `{"kind":"snapshot","positions":[2]}`))
	d.handler.Close()
	if err := d.db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := store.Open(t.Context(), d.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reopened.Close() })
	d.db = reopened
	d.start()
	got := d.send("switch", "换一家", "recommendation", askTool("search_menu", "{}"), say(`{"variant_ids":["expensive-v"]}`))
	if len(got.Cards) != 1 || got.Cards[0].ID != "expensive-v" {
		t.Fatal(got)
	}
}

func TestSwitchThenExcludeIngredient(t *testing.T) {
	d := followupMenu(t)
	d.send("switch", "这餐别放花生，换一家", "no_results", askTool("search_menu", "{}"))
	d.send("after", "换一批", "no_results", askTool("search_menu", "{}"))
	state := d.searchState()
	if state == nil || len(state.Exclusions) != 1 || state.Exclusions[0] != "别放花生" {
		t.Fatal(state)
	}
}
func TestCompareAfterRestaurantList(t *testing.T) {
	d := newDialogueRun(t)
	d.seedMenu()
	d.send("venues", "学校附近有啥餐厅？", "answer", askTool("lookup_fact", `{"kind":"restaurants"}`))
	r := d.send("price", "这两家哪家起价低？", "answer", askTool("lookup_fact", `{"kind":"compare"}`))
	for _, s := range []string{"北面馆", "禾香档", "11.00", "13.00", "便宜 2.00"} {
		if !strings.Contains(r.Text, s) {
			t.Fatal(r.Text)
		}
	}
}

func TestUnresolvedSwitchKeepsNewLimits(t *testing.T) {
	d := followupMenu(t)
	d.send("limit", "这餐最多十元，少油，换一家", "clarification", askTool("search_menu", "{}"))
	d.send("retry", "换一批", "clarification", askTool("search_menu", "{}"))
}

func TestChangeFoodWithinMealAndStartDinner(t *testing.T) {
	d := followupMenu(t)
	d.sql("UPDATE food SET active=1 WHERE id IN ('r2','r3')")
	rice := d.send("change", "算了，吃饭吧", "recommendation", askTool("search_menu", `{"keyword":"饭"}`), say(`{"variant_ids":["r2-v","r3-v"]}`))
	s := d.searchState()
	if len(rice.Cards) != 2 || s == nil || s.Meal != "lunch" || s.Budget == nil || *s.Budget != 15 {
		t.Fatal(s, rice)
	}
	d.send("dinner", "晚饭想吃饭", "no_results", askTool("search_menu", `{"meal":"dinner","keyword":"饭"}`))
	s = d.searchState()
	if s == nil || s.Meal != "dinner" || s.Budget != nil {
		t.Fatal(s)
	}
}

func TestEggPriceUsesImmediatelyReferencedCard(t *testing.T) {
	d := followupMenu(t)
	r := d.send("same", "第二家在哪，加蛋多少钱？", "answer", askTool("lookup_fact", `{"kind":"snapshot","positions":[2]}`))
	if !strings.Contains(r.Text, "禾香档") || !strings.Contains(r.Text, "16.00") || strings.Count(r.stream, "event: text_delta") != 2 {
		t.Fatal(r.Text)
	}
}

func TestAmbiguousVenueComparisonKeepsMeal(t *testing.T) {
	d := followupMenu(t)
	// Ambiguous direct comparison questions can also prompt a model clarification.
	d.send("ask-venues", "这两家哪家便宜？", "clarification", say(`{"kind":"clarification","text":"你想比较哪两家店？"}`))
	var n int
	if err := d.db.QueryRow("SELECT count(*) FROM pending_meal WHERE conversation_id=?", d.conv).Scan(&n); err != nil || n != 0 {
		t.Fatal("comparison became a meal condition", n, err)
	}
}
