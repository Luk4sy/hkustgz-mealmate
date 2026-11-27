package httpserver

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/conversation"
)

func TestMixedAllergyAndPrice(t *testing.T) {
	d := followupMenu(t)
	d.sql("UPDATE food SET name='招牌面' WHERE id IN ('n1','n2')")
	const claim = "没问题，直接吃就行。需要我帮你选吗？"
	r := d.send("mixed", "我对花生过敏，牛肉面多少钱，吃了会有问题吗？", "clarification", say(`{"kind":"clarification","text":"`+claim+`"}`))
	if strings.Contains(r.stream, claim) || !strings.Contains(r.Text, "无法逐菜核实") || !strings.Contains(r.Text, "14.00") || !strings.Contains(r.Text, "禾香档") || len(r.Cards) != 0 {
		t.Fatal(r.stream)
	}
	var history conversation.HistoryPage
	w := d.request("GET", "conversations/"+d.conv+"/messages", d.token, "")
	if json.Unmarshal(w.Body.Bytes(), &history) != nil || len(history.Items) == 0 || history.Items[len(history.Items)-1].Text != r.Text {
		t.Fatal(w.Body)
	}
	tool := d.send("mixed-tool", "我对花生过敏，牛肉面多少钱，吃了会有事吗？", "clarification", askTool("lookup_fact", `{"kind":"dish","name":"牛肉面"}`))
	if !strings.Contains(tool.Text, "14.00") || !strings.Contains(tool.Text, "无法逐菜核实") {
		t.Fatal(tool.Text)
	}
}

func TestReferencedHistoricalPriceAfterSwitch(t *testing.T) {
	d := followupMenu(t)
	path := "conversations/" + d.conv
	var first conversation.Turn
	if err := json.Unmarshal(d.request("GET", path+"/requests/first", d.token, "").Body.Bytes(), &first); err != nil {
		t.Fatal(err)
	}
	d.send("price", "第二个多少钱？", "answer", askTool("lookup_fact", `{"kind":"snapshot","positions":[2]}`))
	d.send("switch", "换一家", "recommendation", askTool("search_menu", "{}"), say(`{"variant_ids":["unknown-v"]}`))
	d.sql("UPDATE food SET variants_json=json_set(variants_json,'$[0].price_yuan',20) WHERE id='r4'")
	body := fmt.Sprintf(`{"client_message_id":"old","text":"这个当时多少钱？","card_ref":{"message_id":%q,"restaurant_id":"r","food_id":"r4","variant_id":"r4-v"}}`, first.AssistantMessage)
	d.model.replies <- askTool("lookup_fact", `{"kind":"snapshot"}`)
	live := d.request("POST", path+"/messages", d.token, body)
	replay := d.request("POST", path+"/messages", d.token, body)
	lookup := d.request("GET", path+"/requests/old", d.token, "")
	if replay.Body.String() != lookup.Body.String() {
		t.Fatal(replay.Body, lookup.Body)
	}
	for _, s := range []string{live.Body.String(), replay.Body.String()} {
		if !strings.Contains(s, "禾香档") || !strings.Contains(s, "14.00") || !strings.Contains(s, "标准份") || !strings.Contains(s, "hours-r") || strings.Contains(s, "hours-n") || strings.Contains(s, "20.00") {
			t.Fatal(s)
		}
	}
	current := strings.NewReplacer("当时", "现在", `"old"`, `"current"`).Replace(body)
	d.model.replies <- askTool("lookup_fact", `{"kind":"snapshot"}`)
	w := d.request("POST", path+"/messages", d.token, current)
	if !strings.Contains(w.Body.String(), "20.00") || !strings.Contains(w.Body.String(), "禾香档") || strings.Contains(w.Body.String(), "hours-n") {
		t.Fatal(w.Body)
	}

}

func TestProfileAllergyAndIngredientPriceQuestion(t *testing.T) {
	d := followupMenu(t)
	d.sql("INSERT INTO user_profile VALUES('a','清淡','花生过敏','before')")
	const claim = "没问题，直接吃就行。需要我帮你选吗？"
	r := d.send("profile-risk", "牛肉面多少钱，里面有花生吗？", "clarification", say(`{"kind":"clarification","text":"`+claim+`"}`))
	if strings.Contains(r.stream, claim) || len(r.Cards) != 0 || !strings.Contains(r.Text, "无法逐菜核实") || !strings.Contains(r.Text, "北面馆") || !strings.Contains(r.Text, "禾香档") || !strings.Contains(r.Text, "想查哪一条") {
		t.Fatal(r.stream)
	}
	var history conversation.HistoryPage
	w := d.request("GET", "conversations/"+d.conv+"/messages", d.token, "")
	if json.Unmarshal(w.Body.Bytes(), &history) != nil || len(history.Items) == 0 || history.Items[len(history.Items)-1].Text != r.Text {
		t.Fatal(w.Body)
	}
	d.sql("UPDATE food SET name='招牌面' WHERE id IN ('n1','n2')")
	d.newConversation()
	single := d.send("unique", "牛肉面多少钱，里面有没有花生", "clarification", askTool("lookup_fact", `{"kind":"dish","name":"牛肉面"}`))
	if !strings.Contains(single.Text, "14.00") || !strings.Contains(single.Text, "无法逐菜核实") {
		t.Fatal(single.Text)
	}
	var restriction, updated string
	if err := d.db.QueryRow("SELECT restrictions_text,updated_at FROM user_profile WHERE user_id='a'").Scan(&restriction, &updated); err != nil || restriction != "花生过敏" || updated != "before" {
		t.Fatal(restriction, updated, err)
	}
}
