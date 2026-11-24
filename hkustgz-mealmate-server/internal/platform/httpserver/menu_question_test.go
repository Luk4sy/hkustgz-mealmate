package httpserver

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/agent"
	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/conversation"
	"trpc.group/trpc-go/trpc-agent-go/model/openai"
)

func TestCampusMenuConversation(t *testing.T) {
	db := seedAccountsDB(t, filepath.Join(t.TempDir(), "questions.db"))
	_, err := db.Exec(`INSERT INTO restaurant(id,code,name) VALUES ('r','r','北食堂'),('s','s','南食堂');
INSERT INTO food(id,code,restaurant_id,name,variants_json,sources_json,source_csv_row,workbook_sha256,review_hold) VALUES
('f','f','r','红烧牛肉面','[{"variant_id":"fv","name":"小碗","active":true,"price_yuan":12.5},{"variant_id":"fu","name":"大碗","active":true,"price_yuan":null},{"variant_id":"fx","name":"旧规格","active":false,"price_yuan":2}]','[{"source_id":"menu-1","scope":"food"}]',1,lower(hex(zeroblob(32))),0),
('combo','combo','s','招牌牛肉面＋凉菜＋煎蛋＋汽水','[{"variant_id":"cv","active":true,"price_yuan":34}]','[]',3,lower(hex(zeroblob(32))),0),
('g','g','s','招牌拉面','[{"variant_id":"gv","active":true,"price_yuan":0}]','[]',2,lower(hex(zeroblob(32))),0);
UPDATE food SET aliases_json='["牛肉面","便宜套餐（A）","有货招牌面"]' WHERE id='g'`)
	if err != nil {
		t.Fatal(err)
	}
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("a direct question called the model")
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer provider.Close()
	m := openai.New("test", openai.WithBaseURL(provider.URL), openai.WithAPIKey("test"))
	h := NewHandlerWithRunner(db, agent.NewModelMenu(db, m))
	defer h.Close()
	req, login := testClient(t, h)
	token := login("a") // This account has no profile.
	var conv conversation.Summary
	if err := json.Unmarshal(req("POST", "conversations", token, "").Body.Bytes(), &conv); err != nil {
		t.Fatal(err)
	}
	path := "conversations/" + conv.ID
	const state = `{"meal":"lunch","at":"2026-11-24T12:00:00+08:00","keyword":"饭","budget_yuan":15,"seen_food_ids":{"previous":true}}`
	if _, err := db.Exec("INSERT INTO meal_search VALUES(?,?)", conv.ID, state); err != nil {
		t.Fatal(err)
	}

	type reply struct {
		Kind, Text string
		Cards      []any
		Sources    []struct {
			ID string `json:"source_id"`
		}
	}
	sequence := 0
	send := func(t *testing.T, query, kind string) reply {
		t.Helper()
		sequence++
		id := fmt.Sprint(sequence)
		body, _ := json.Marshal(map[string]string{"text": query, "client_message_id": id})
		stream := req("POST", path+"/messages", token, string(body))
		var turn conversation.Turn
		if err := json.Unmarshal(req("GET", path+"/requests/"+id, token, "").Body.Bytes(), &turn); err != nil {
			t.Fatal(err)
		}
		var out reply
		if err := json.Unmarshal(turn.Result, &out); err != nil || out.Kind != kind || len(out.Cards) != 0 || !strings.Contains(stream.Body.String(), "event: done") {
			t.Fatalf("%s: %s", query, turn.Result)
		}
		var replay conversation.Turn
		if err := json.Unmarshal(req("POST", path+"/messages", token, string(body)).Body.Bytes(), &replay); err != nil || string(replay.Result) != string(turn.Result) || replay.RequestID != turn.RequestID {
			t.Fatal("retry changed result")
		}
		var raw string
		if err := db.QueryRow("SELECT state_json FROM meal_search WHERE conversation_id=?", conv.ID).Scan(&raw); err != nil || raw != state {
			t.Fatal("lost previous search", err)
		}
		return out
	}
	for _, tc := range []struct {
		query, kind string
		words       []string
	}{
		{"你好，你能帮我做什么？", "answer", []string{"菜单"}},
		{"学校哪家有牛肉面？", "answer", []string{"北食堂", "红烧牛肉面", "小碗", "12.50 元", "大碗", "价格未记录", "南食堂", "招牌拉面", "0.00 元"}},
		{"请问，学校有没有牛肉面？", "answer", []string{"北食堂", "南食堂"}},
		{"牛肉面在哪里能买到？", "answer", []string{"12.50 元"}},
		{"我想吃点东西", "clarification", []string{"餐"}},
		{"帮我写一篇英语作文", "answer", []string{"校园"}},
		{"哪里有松露煎饼？", "no_results", []string{"菜单", "松露煎饼"}},
		{"学校哪家有牛肉面，别放花生？", "clarification", nil},
		{"学校哪家有15元以内的牛肉面？", "clarification", nil},
		{"推荐一本小说", "answer", []string{"校园"}},
		{"帮我推荐一本关于美食的小说", "answer", []string{"校园"}},
		{"帮我准备明天的面试", "answer", []string{"校园"}},
		{"明天早餐吃面的档口几点营业？", "clarification", []string{"档口", "营业时间"}},
		{"学校哪家有牛肉面还开着？", "clarification", []string{"营业", "菜单"}},
		{"学校哪家有牛肉面还有货吗？", "clarification", []string{"实时库存", "菜单"}},
		{"学校哪家有有货招牌面？", "answer", []string{"招牌拉面", "0.00 元"}},
		{"学校哪家有便宜套餐（A）？", "answer", []string{"招牌拉面", "0.00 元"}},
	} {
		t.Run(tc.query, func(t *testing.T) {
			out := send(t, tc.query, tc.kind)
			for _, v := range tc.words {
				if !strings.Contains(out.Text, v) {
					t.Errorf("missing %q in %q", v, out.Text)
				}
			}
			if tc.query == "学校哪家有牛肉面？" && (strings.Contains(out.Text, "旧规格") || len(out.Sources) != 1 || out.Sources[0].ID != "menu-1") {
				t.Fatal(out)
			}
		})
	}
	t.Run("copy the complete dish name from a previous answer", func(t *testing.T) {
		first := send(t, "学校哪家有牛肉面？", "answer")
		for _, line := range strings.Split(first.Text, "\n") {
			_, dish, ok := strings.Cut(line, " · ")
			if !ok || !strings.Contains(dish, "＋") {
				continue
			}
			name, _, _ := strings.Cut(dish, "（")
			for _, term := range []string{name, strings.ReplaceAll(name, "＋", "+")} {
				out := send(t, "学校哪家有"+term+"？", "answer")
				if !strings.Contains(out.Text, "南食堂 · "+name+"（34.00 元）") {
					t.Fatal(out)
				}
			}
			return
		}
		t.Fatal("no combo in the first answer", first.Text)
	})
	var profiles int
	if err := db.QueryRow("SELECT count(*) FROM user_profile").Scan(&profiles); err != nil || profiles != 0 {
		t.Fatal("public questions wrote a profile", profiles, err)
	}

}
