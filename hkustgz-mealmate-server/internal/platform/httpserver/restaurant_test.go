package httpserver

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestRestaurantMenuFacts(t *testing.T) {
	d := newDialogueRunWithClock(t, func() time.Time { return time.Date(2026, 11, 24, 4, 0, 0, 0, time.UTC) })
	d.seedMenu()
	d.sql("UPDATE restaurant SET name='兰州拉面' WHERE id='n'")
	d.sql("UPDATE restaurant SET closed_weekdays_json='[2]' WHERE id='r'")
	d.sql("UPDATE food SET name='番茄面' WHERE id='r1'")
	d.sql("UPDATE food SET category='面食' WHERE restaurant_id='n'")
	d.sql("INSERT INTO restaurant(id,code,name) VALUES('e','e','空档口')")
	for i := 0; i < 40; i++ {
		d.sql("INSERT INTO food(id,code,restaurant_id,name,variants_json,source_csv_row,workbook_sha256,review_hold) SELECT ?,?,restaurant_id,?,json_set(variants_json,'$[0].variant_id',?),?,workbook_sha256,0 FROM food WHERE id='n1'", fmt.Sprint("extra", i), fmt.Sprint("extra", i), fmt.Sprint("测试菜", i), fmt.Sprintf("extra%d-v", i), i+100)
	}
	full := d.request("GET", "restaurants/n/menu", "", "")
	var menuBody struct {
		Items []struct {
			ID         string `json:"food_id"`
			Restaurant string `json:"restaurant_id"`
		}
	}
	if full.Code != 200 || json.Unmarshal(full.Body.Bytes(), &menuBody) != nil || len(menuBody.Items) != 44 {
		t.Fatalf("full menu: %d %s", full.Code, full.Body)
	}
	for _, i := range menuBody.Items {
		if i.Restaurant != "n" {
			t.Fatal(i)
		}
	}
	if r := d.request("GET", "restaurants/e/menu", "", ""); r.Code != 200 || !strings.Contains(r.Body.String(), `"items":[]`) {
		t.Fatal(r.Body)
	}
	if r := d.request("GET", "restaurants/missing/menu", "", ""); r.Code != 404 {
		t.Fatal(r.Code)
	}
	all := d.send("near", "学校附近有啥餐厅？", "answer", askTool("lookup_fact", `{"kind":"restaurants"}`))
	for _, s := range []string{"兰州拉面", "空档口", "unknown", "closed"} {
		if !strings.Contains(all.stream, s) {
			t.Fatal(s, all.stream)
		}
	}
	opened := d.send("now", "现在还有哪些餐厅营业？", "answer", askTool("lookup_fact", `{"kind":"restaurants"}`))
	if strings.Contains(opened.stream, "禾香档") || strings.Contains(opened.stream, "空档口") || !strings.Contains(opened.stream, "兰州拉面") || !strings.Contains(opened.Text, "13:45") {
		t.Fatal(opened.stream)
	}
	overview := d.send("menu", "我想看看兰州拉面有什么菜品", "answer", askTool("lookup_fact", `{"kind":"restaurant_menu","name":"兰州拉面"}`))
	if !strings.Contains(overview.stream, "面食") || !strings.Contains(overview.stream, "兰州拉面") {
		t.Fatal(overview.stream)
	}
	var saved struct {
		Result struct {
			Restaurants []struct {
				ID      string `json:"restaurant_id"`
				Preview []struct {
					Food string `json:"food_id"`
				} `json:"preview"`
			} `json:"restaurant_cards"`
		} `json:"result"`
	}
	stored := d.request("GET", "conversations/"+d.conv+"/requests/menu", d.token, "")
	if err := json.Unmarshal(stored.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	if cards := saved.Result.Restaurants; len(cards) != 1 || cards[0].ID != "n" || len(cards[0].Preview) != 3 {
		t.Fatalf("stored preview: %s", stored.Body)
	}
	d.sql("UPDATE restaurant SET name='兰州拉面' WHERE id='r'")
	ambiguous := d.send("ambiguous", "兰州拉面有什么菜？", "clarification", askTool("lookup_fact", `{"kind":"restaurant_menu","name":"兰州拉面"}`))
	if !strings.Contains(ambiguous.stream, "一楼东侧") || !strings.Contains(ambiguous.stream, "学生活动中心二层") {
		t.Fatal(ambiguous.stream)
	}
	var turn struct {
		Assistant string `json:"assistant_message_id"`
	}
	if err := json.Unmarshal(d.request("GET", "conversations/"+d.conv+"/requests/menu", d.token, "").Body.Bytes(), &turn); err != nil {
		t.Fatal(err)
	}
	ref := fmt.Sprintf(`{"client_message_id":"click","text":"这个多少钱？","card_ref":{"message_id":%q,"restaurant_id":"n","food_id":"n1"}}`, turn.Assistant)
	path := "conversations/" + d.conv + "/messages"
	for _, bad := range []string{strings.Replace(ref, `"food_id":"n1"`, `"food_id":"r1"`, 1), strings.Replace(ref, `"food_id":"n1"`, `"food_id":"n1","variant_id":"r1-v"`, 1)} {
		if r := d.request("POST", path, d.token, bad); r.Code != 400 {
			t.Fatal(r.Body)
		}
	}
	d.model.replies <- askTool("lookup_fact", `{"kind":"dish"}`)
	success := d.request("POST", path, d.token, ref)
	if !strings.Contains(success.Body.String(), "15.00") || !strings.Contains(success.Body.String(), "番茄面") {
		t.Fatal(success.Body)
	}
	if replay := d.request("POST", path, d.token, ref); replay.Code != 200 || !strings.Contains(replay.Body.String(), `"status":"completed"`) {
		t.Fatal(replay.Body)
	}
	if conflict := d.request("POST", path, d.token, strings.Replace(ref, "n1", "n2", 1)); conflict.Code != 409 {
		t.Fatal(conflict.Code)
	}
	if cross := d.request("POST", path, d.login("b"), ref); cross.Code != 404 {
		t.Fatal(cross.Code)
	}
	d.newConversation()
	if cross := d.request("POST", "conversations/"+d.conv+"/messages", d.token, ref); cross.Code != 404 {
		t.Fatal(cross.Body)
	}
}

func TestRestaurantAdviceUsesMenuEvidence(t *testing.T) {
	d := newDialogueRunWithClock(t, func() time.Time { return time.Date(2026, 11, 24, 4, 0, 0, 0, time.UTC) })
	d.seedMenu()
	d.sql("INSERT INTO user_profile VALUES('a','爱吃番茄','无忌口','today')")
	d.sql("INSERT INTO food_feedback(user_id,food_id,value,updated_at) VALUES('a','n1','liked','now')")
	a := d.send("popular", "北面馆哪道最受欢迎？", "answer", askTool("lookup_fact", `{"kind":"restaurant_menu","name":"北面馆"}`))
	if !strings.Contains(a.Text, "销量") || !strings.Contains(a.Text, "番茄面") {
		t.Fatal(a.Text)
	}
	d.sql("UPDATE food SET name='扬州炒饭' WHERE id='r1'")
	b := d.send("pack", "禾香档有哪些适合打包？", "answer", askTool("lookup_fact", `{"kind":"restaurant_menu","name":"禾香档"}`))
	if !strings.Contains(b.Text, "餐盒") || !strings.Contains(b.Text, "炒饭") {
		t.Fatal(b.Text)
	}
}

func TestRestaurantListScope(t *testing.T) {
	d := newDialogueRunWithClock(t, func() time.Time { return time.Date(2026, 11, 24, 4, 0, 0, 0, time.UTC) })
	d.seedMenu()
	for i := 0; i < 3; i++ {
		d.sql("INSERT INTO restaurant(id,code,name,hours_json) SELECT ?,?,?,hours_json FROM restaurant WHERE id='n'", fmt.Sprint(i), fmt.Sprint(i), fmt.Sprint("午餐店", i))
	}
	d.sql("INSERT INTO restaurant(id,code,name,hours_json) VALUES('evening','evening','晚餐店','[{\"weekdays\":[2],\"start_minute\":990,\"end_minute\":1200,\"parse_status\":\"parsed\"}]')")
	d.send("open", "现在有哪些餐厅营业？", "answer", askTool("lookup_fact", `{"kind":"restaurants","scope":"open_now"}`), say(`{"use_facts":true}`))
	c := d.send("count", "就这三家吗？", "answer", askTool("lookup_fact", `{"kind":"restaurants"}`), say(`{"use_facts":true}`))
	if !strings.Contains(c.Text, "5 家") || strings.Contains(c.Text, "晚餐店") {
		t.Fatal(c.Text)
	}
	direct := d.send("count-direct", "就这三家吗？", "answer", say("是的，只有三家。"))
	if !strings.Contains(direct.Text, "5 家") {
		t.Fatal(direct.Text)
	}
	h := d.send("remaining", "其他餐厅啥时候开门？", "answer", askTool("lookup_fact", `{"kind":"hours","scope":"other_hours"}`), say(`{"use_facts":true}`))
	if !strings.Contains(h.Text, "晚餐店") || !strings.Contains(h.Text, "16:30") {
		t.Fatal(h.Text)
	}
	d.newConversation()
	d.send("isolated", "就这三家吗？", "clarification", askTool("lookup_fact", `{"kind":"restaurants","scope":"previous_matches"}`))
	combined := d.send("verify-twice", "现在有哪些餐厅营业？都列出来", "answer",
		askTool("lookup_fact", `{"kind":"restaurants","scope":"open_now"}`),
		askTool("lookup_fact", `{"kind":"restaurants","scope":"previous_matches"}`),
		say(`{"use_facts":true}`))
	if !strings.Contains(combined.Text, "这次列出 5 家") {
		t.Fatal(combined.Text)
	}
}

func TestRestaurantListCompleteness(t *testing.T) {
	d := newDialogueRunWithClock(t, func() time.Time { return time.Date(2026, 11, 24, 4, 0, 0, 0, time.UTC) })
	d.seedMenu()
	d.sql("INSERT INTO restaurant(id,code,name,hours_json) SELECT 'x','x','第三家',hours_json FROM restaurant WHERE id='n'")
	d.sql("INSERT INTO restaurant(id,code,name) VALUES('z','z','未录时间店')")
	d.send("open", "现在有哪些餐厅营业？", "answer", askTool("lookup_fact", `{"kind":"restaurants","scope":"open_now"}`), say(`{"use_facts":true}`))
	d.sql("UPDATE restaurant SET active=0 WHERE id='x'")
	r := d.send("follow", "就这三家吗？", "answer", askTool("lookup_fact", `{"kind":"restaurants","scope":"previous_matches"}`), say(`{"use_facts":true}`))
	if !strings.Contains(r.Text, "3 家") || !strings.Contains(r.Text, "未能确认") || !strings.Contains(r.Text, "第三家") {
		t.Fatal(r.Text)
	}
}
