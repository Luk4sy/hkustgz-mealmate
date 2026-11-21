package agent

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/conversation"
)

func TestSecondCardLocation(t *testing.T) {
	db := foodDB(t)
	if _, err := db.Exec("INSERT INTO conversation VALUES('old','a','now','now'),('new','a','now','now'),('other','b','now','now')"); err != nil {
		t.Fatal(err)
	}
	save := func(conv, client, result string) {
		t.Helper()
		turn, _, err := conversation.Accept(t.Context(), db, "a", conv, client, "测试")
		if err != nil {
			t.Fatal(err)
		}
		if err := conversation.Complete(t.Context(), db, turn.RequestID, json.RawMessage(result)); err != nil {
			t.Fatal(err)
		}
	}
	save("old", "initial", `{"kind":"recommendation","text":"两道菜","cards":[{"food_name":"甲菜","restaurant_name":"甲店","location":"甲楼"},{"food_name":"乙菜","restaurant_name":"乙店","location":"乙楼二层"}]}`)
	save("old", "intervening", `{"kind":"answer","text":"好的","cards":[]}`)

	ask := func(t *testing.T, owner, conv, kind string, want ...string) {
		t.Helper()
		var streamed strings.Builder
		raw, err := NewLocalMenu(db)(t.Context(), Request{UserID: owner, ConversationID: conv, Text: "第二个在哪？", Emit: func(u Update) {
			if u.Name == TextDelta {
				streamed.WriteString(u.Text)
			}
		}})
		var a answer
		if err != nil || json.Unmarshal(raw, &a) != nil || a.Kind != kind || a.Text != streamed.String() || len(a.Cards) != 0 {
			t.Fatalf("kind=%s raw=%s stream=%s err=%v", kind, raw, streamed.String(), err)
		}
		for _, w := range want {
			if !strings.Contains(a.Text, w) {
				t.Fatalf("expected %q in %q", w, a.Text)
			}
		}
		if kind == "clarification" && strings.Contains(a.Text, "乙楼") {
			t.Fatal("leaked location", a.Text)
		}
	}
	t.Run("display order survives intervening answer", func(t *testing.T) { ask(t, "a", "old", "answer", "乙菜", "乙店", "乙楼二层") })
	t.Run("new conversation", func(t *testing.T) { ask(t, "a", "new", "clarification", "推荐") })
	t.Run("another owner cannot read original conversation", func(t *testing.T) { ask(t, "b", "old", "clarification", "推荐") })
	save("old", "one", `{"kind":"recommendation","text":"只有一份","cards":[{"food_name":"甲菜","restaurant_name":"甲店"}]}`)
	t.Run("latest recommendation has only one card", func(t *testing.T) { ask(t, "a", "old", "clarification", "第二") })
	save("old", "unknown", `{"kind":"recommendation","text":"两份","cards":[{},{"food_name":"丙菜","restaurant_name":"丙店","location":null}]}`)
	t.Run("unknown location", func(t *testing.T) { ask(t, "a", "old", "answer", "丙店", "位置") })
}
