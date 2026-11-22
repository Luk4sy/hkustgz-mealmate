package httpserver

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/agent"
	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/conversation"
	"trpc.group/trpc-go/trpc-agent-go/model/openai"
)

func TestMenuToolChat(t *testing.T) {
	const spoken = "中午想来碗面，手头就十五块"
	const exact = `{"meal":"lunch","keyword":"面","max_budget_yuan":"15"}`
	for _, tt := range []struct {
		name, text, kind string
		args             []string
	}{
		{"rule", "午饭15元以内吃面", "recommendation", []string{"{}"}},
		{"spoken", spoken, "recommendation", []string{exact}},
		{"repeat", spoken, "recommendation", []string{exact, exact}},
		{"widen on repeat", spoken, "clarification", []string{exact, strings.Replace(exact, "15", "16", 1)}},
		{"malformed after valid search", spoken, "failed", []string{exact, `{"max_budget_yuan":15}`}},
		{"skip tool", spoken, "failed", nil},
		{"omit exclusion", spoken + "，别放花生", "clarification", []string{exact}},
		{"unverified ingredient", spoken + "，别放花生", "no_results", []string{strings.TrimSuffix(exact, "}") + `,"exclusions":["别放花生"]}`}},
		{"future", "明天中午想来碗面", "clarification", nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			db := seedAccountsDB(t, filepath.Join(t.TempDir(), "test.db"))
			_, err := db.Exec(`INSERT INTO user_profile VALUES('a','清淡','无忌口','today');
INSERT INTO restaurant(id,code,name,hours_json) VALUES('r','r','食堂','[{"weekdays":[1,2,3,4,5,6,7],"start_minute":690,"end_minute":810,"parse_status":"parsed"}]');
INSERT INTO food(id,code,name,restaurant_id,variants_json,source_csv_row,workbook_sha256,review_hold) VALUES
('f','f','青菜面','r','[{"variant_id":"v","price_yuan":15,"active":true}]',1,lower(hex(zeroblob(32))),0),
('g','g','肉丝面','r','[{"variant_id":"over","price_yuan":15.01,"active":true}]',2,lower(hex(zeroblob(32))),0),
('h','h','豆角面','r','[{"variant_id":"unknown","price_yuan":null,"active":true}]',3,lower(hex(zeroblob(32))),0),
('i','i','炒饭','r','[{"variant_id":"rice","price_yuan":5,"active":true}]',4,lower(hex(zeroblob(32))),0)`)
			if err != nil {
				t.Fatal(err)
			}
			var calls atomic.Int32
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					Messages []struct{ Role, Content string }
					Tools    []struct {
						Function struct {
							Name       string
							Parameters struct {
								Properties map[string]struct{ Type string }
							}
						}
					}
				}
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Error(err)
					w.WriteHeader(400)
					return
				}
				n := int(calls.Add(1))
				if n == 1 && (len(req.Tools) != 1 || req.Tools[0].Function.Name != "search_menu" || !strings.Contains(req.Messages[len(req.Messages)-1].Content, tt.text)) {
					t.Error("expected original request and menu tool")
				}
				if n == 1 && len(req.Tools) == 1 {
					properties := req.Tools[0].Function.Parameters.Properties
					for field, typ := range map[string]string{"meal": "string", "keyword": "string", "max_budget_yuan": "string", "exclusions": "array"} {
						if properties[field].Type != typ {
							t.Errorf("tool schema for %s: want %s, got %s", field, typ, properties[field].Type)
						}
					}
				}
				if n > 1 {
					msg := req.Messages[len(req.Messages)-1]
					var opts []struct {
						ID    string  `json:"variant_id"`
						Price float64 `json:"price_yuan"`
					}
					if msg.Role != "tool" || json.Unmarshal([]byte(msg.Content), &opts) != nil || len(opts) != 1 || opts[0].ID != "v" || opts[0].Price != 15 {
						t.Errorf("unexpected candidates %s", msg.Content)
					}
				}
				w.Header().Set("Content-Type", "application/json")
				if n <= len(tt.args) {
					arg, _ := json.Marshal(tt.args[n-1])
					_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":"q","type":"function","function":{"name":"search_menu","arguments":` + string(arg) + `}}]}}]}`))
					return
				}
				_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"{\"variant_ids\":[\"v\"]}"}}]}`))
			}))
			defer provider.Close()
			m := openai.New("test", openai.WithAPIKey("test"), openai.WithBaseURL(provider.URL))
			h := NewHandlerWithRunner(db, agent.NewModelMenu(db, m))
			defer h.Close()
			request, login := testClient(t, h)
			token := login("a")
			var conv struct {
				ID string `json:"conversation_id"`
			}
			if err := json.Unmarshal(request("POST", "conversations", token, "").Body.Bytes(), &conv); err != nil || conv.ID == "" {
				t.Fatal(conv, err)
			}
			path := "conversations/" + conv.ID
			body, _ := json.Marshal(map[string]string{"client_message_id": "one", "text": tt.text})
			w := request("POST", path+"/messages", token, string(body))
			if w.Code != 200 || !strings.Contains(w.Body.String(), "event: done") {
				t.Fatal(w.Code, w.Body)
			}
			var saved, replay conversation.Turn
			if err := json.Unmarshal(request("GET", path+"/requests/one", token, "").Body.Bytes(), &saved); err != nil {
				t.Fatal(err)
			}
			doneCalls := calls.Load()
			if err := json.Unmarshal(request("POST", path+"/messages", token, string(body)).Body.Bytes(), &replay); err != nil || !reflect.DeepEqual(saved, replay) || calls.Load() != doneCalls {
				t.Fatal("replay differs", err)
			}
			var history conversation.HistoryPage
			if err := json.Unmarshal(request("GET", path+"/messages", token, "").Body.Bytes(), &history); err != nil || len(history.Items) != 2 {
				t.Fatal("history", err)
			}
			var assistant conversation.Message
			for _, msg := range history.Items {
				if msg.Role == "assistant" {
					assistant = msg
				}
			}
			if string(assistant.Result) != string(saved.Result) || string(assistant.Error) != string(saved.Error) {
				t.Fatal("history differs from saved turn")
			}
			if tt.kind == "failed" {
				if saved.Status != "failed" || !strings.Contains(string(saved.Error), "agent_unavailable") || !strings.Contains(w.Body.String(), "event: error") {
					t.Fatal(saved.Status, string(saved.Error))
				}
				return
			}
			var out struct {
				Kind, Text string
				Cards      []struct {
					ID string `json:"variant_id"`
				}
			}
			if err := json.Unmarshal(saved.Result, &out); err != nil || saved.Status != "completed" || out.Kind != tt.kind || !strings.Contains(w.Body.String(), "event: result\ndata: "+string(saved.Result)) {
				t.Fatal("unexpected result", string(saved.Result), err)
			}
			if tt.kind == "recommendation" {
				if len(out.Cards) != 1 || out.Cards[0].ID != "v" || int(doneCalls) != len(tt.args)+1 {
					t.Fatal(out, doneCalls)
				}
			} else if len(out.Cards) != 0 || (tt.kind == "no_results" && !strings.Contains(out.Text, "花生")) || (tt.name == "future" && doneCalls != 0) {
				t.Fatal(out, doneCalls)
			}
		})
	}
}
