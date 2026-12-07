package httpserver

import (
	"strings"
	"testing"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/conversation"
	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/platform/store"
)

func planningMenu(t *testing.T) *dialogueRun {
	d := newDialogueRunWithClock(t, func() time.Time { return time.Date(2026, 11, 25, 4, 0, 0, 0, time.UTC) })
	d.seedMenu()
	d.sql("INSERT INTO food_feedback(user_id,food_id,value,updated_at) VALUES('a','r4','liked','today')")
	return d
}

func TestMealPlanning(t *testing.T) {
	d := planningMenu(t)
	one := d.send("one", "帮我挑一个", "recommendation", askTool("search_menu", "{}"))
	if len(one.Cards) != 1 || one.Cards[0].ID != "r4-v" {
		t.Fatal(one)
	}
	d.newConversation()
	spread := d.send("mix", "随便推荐", "recommendation", askTool("search_menu", "{}"))
	if len(spread.Cards) != 3 || spread.Cards[0].ID != "r4-v" {
		t.Fatal(spread)
	}
	other := false
	for _, c := range spread.Cards {
		other = other || strings.HasPrefix(c.ID, "n")
	}
	if !other {
		t.Fatal(spread)
	}
	d.newConversation()
	group := d.send("group", "午饭两个人，总共23元，同一家店", "recommendation", askTool("search_menu", `{"meal":"lunch","max_budget_yuan":"23"}`))
	if len(group.Cards) != 2 || !strings.Contains(group.Text, "23.00") {
		t.Fatal(group)
	}
	d.newConversation()
	d.send("tight", "帮我配一顿，总共20元", "no_results", askTool("search_menu", `{"max_budget_yuan":"20"}`))
	d.newConversation()
	alt := d.send("alt", "午饭12元以内吃面", "no_results", askTool("search_menu", "{}"))
	if len(alt.Cards) != 0 || len(alt.Alternatives) != 2 || !strings.Contains(alt.stream, "超出预算 1.00") {
		t.Fatal(alt.stream)
	}
	if s := d.searchState(); s == nil || s.Budget == nil || *s.Budget != 12 {
		t.Fatal(s)
	}
}

func TestResumeMealWithConsent(t *testing.T) {
	d := planningMenu(t)
	d.send("first", "午饭15元以内吃饭", "recommendation", askTool("search_menu", "{}"), say(`{"variant_ids":["r1-v","r2-v","r3-v"]}`))
	d.newConversation()
	offer := d.send("ask", "继续上次那顿", "clarification", askTool("search_menu", "{}"))
	if !strings.Contains(offer.Text, "15") || d.searchState() != nil {
		t.Fatal(offer)
	}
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
	got := d.send("yes", "确认沿用", "recommendation", say("好的，我记住了。"), askTool("search_menu", "{}"), say(`{"variant_ids":["r4-v"]}`))
	if len(got.Cards) != 1 || got.Cards[0].ID != "r4-v" {
		t.Fatal(got)
	}
	d.token = d.login("b")
	d.newConversation()
	absent := d.send("ask", "继续上次那顿", "clarification", askTool("search_menu", "{}"))
	other, err := conversation.ReadMealSearch(t.Context(), d.db, "b", d.conv)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(absent.Text, "15") || other != nil {
		t.Fatal(absent)
	}
}

func TestResumeCannotApplyStaleOffer(t *testing.T) {
	d := planningMenu(t)
	d.send("source", "午饭15元以内吃饭", "recommendation", askTool("search_menu", "{}"), say(`{"variant_ids":["r1-v","r2-v","r3-v"]}`))
	source := d.conv
	d.newConversation()
	d.send("ask", "继续上次那顿", "clarification", askTool("search_menu", "{}"))
	d.sql("UPDATE meal_search SET state_json=json_set(state_json,'$.budget_yuan',12) WHERE conversation_id=?", source)
	changed := d.send("changed", "确认沿用", "clarification", askTool("search_menu", "{}"))
	if !strings.Contains(changed.Text, "12元") || d.searchState() != nil {
		t.Fatal(changed)
	}
	d.send("interrupt", "你好", "answer", say("你好！今天想吃点什么？"))
	d.send("stale", "确认沿用", "clarification", askTool("search_menu", "{}"))
	if d.searchState() != nil {
		t.Fatal("used offer from before intervening turn")
	}
	d.send("ask-again", "继续上次那顿", "clarification", askTool("search_menu", "{}"))
	d.model.replies <- say(`{"kind":"unexpected"}`)
	failed := d.request("POST", "conversations/"+d.conv+"/messages", d.token, `{"client_message_id":"broken","text":"你好"}`)
	if !strings.Contains(failed.Body.String(), "event: error") {
		t.Fatal(failed.Body.String())
	}
	<-d.model.prompts
	afterFailure := d.send("after-error", "确认沿用", "clarification", askTool("search_menu", "{}"))
	if len(afterFailure.Cards) > 0 || d.searchState() != nil {
		t.Fatal(afterFailure)
	}
	d.send("fresh", "继续上次那顿", "clarification", askTool("search_menu", "{}"))
	d.sql("INSERT INTO user_profile VALUES('a','清淡','花生过敏','now')")
	blocked := d.send("restricted", "确认沿用", "no_results", askTool("search_menu", "{}"))
	if len(blocked.Cards) != 0 || !strings.Contains(blocked.Text, "忌口") {
		t.Fatal(blocked)
	}
	s := d.searchState()
	if s == nil || s.Budget == nil || *s.Budget != 12 || len(s.Seen) != 3 {
		t.Fatal(s)
	}
}
