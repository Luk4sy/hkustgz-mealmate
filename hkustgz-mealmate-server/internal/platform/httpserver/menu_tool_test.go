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
	savedArgs := map[string]string{
		"spoken":         "{}",
		"spoken wrapper": `{"{}":{}}`,
		"spoken zero":    `{"max_budget_yuan":"0"}`,
		"spoken widen":   `{"max_budget_yuan":"50","meal":"dinner"}`,
	}
	const allergy = "中午吃面就行，别超过十五块钱，我对花生过敏"
	for _, tt := range []struct {
		name, text, kind string
		args             []string
	}{
		{"rule", "午饭15元以内吃面", "recommendation", []string{"{}"}},
		{"spoken", spoken, "recommendation", []string{exact}},
		{"spoken wrapper", spoken, "recommendation", []string{exact}},
		{"spoken zero", spoken, "recommendation", []string{exact}},
		{"spoken widen", spoken, "recommendation", []string{exact}},
		{"repeat", spoken, "recommendation", []string{exact, exact}},
		{"widen on repeat", spoken, "clarification", []string{exact, strings.Replace(exact, "15", "16", 1)}},
		{"malformed after valid search", spoken, "failed", []string{exact, `{"max_budget_yuan":15}`}},
		{"skip tool", spoken, "failed", nil},
		{"omit exclusion", spoken + "，别放花生", "clarification", []string{exact}},
		{"unverified ingredient", spoken + "，别放花生", "no_results", []string{strings.TrimSuffix(exact, "}") + `,"exclusions":["别放花生"]}`}},
		{"truncated dish", "中午不吃花生面", "clarification", []string{`{"meal":"lunch","keyword":"面","exclusions":["不吃花生"]}`}},
		{"complete dish", "中午不吃花生面", "no_results", []string{`{"meal":"lunch","exclusions":["不吃花生面"]}`}},
		{"truncated allergy", allergy, "clarification", []string{strings.TrimSuffix(exact, "}") + `,"exclusions":["对花生过敏"]}`}},
		{"complete allergy", allergy, "no_results", []string{strings.TrimSuffix(exact, "}") + `,"exclusions":["我对花生过敏"]}`}},
		{"allergy list with prawn", strings.Replace(allergy, "花生", "花生、对虾", 1), "no_results", []string{strings.TrimSuffix(exact, "}") + `,"exclusions":["我对花生、对虾过敏"]}`}},
		{"negated allergy as exclusion", strings.Replace(allergy, "过敏", "不过敏", 1), "clarification", []string{strings.TrimSuffix(exact, "}") + `,"exclusions":["我对花生不过敏"]}`}},
		{"not considered allergic", "中午想吃面，最多十五块，我对花生不算过敏", "clarification", []string{strings.TrimSuffix(exact, "}") + `,"exclusions":["我对花生不算过敏"]}`}},
		{"unsure whether allergic", "中午想吃面，最多十五块，我不确定自己是否花生过敏", "clarification", []string{strings.TrimSuffix(exact, "}") + `,"exclusions":["我不确定自己是否花生过敏"]}`}},
		{"unsure omitted", "中午想吃面，最多十五块，我不确定自己是否花生过敏", "clarification", []string{exact}},
		{"unsure rewritten", "中午想吃面，最多十五块，我不确定自己是否花生过敏", "clarification", []string{strings.TrimSuffix(exact, "}") + `,"exclusions":["我对花生过敏"]}`}},
		{"future", "明天中午想来碗面", "clarification", []string{`{"meal":"lunch","keyword":"面"}`}},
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
			nextArgs, testBatch := savedArgs[tt.name]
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
				if n == 1 {
					if !strings.Contains(req.Messages[len(req.Messages)-1].Content, tt.text) {
						t.Error("model did not receive the original utterance")
					}
					var search, facts bool
					for _, tool := range req.Tools {
						switch tool.Function.Name {
						case "lookup_fact":
							facts = true
						case "search_menu":
							search = true
							for field, typ := range map[string]string{"meal": "string", "keyword": "string", "max_budget_yuan": "string", "exclusions": "array"} {
								if got := tool.Function.Parameters.Properties[field].Type; got != typ {
									t.Errorf("tool schema for %s: want %s, got %s", field, typ, got)
								}
							}
						}
					}
					if !search || !facts {
						t.Error("both search_menu and lookup_fact must be offered to the dialogue model")
					}
				}
				// The spoken case continues in the same conversation after a price change.
				nextBatch := testBatch && n > 2
				allergyBatch := tt.name == "complete allergy" && n == 2
				if n > 1 && !(nextBatch && n == 3) && !allergyBatch {
					msg := req.Messages[len(req.Messages)-1]
					var opts []struct {
						ID    string  `json:"variant_id"`
						Price float64 `json:"price_yuan"`
					}
					wantID, wantPrice := "v", 15.0
					if nextBatch {
						wantID, wantPrice = "over", 12
					}
					if msg.Role != "tool" || json.Unmarshal([]byte(msg.Content), &opts) != nil || len(opts) != 1 || opts[0].ID != wantID || opts[0].Price != wantPrice {
						t.Errorf("unexpected candidates %s", msg.Content)
					}
				}
				w.Header().Set("Content-Type", "application/json")
				if n <= len(tt.args) || nextBatch && n == 3 || allergyBatch {
					args := nextArgs
					if allergyBatch {
						args = "{}"
					} else if !nextBatch {
						args = tt.args[n-1]
					}
					arg, _ := json.Marshal(args)
					_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":"q","type":"function","function":{"name":"search_menu","arguments":` + string(arg) + `}}]}}]}`))
					return
				}
				if nextBatch {
					_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"{\"variant_ids\":[\"over\"]}"}}]}`))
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
			// Each scripted tool call requires one model response. A further round trip
			// here would give the model a chance to consume candidates after rejection.
			if (tt.kind == "clarification" || tt.kind == "no_results") && int(doneCalls) != len(tt.args) {
				t.Fatalf("unexpected model calls: got %d, want %d", doneCalls, len(tt.args))
			}
			if tt.kind == "clarification" && strings.Contains(tt.text, "过敏") {
				if !strings.Contains(out.Text, "花生") || !strings.Contains(out.Text, "这餐") || !strings.Contains(out.Text, "排除") || !strings.Contains(out.Text, "？") {
					t.Fatalf("expected a question about excluding the mentioned food this meal: %q", out.Text)
				}
			}
			if tt.kind == "no_results" {
				var query struct{ Exclusions []string }
				if err := json.Unmarshal([]byte(tt.args[0]), &query); err != nil || len(query.Exclusions) == 0 {
					t.Fatalf("expected an exclusion in fixture: %s", tt.args[0])
				}
				for _, clause := range query.Exclusions {
					if !strings.Contains(out.Text, clause) {
						t.Fatalf("missing %q in stored result: %s", clause, out.Text)
					}
				}
			}
			if tt.kind == "recommendation" {
				if len(out.Cards) != 1 || out.Cards[0].ID != "v" || int(doneCalls) != len(tt.args)+1 {
					t.Fatal(out, doneCalls)
				}
			} else if len(out.Cards) != 0 {
				t.Fatal(out, doneCalls)
			}
			if testBatch || tt.name == "complete allergy" {
				if _, err := db.Exec(`UPDATE food SET variants_json=json_set(variants_json,'$[0].price_yuan',12) WHERE id='g'`); err != nil {
					t.Fatal(err)
				}
				request("POST", path+"/messages", token, `{"client_message_id":"more","text":"换一批"}`)
				var more conversation.Turn
				w := request("GET", path+"/requests/more", token, "")
				if json.Unmarshal(w.Body.Bytes(), &more) != nil || more.Status != "completed" || json.Unmarshal(more.Result, &out) != nil {
					t.Fatal(w.Body)
				}
				if testBatch && (out.Kind != "recommendation" || len(out.Cards) != 1 || out.Cards[0].ID != "over" || calls.Load() != 4) {
					t.Fatal(w.Body)
				}
				if tt.name == "complete allergy" && (out.Kind != "no_results" || !strings.Contains(out.Text, "我对花生过敏") || len(out.Cards) != 0 || calls.Load() != doneCalls+1) {
					t.Fatal(w.Body)
				}
			}
		})
	}
}
