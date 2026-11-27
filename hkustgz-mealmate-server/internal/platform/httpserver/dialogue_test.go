package httpserver

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/agent"
	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/conversation"
	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/platform/store"
	"trpc.group/trpc-go/trpc-agent-go/model"
)

// Only the LLM is scripted. Authentication, the agent loop, tools, SSE and
// persisted state all run through the normal HTTP handler.
type dialogueScript func(context.Context, *model.Request) (model.Message, error)

type dialogueModel struct {
	replies chan model.Message
	scripts chan dialogueScript
	prompts chan string
}

func (m *dialogueModel) Info() model.Info { return model.Info{Name: "scripted-dialogue"} }

func (m *dialogueModel) GenerateContent(ctx context.Context, req *model.Request) (<-chan *model.Response, error) {
	var prompt strings.Builder
	for _, msg := range req.Messages {
		prompt.WriteString(msg.Content)
		prompt.WriteByte('\n')
	}
	m.prompts <- prompt.String()
	var msg model.Message
	select {
	case msg = <-m.replies:
	case next := <-m.scripts:
		reply, err := next(ctx, req)
		if err != nil {
			return nil, err
		}
		msg = reply
	default:
		return nil, errors.New("model called after end of scripted turn")
	}
	reason := "stop"
	if len(msg.ToolCalls) > 0 {
		reason = "tool_calls"
	}
	out := make(chan *model.Response, 1)
	out <- &model.Response{Object: model.ObjectTypeChatCompletion, Done: true, Choices: []model.Choice{{Message: msg, FinishReason: &reason}}}
	close(out)
	return out, nil
}

func say(content string) model.Message { return model.NewAssistantMessage(content) }

func askTool(name, args string) model.Message {
	msg := say("")
	msg.ToolCalls = []model.ToolCall{{ID: "lookup", Type: "function", Function: model.FunctionDefinitionParam{Name: name, Arguments: []byte(args)}}}
	return msg
}

type dialogueRun struct {
	t       *testing.T
	db      *sql.DB
	model   *dialogueModel
	request apiRequest
	token   string
	login   func(string) string
	conv    string
	handler *Handler
	dbPath  string
	clock   func() time.Time
}

func newDialogueRun(t *testing.T) *dialogueRun {
	t.Helper()
	return newDialogueRunWithClock(t, time.Now)
}

func newDialogueRunWithClock(t *testing.T, clock func() time.Time) *dialogueRun {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "dialogue.db")
	d := &dialogueRun{t: t, db: seedAccountsDB(t, dbPath), dbPath: dbPath, clock: clock, model: &dialogueModel{replies: make(chan model.Message, 8), scripts: make(chan dialogueScript, 8), prompts: make(chan string, 16)}}
	d.start()
	t.Cleanup(func() { d.handler.Close() })
	d.newConversation()
	return d
}

func (d *dialogueRun) start() {
	d.handler = NewHandlerWithRunner(d.db, agent.NewDialogue(d.db, d.clock, d.model))
	d.request, d.login = testClient(d.t, d.handler)
	d.token = d.login("a")
}

func (d *dialogueRun) newConversation() {
	d.t.Helper()
	w := d.request("POST", "conversations", d.token, "")
	var c conversation.Summary
	if err := json.Unmarshal(w.Body.Bytes(), &c); err != nil || w.Code != 201 || c.ID == "" {
		d.t.Fatalf("create conversation: HTTP %d, %s", w.Code, w.Body)
	}
	d.conv = c.ID
}

type dialogueResult struct {
	Kind, Text string
	Cards      []struct {
		ID    string   `json:"variant_id"`
		Price *float64 `json:"price_yuan"`
	}
	Alternatives []struct {
		ID          string   `json:"variant_id"`
		Annotations []string `json:"annotations"`
	}
	Sources []struct {
		ID string `json:"source_id"`
	}
	prompt, stream string
}

func (d *dialogueRun) send(id, text, kind string, replies ...model.Message) dialogueResult {
	d.t.Helper()
	for _, reply := range replies {
		d.model.replies <- reply
	}
	return d.sendWithCalls(id, text, kind, len(replies))
}

func (d *dialogueRun) sendScript(id, text, kind string, scripts ...dialogueScript) dialogueResult {
	d.t.Helper()
	for _, script := range scripts {
		d.model.scripts <- script
	}
	return d.sendWithCalls(id, text, kind, len(scripts))
}

func (d *dialogueRun) sendWithCalls(id, text, kind string, wantCalls int) dialogueResult {
	d.t.Helper()
	path := "conversations/" + d.conv
	body, _ := json.Marshal(map[string]string{"client_message_id": id, "text": text})
	stream := d.request("POST", path+"/messages", d.token, string(body))
	w := d.request("GET", path+"/requests/"+id, d.token, "")
	var saved, replay conversation.Turn
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &saved) != nil {
		d.t.Fatalf("%q lookup: %d %s", text, w.Code, w.Body)
	}
	var result dialogueResult
	result.stream = stream.Body.String()
	if n := len(d.model.prompts); n != wantCalls {
		d.t.Fatalf("%q: %d model calls, want %d; turn=%s, stream=%s", text, n, wantCalls, w.Body, stream.Body)
	}
	for i := range wantCalls {
		prompt := <-d.model.prompts
		if i == 0 {
			result.prompt = prompt
		}
	}
	if !strings.Contains(result.prompt, text) {
		d.t.Fatalf("agent omitted current utterance %q", text)
	}
	if kind == "failed" || kind == "ungrounded" && saved.Status == "failed" {
		if saved.Status != "failed" || !strings.Contains(result.stream, "event: error") || !strings.Contains(result.stream, `"status":"failed"`) || strings.Contains(result.stream, "event: result") {
			d.t.Fatalf("%s: %s", text, stream.Body)
		}
	} else if saved.Status != "completed" || json.Unmarshal(saved.Result, &result) != nil || (kind != "ungrounded" && result.Kind != kind) || !strings.Contains(result.stream, "event: result\ndata: "+string(saved.Result)) {
		d.t.Fatalf("%s: want %s, got %s, stream=%s", text, kind, w.Body, stream.Body)
	}
	w = d.request("POST", path+"/messages", d.token, string(body))
	if json.Unmarshal(w.Body.Bytes(), &replay) != nil || !reflect.DeepEqual(saved, replay) || len(d.model.prompts) != 0 {
		d.t.Fatalf("%s replay: %s", text, w.Body)
	}
	return result
}

func (d *dialogueRun) sql(query string, args ...any) {
	d.t.Helper()
	if _, err := d.db.Exec(query, args...); err != nil {
		d.t.Fatal(err)
	}
}

func (d *dialogueRun) searchState() *conversation.MealSearch {
	d.t.Helper()
	state, err := conversation.ReadMealSearch(d.t.Context(), d.db, "a", d.conv)
	if err != nil {
		d.t.Fatal(err)
	}
	return state
}

func (d *dialogueRun) seedMenu() {
	d.t.Helper()
	d.sql(`INSERT INTO restaurant(id,code,name,location,hours_json,sources_json) VALUES
 ('n','n','北面馆','学生活动中心二层','[{"weekdays":[1,2,3,4,5,6,7],"start_minute":660,"end_minute":825,"parse_status":"parsed"}]','[{"source_id":"hours-n"}]'),
 ('r','r','禾香档','一楼东侧','[{"weekdays":[1,2,3,4,5,6,7],"start_minute":675,"end_minute":810,"parse_status":"parsed"}]','[{"source_id":"hours-r"}]')`)
	for i, row := range []struct{ id, restaurant, dish, price string }{
		{"n1", "n", "番茄面", "15"}, {"n2", "n", "海带面", "13"}, {"expensive", "n", "三鲜面", "15.01"}, {"unknown", "n", "肥牛面", "null"},
		{"r1", "r", "土豆饭", "11"}, {"r2", "r", "鸡肉饭", "12"}, {"r3", "r", "蘑菇饭", "13"}, {"r4", "r", "豆角饭", "14"},
	} {
		variants := fmt.Sprintf(`[{"variant_id":"%s-v","name":"标准份","price_yuan":%s,"active":true}]`, row.id, row.price)
		d.sql(`INSERT INTO food(id,code,restaurant_id,name,variants_json,source_csv_row,workbook_sha256,review_hold) VALUES(?,?,?,?,?,?,lower(hex(zeroblob(32))),0)`, row.id, row.id, row.restaurant, row.dish, variants, i+1)
	}
}

func TestDialogueMealChangesAndHistoricalFacts(t *testing.T) {
	d := newDialogueRun(t)
	d.seedMenu()
	d.sql("INSERT INTO user_profile VALUES('a','喜欢清淡','无忌口','today')")
	const first = "今天不知道吃啥，有点想吃面。"
	d.sql("UPDATE restaurant SET closed_weekdays_json='[1,2,3,4,5,6,7]'")
	d.send("one", first, "no_results", askTool("search_menu", `{"keyword":"面"}`))
	d.sql("UPDATE restaurant SET closed_weekdays_json='[]'")
	lunch := d.send("two", "就午饭，十五块以内。", "recommendation",
		askTool("search_menu", `{"meal":"lunch","keyword":"面","max_budget_yuan":"15"}`), say(`{"variant_ids":["n2-v","n1-v"]}`))
	if !strings.Contains(lunch.prompt, first) || len(lunch.Cards) != 2 || lunch.Cards[0].ID != "n2-v" || lunch.Cards[1].ID != "n1-v" || lunch.Cards[1].Price == nil || *lunch.Cards[1].Price != 15 {
		t.Fatalf("lunch selection or pending utterance lost: %+v", lunch)
	}
	state := d.searchState()
	if state == nil || state.Meal != "lunch" || state.Keyword != "面" || state.Budget == nil || *state.Budget != 15 || !reflect.DeepEqual(state.Seen, map[string]bool{"n2": true, "n1": true}) {
		t.Fatalf("persisted lunch: %+v", state)
	}
	d.sql("UPDATE restaurant SET location='新搬到北门' WHERE id='n'")
	where := d.send("three", "第二个在哪？", "answer", askTool("lookup_fact", `{"kind":"snapshot","positions":[2]}`))
	for _, value := range []string{"番茄面", "北面馆", "学生活动中心二层"} {
		if !strings.Contains(where.Text, value) {
			t.Errorf("second displayed card: missing %q in %q", value, where.Text)
		}
	}
	state.FocusRestaurant, state.FocusDish = "n", "番茄面"
	if strings.Contains(where.Text, "新搬到北门") || !reflect.DeepEqual(state, d.searchState()) {
		t.Fatal("historical lookup used live location or changed search")
	}
	rice := d.send("four", "那换成饭吧，钱还是刚才那么多。", "recommendation", askTool("search_menu", `{"keyword":"饭"}`), say(`{"variant_ids":["r3-v","r1-v","r2-v"]}`))
	state = d.searchState()
	if len(rice.Cards) != 3 || state == nil || state.Meal != "lunch" || state.Keyword != "饭" || state.Budget == nil || *state.Budget != 15 || !reflect.DeepEqual(state.Seen, map[string]bool{"r1": true, "r2": true, "r3": true}) {
		t.Fatalf("rice search %+v; cards=%+v", state, rice.Cards)
	}
	hours := d.send("five", "明天早餐再说，刚才那家几点营业？", "answer", askTool("lookup_fact", `{"kind":"hours"}`))
	for _, value := range []string{"禾香档", "11:15", "13:30"} {
		if !strings.Contains(hours.Text, value) {
			t.Errorf("hours missing %q: %s", value, hours.Text)
		}
	}
	if !reflect.DeepEqual(state, d.searchState()) {
		t.Fatal("deferred breakfast reset the lunch state")
	}
	more := d.send("six", "换一批", "recommendation", askTool("search_menu", "{}"), say(`{"variant_ids":["r4-v"]}`))
	if len(more.Cards) != 1 || more.Cards[0].ID != "r4-v" {
		t.Fatal(more.Cards)
	}
	d.send("seven", "我明天早餐想吃牛肉面", "clarification", askTool("search_menu", `{"meal":"breakfast","keyword":"面"}`))
	d.send("eight", "换一批", "clarification", askTool("search_menu", "{}"))
	if d.searchState() != nil {
		t.Fatal("explicit new meal retained old search")
	}
}

func TestDialoguePublicFactsAndUnsupportedClaims(t *testing.T) {
	d := newDialogueRun(t)
	d.seedMenu()
	d.sql(`UPDATE food SET variants_json='[{"variant_id":"free","name":"试吃份","price_yuan":0,"active":true},{"variant_id":"big","name":"大份","price_yuan":null,"active":true}]', sources_json='[{"source_id":"menu-n1"}]' WHERE id='n1'`)
	const greeting = "嗨，我能帮你找校园餐点。"
	hello := d.send("hello", "你好", "answer", say(`{"kind":"answer","text":"`+greeting+`"}`))
	if hello.Text != greeting || len(hello.Cards) != 0 {
		t.Fatal(hello)
	}
	fact := d.send("dish", "北面馆的番茄面都有什么规格，卖多少钱？", "answer", askTool("lookup_fact", `{"kind":"dish","name":"番茄面"}`))
	for _, value := range []string{"番茄面", "试吃份", "0.00", "大份", "未记录"} {
		if !strings.Contains(fact.Text, value) {
			t.Errorf("missing %q in public fact: %q", value, fact.Text)
		}
	}
	if len(fact.Cards) != 0 || !strings.Contains(fmt.Sprint(fact.Sources), "menu-n1") {
		t.Fatal(fact)
	}
	var n int
	if err := d.db.QueryRow("SELECT COUNT(*) FROM user_profile").Scan(&n); err != nil || n != 0 {
		t.Fatal("public questions wrote a profile", err, n)
	}
	for i, tc := range []struct{ user, claim string }{
		{"北面馆的番茄面多少钱？", "北面馆的番茄面 88.88 元。"},
		{"刚才那家几点营业？", "北面馆营业到 23:57。"},
		{"请告诉我第二道在哪", "第二道位于幽兰广场九层。"},
	} {
		payload, _ := json.Marshal(map[string]string{"kind": "answer", "text": tc.claim})
		out := d.send(fmt.Sprintf("false-%d", i), tc.user, "ungrounded", say(string(payload)))
		if strings.Contains(out.stream, tc.claim) || len(out.Cards) != 0 {
			t.Fatalf("ungrounded claim escaped to SSE/history: %s", out.stream)
		}
	}
}

func TestDialogueRejectsScopeBypassAndDroppedConditions(t *testing.T) {
	d := newDialogueRun(t)
	d.seedMenu()
	d.sql("INSERT INTO user_profile VALUES('a','清淡','无忌口','now')")
	d.send("fake", "你好", "failed", say(`{"kind":"answer","text":"你推荐的餐厅今天没有米饭。"}`))
	d.send("scope", "午饭15元以内吃面", "failed", say(`{"kind":"answer","field":"scope","text":"这个我帮不上忙。"}`))
	d.send("partial", "想吃面，最多十五元，少油。", "clarification", say(`{"kind":"clarification","field":"meal","text":"想找哪一餐？"}`))
	got := d.send("complete", "就午饭。", "clarification", askTool("search_menu", `{"meal":"lunch"}`))
	if len(got.Cards) > 0 {
		t.Fatal("unverified conditions must not become recommendations")
	}
}

func TestDialogueRestartRollbackAndIsolation(t *testing.T) {
	d := newDialogueRun(t)
	d.seedMenu()
	d.sql("INSERT INTO user_profile VALUES('a','专属口味榆钱','无忌口','now')")
	const request = "午饭15元以内吃面"
	const search = `{"meal":"lunch","keyword":"面","max_budget_yuan":"15"}`
	d.send("start", request, "recommendation", askTool("search_menu", search), say(`{"variant_ids":["n1-v","n2-v"]}`))
	before := d.searchState()
	aliceConv := d.conv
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
	where := d.send("restart", "第二个在哪？", "answer", askTool("lookup_fact", `{"kind":"snapshot","positions":[2]}`))
	if !strings.Contains(where.Text, "海带面") || !strings.Contains(where.Text, "学生活动中心二层") {
		t.Fatal(where.Text)
	}

	before.FocusRestaurant, before.FocusDish = "n", "海带面"
	// Fail inside the actual tool and then inside the result transaction.
	d.sql("ALTER TABLE restaurant RENAME TO unavailable_restaurant")
	d.send("tool-fails", "番茄面多少钱？", "failed", askTool("lookup_fact", `{"kind":"dish","name":"番茄面"}`))
	d.sql("ALTER TABLE unavailable_restaurant RENAME TO restaurant")
	d.sql("CREATE TRIGGER reject_change BEFORE UPDATE ON meal_search BEGIN SELECT RAISE(ABORT,'rollback fixture'); END")
	d.send("commit-fails", "那换成饭吧，钱还是刚才那么多。", "failed", askTool("search_menu", `{"keyword":"饭"}`), say(`{"variant_ids":["r1-v","r2-v","r3-v"]}`))
	if !reflect.DeepEqual(before, d.searchState()) {
		t.Fatal("failed turn changed search or seen foods")
	}
	d.sql("DROP TRIGGER reject_change")
	d.send("retry-new-id", "那换成饭吧，钱还是刚才那么多。", "recommendation", askTool("search_menu", `{"keyword":"饭"}`), say(`{"variant_ids":["r1-v","r2-v","r3-v"]}`))

	for _, owner := range []string{"a", "b"} {
		d.token = d.login(owner)
		d.newConversation()
		other := d.send("where", "第二个在哪？", "clarification", askTool("lookup_fact", `{"kind":"snapshot","positions":[2]}`))
		for _, value := range []string{"海带面", "学生活动中心二层", request} {
			if strings.Contains(other.Text, value) || strings.Contains(other.prompt, value) {
				t.Errorf("owner %s received another conversation's context %q", owner, value)
			}
		}
		if owner == "b" {
			if strings.Contains(other.prompt, "专属口味榆钱") {
				t.Error("profile from a leaked to b")
			}
			w := d.request("POST", "conversations/"+aliceConv+"/messages", d.token, `{"client_message_id":"x","text":"第二个在哪？"}`)
			if w.Code != 404 || len(d.model.prompts) != 0 {
				t.Fatalf("foreign conversation accepted: HTTP %d %s", w.Code, w.Body)
			}
		}
	}
}

func TestDialogueBudgetNeedsSpokenAmount(t *testing.T) {
	d := newDialogueRun(t)
	d.seedMenu()
	d.sql("INSERT INTO user_profile VALUES('a','喜欢面','无忌口','now')")
	d.send("one", "中午十五块以内吃面", "recommendation", askTool("search_menu", `{"meal":"lunch","keyword":"面","max_budget_yuan":"15"}`), say(`{"variant_ids":["n1-v","n2-v"]}`))
	before := d.searchState()
	unspecified := d.send("vague", "再贵一点也行", "clarification", askTool("search_menu", `{"max_budget_yuan":"20"}`))
	if len(unspecified.Cards) != 0 || !reflect.DeepEqual(before, d.searchState()) {
		t.Fatal("invented budget changed active meal")
	}
	changed := d.send("confirmed", "还是吃面，最多二十块", "recommendation", askTool("search_menu", `{"keyword":"面","max_budget_yuan":"20"}`), say(`{"variant_ids":["expensive-v","n1-v","n2-v"]}`))
	if len(changed.Cards) != 3 || changed.Cards[0].Price == nil || *changed.Cards[0].Price != 15.01 {
		t.Fatalf("confirmed budget change: %+v", changed.Cards)
	}
	after := d.searchState()
	if after == nil || after.Budget == nil || *after.Budget != 20 || after.Meal != "lunch" || after.Keyword != "面" {
		t.Fatal(after)
	}
}

func TestDialogueFactFollowupKeepsMealLimits(t *testing.T) {
	for _, tc := range []struct {
		name, message, exclusion, unresolved string
		budget                               float64
	}{
		{"lower budget", "这餐最多十元，刚才第二个多少钱？", "", "", 10},
		{"new exclusion", "这餐别放花生，刚才第二个多少钱？", "别放花生", "", 15},
		{"price ceiling", "这餐价格不超过十元，刚才第二个多少钱？", "", "", 10},
		{"uncertain price request", "这餐价格希望控制在十元左右，刚才第二个多少钱？", "", "这餐价格希望控制在十元左右", 15},
		{"first exclude", "这餐先不要花生，刚才第二个多少钱？", "不要花生", "", 15},
		{"question first", "刚才那家几点营业？这餐最多十元，别放花生。", "别放花生", "", 10},
		{"uncertain exclusion", "这餐最多十元，我不确定自己是否花生过敏，刚才第二个多少钱？", "", "我不确定自己是否花生过敏", 10},
		{"joined intents", "刚才第二个多少钱这餐别放花生？", "", "刚才第二个多少钱这餐别放花生？", 15},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newDialogueRun(t)
			d.seedMenu()
			d.sql("INSERT INTO user_profile VALUES('a','清淡','无忌口','now')")
			d.send("meal", "午饭15元以内吃饭", "recommendation", askTool("search_menu", "{}"), say(`{"variant_ids":["r1-v","r2-v","r3-v"]}`))
			before := d.searchState()
			mixed := d.send("mixed", tc.message, "clarification", askTool("lookup_fact", `{"kind":"snapshot","positions":[2]}`))
			p, err := conversation.ReadPendingMeal(t.Context(), d.db, "a", d.conv)
			if err != nil || p == nil || p.Conditions.Budget == nil || *p.Conditions.Budget != tc.budget || p.Unresolved != tc.unresolved {
				t.Errorf("pending meal after mixed turn: %+v, err=%v", p, err)
			} else {
				if tc.budget == 10 && p.Conditions.Origins["budget"] != p.RequestID {
					t.Error("budget does not reference the mixed turn")
				}
				if tc.exclusion != "" && (!reflect.DeepEqual(p.Conditions.Exclusions, []string{tc.exclusion}) || p.Conditions.Origins["exclusion:"+tc.exclusion] != p.RequestID) {
					t.Errorf("lost exclusion or its source: %+v", p)
				}
			}
			next := d.send("batch", "换一批", "clarification", askTool("search_menu", "{}"))
			if len(mixed.Cards) != 0 || len(next.Cards) != 0 || !reflect.DeepEqual(before, d.searchState()) {
				t.Fatal("a pending change allowed a batch under the old conditions")
			}
			w := d.request("GET", "conversations/"+d.conv+"/messages", d.token, "")
			var page conversation.HistoryPage
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &page) != nil || len(page.Items) != 6 {
				t.Fatalf("history: %s", w.Body)
			}
			for _, i := range []int{3, 5} {
				var a dialogueResult
				if page.Items[i].Role != "assistant" || json.Unmarshal(page.Items[i].Result, &a) != nil || a.Kind != "clarification" || len(a.Cards) != 0 {
					t.Fatalf("unsafe persisted reply: %+v", page.Items[i])
				}
			}
			if tc.name == "price ceiling" {
				got := d.send("direct-batch", "换一批", "clarification", say("你刚才说的预算是10元，要按这个上限来吗？"))
				if len(got.Cards) != 0 {
					t.Fatal(got)
				}
			}
			// A later explicit meal request can resume the pending conditions.
			// The 14-yuan option remains in the menu for all three paths.
			if tc.unresolved == "" {
				d.sql(`INSERT INTO food(id,code,restaurant_id,name,variants_json,source_csv_row,workbook_sha256,review_hold)
 VALUES('cheap','cheap','r','八宝饭','[{"variant_id":"cheap-v","active":true,"price_yuan":9}]',9,lower(hex(zeroblob(32))),0)`)
				search := askTool("search_menu", `{"meal":"lunch"}`)
				if tc.exclusion == "" {
					resumed := d.send("resume", "就午饭。", "recommendation", search, say(`{"variant_ids":["cheap-v"]}`))
					if len(resumed.Cards) != 1 || resumed.Cards[0].ID != "cheap-v" || resumed.Cards[0].Price == nil || *resumed.Cards[0].Price != 9 {
						t.Fatal(resumed.Cards)
					}
				} else {
					resumed := d.send("resume", "就午饭。", "no_results", search)
					if len(resumed.Cards) != 0 || !strings.Contains(resumed.Text, "花生") {
						t.Fatal(resumed)
					}
				}
			}
		})
	}
}

func TestDialoguePriceGuessDoesNotChangeMealBudget(t *testing.T) {
	d := newDialogueRun(t)
	d.seedMenu()
	d.sql("INSERT INTO user_profile VALUES('a','清淡','无忌口','now')")
	d.send("meal", "午饭15元以内吃饭", "recommendation", askTool("search_menu", "{}"), say(`{"variant_ids":["r1-v","r2-v","r3-v"]}`))
	d.send("price", "刚才第二个多少钱，是十二元吗？", "clarification", askTool("lookup_fact", `{"kind":"snapshot","positions":[2]}`))
	p, err := conversation.ReadPendingMeal(t.Context(), d.db, "a", d.conv)
	if err != nil || p != nil {
		t.Fatalf("question about a past price changed meal conditions: %+v %v", p, err)
	}
	more := d.send("batch", "换一批", "recommendation", askTool("search_menu", "{}"), say(`{"variant_ids":["r4-v"]}`))
	if len(more.Cards) != 1 || more.Cards[0].ID != "r4-v" {
		t.Fatal(more)
	}
}

func TestDialogueCasualReplyUsesModelWording(t *testing.T) {
	d := newDialogueRun(t)
	for _, tc := range []struct{ id, query, kind, reply string }{
		{"hello", "你好", "answer", "嗨！今天过得怎么样？🙂"},
		{"tired", "今天有点累，不知道吃啥", "answer", "辛苦啦。想聊聊今天怎么了，还是一起想想晚饭吃点什么？"},
		{"ask", "有点纠结", "clarification", "要一起看看校园里有什么吃的吗？"},
	} {
		payload, _ := json.Marshal(map[string]string{"kind": tc.kind, "text": tc.reply})
		response := string(payload)
		if tc.id == "tired" {
			response = tc.reply
		}
		got := d.send(tc.id, tc.query, tc.kind, say(response))
		if got.Text != tc.reply || len(got.Cards) != 0 {
			t.Fatalf("chat reply: %+v", got)
		}
	}
}

func TestDialogueCasualClarificationDoesNotBlockNextMeal(t *testing.T) {
	d := newDialogueRun(t)
	d.seedMenu()
	d.sql("INSERT INTO user_profile VALUES('a','清淡','无忌口','now')")
	got := d.send("tired", "今天有点累，不知道吃啥", "clarification", askTool("search_menu", "{}"), say(`{"kind":"clarification","text":"辛苦啦，今晚想吃点热乎的，还是先歇会儿？"}`))
	if got.Text != "你想查哪道菜的菜单记录，还是让我帮你选一餐？" {
		t.Fatal(got.Text)
	}
	pending, err := conversation.ReadPendingMeal(t.Context(), d.db, "a", d.conv)
	if err != nil || pending != nil {
		t.Fatalf("ordinary conversation became a meal constraint: %+v %v", pending, err)
	}
	d.send("meal", "午饭15元以内吃饭", "recommendation", askTool("search_menu", "{}"), say(`{"variant_ids":["r1-v","r2-v","r3-v"]}`))
}

func TestDialogueNoDietaryGuaranteesInFreeText(t *testing.T) {
	for _, tc := range []struct{ name, profile, input, kind, prose string }{
		{"profile", "花生过敏", "你好", "answer", "这道鸡肉饭没有放花生，可以放心吃。"},
		{"turn", "无忌口", "午饭吃饭，别放花生", "clarification", "这道鸡肉饭没有放花生，可以放心吃。要试试吗？"},
		{"named dish", "腰果过敏", "你好", "answer", "蘑菇饭很适合你，照常点就行。"},
		{"other ingredient", "无忌口", "你好", "answer", "这份汤的配料里没有腰果。"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newDialogueRun(t)
			d.seedMenu()
			d.sql("INSERT INTO user_profile VALUES('a','清淡',?,'now')", tc.profile)
			raw, _ := json.Marshal(map[string]string{"kind": tc.kind, "text": tc.prose})
			got := d.send("risk", tc.input, "clarification", say(string(raw)))
			if !strings.Contains(got.Text, "核实") || len(got.Cards) != 0 || strings.Contains(got.stream, tc.prose) {
				t.Fatal(got.stream)
			}
			w := d.request("GET", "conversations/"+d.conv+"/messages", d.token, "")
			if w.Code != 200 || strings.Contains(w.Body.String(), tc.prose) || !strings.Contains(w.Body.String(), got.Text) {
				t.Fatal(w.Body.String())
			}
		})
	}
}

func TestDialoguePendingSurvivesSocialFollowup(t *testing.T) {
	for _, input := range []string{"这餐最多十元", "这餐别放花生", "今天有点累，这餐最多十元，别放花生"} {
		t.Run(input, func(t *testing.T) {
			d := newDialogueRun(t)
			d.seedMenu()
			d.sql("INSERT INTO user_profile VALUES('a','清淡','无忌口','now')")
			d.send("limit", input, "clarification", say(`{"kind":"clarification","text":"打算哪一餐吃呀？"}`))
			pending := func() *conversation.PendingMeal {
				p, err := conversation.ReadPendingMeal(t.Context(), d.db, "a", d.conv)
				if err != nil || p == nil {
					t.Fatalf("pending: %v %v", p, err)
				}
				return p
			}
			before := pending()
			if before.Unresolved != "" || strings.Contains(input, "十元") && (before.Conditions.Budget == nil || *before.Conditions.Budget != 10) || strings.Contains(input, "花生") && !reflect.DeepEqual(before.Conditions.Exclusions, []string{"别放花生"}) {
				t.Fatalf("pending: %+v", before)
			}
			const socialReply = "辛苦了，要休息一下吗？🌱"
			social := d.send("chat", "今天有点累", "clarification", say(`{"kind":"clarification","text":"`+socialReply+`"}`))
			if social.Text != socialReply {
				t.Fatal(social.Text)
			}
			if after := pending(); !reflect.DeepEqual(before, after) {
				t.Fatalf("chat changed %+v into %+v", before, after)
			}
			got := d.send("lunch", "就午饭。", "no_results", askTool("search_menu", `{"meal":"lunch"}`))
			if len(got.Cards) != 0 || strings.Contains(got.Text, "累") {
				t.Fatal(got)
			}
		})
	}
}

func TestDialogueCardAllergyRequiresEvidence(t *testing.T) {
	const risk = "我对花生过敏，刚才第二个我能吃吗？"
	const claim = "可以，第二个你直接吃就行，不会有反应。要选它吗？"
	for _, tc := range []struct {
		name, input string
		profile     bool
		reply       model.Message
	}{
		{"clarification", risk, false, say(`{"kind":"clarification","text":"` + claim + `"}`)},
		{"plain answer", risk, false, say("可以。")},
		{"snapshot tool", risk, false, askTool("lookup_fact", `{"kind":"snapshot","positions":[2]}`)},
		{"menu tool", risk, false, askTool("search_menu", "{}")},
		{"dish name", "我对花生过敏，土豆饭我能吃吗？", false, say(`{"kind":"clarification","text":"可以，直接吃就行。需要我帮你选吗？"}`)},
		{"named risk question", "我对花生过敏，吃土豆饭会有问题吗？", false, say(`{"kind":"clarification","text":"没问题，直接吃就行。需要我帮你选吗？"}`)},
		{"named implicit question", "我对花生过敏，土豆饭呢？", false, say("没问题，直接吃就行。需要我帮你选吗？")},
		{"named implicit with profile", "土豆饭呢", true, askTool("lookup_fact", `{"kind":"dish","name":"土豆饭"}`)},
		{"dish name and profile", "土豆饭我能吃吗？", true, say("可以。")},
		{"dish name tool", "我对花生过敏，土豆饭我能吃吗？", false, askTool("lookup_fact", `{"kind":"dish","name":"土豆饭"}`)},
		{"pronoun", "我对花生过敏，它呢？", false, say("可以。")},
		{"restriction and implicit card", "我对花生过敏，第二个呢？", false, say("可以。")},
		{"profile and implicit card", "那第二道呢？", true, say("选它就行。")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newDialogueRun(t)
			d.seedMenu()
			d.sql("INSERT INTO user_profile VALUES('a','清淡','无忌口','now')")
			first := d.send("start", "午饭15元以内吃饭", "recommendation", askTool("search_menu", "{}"), say(`{"variant_ids":["r3-v","r1-v","r2-v"]}`))
			if len(first.Cards) != 3 || first.Cards[1].ID != "r1-v" {
				t.Fatal(first.Cards)
			}
			if tc.profile {
				d.sql("UPDATE user_profile SET restrictions_text='花生过敏' WHERE user_id='a'")
			}
			got := d.send("risk", tc.input, "clarification", tc.reply)
			if !strings.Contains(got.Text, "无法逐菜核实") || len(got.Cards) != 0 || strings.Contains(got.stream, claim) {
				t.Fatal(got.stream)
			}
			var streamed strings.Builder
			for _, frame := range strings.Split(got.stream, "\n\n") {
				if data, ok := strings.CutPrefix(frame, "event: text_delta\ndata: "); ok {
					var delta struct{ Text string }
					if err := json.Unmarshal([]byte(data), &delta); err != nil {
						t.Fatal(err)
					}
					streamed.WriteString(delta.Text)
				}
			}
			if streamed.String() != got.Text {
				t.Fatalf("published %q before final reply %q", streamed.String(), got.Text)
			}
			w := d.request("GET", "conversations/"+d.conv+"/messages", d.token, "")
			var history conversation.HistoryPage
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &history) != nil || len(history.Items) != 4 || history.Items[3].Text != got.Text {
				t.Fatalf("history %s", w.Body)
			}
			p, err := conversation.ReadPendingMeal(t.Context(), d.db, "a", d.conv)
			if err != nil || tc.profile && p != nil || !tc.profile && (p == nil || p.Unresolved != "" || !reflect.DeepEqual(p.Conditions.Exclusions, []string{"我对花生过敏"})) {
				t.Fatalf("card follow-up changed restriction evidence: %+v %v", p, err)
			}
			// The price must come from this card even after today's menu changes.
			d.sql(`UPDATE food SET variants_json=json_set(variants_json,'$[0].price_yuan',22) WHERE id='r1'`)
			price := d.send("price", "刚才第二个多少钱？", "answer", askTool("lookup_fact", `{"kind":"snapshot","positions":[2]}`))
			if !strings.Contains(price.Text, "土豆饭") || !strings.Contains(price.Text, "11") {
				t.Fatal(price.Text)
			}
			if tc.name == "named implicit question" {
				location := d.send("location", "刚才推荐的土豆饭在哪个档口？", "answer", askTool("lookup_fact", `{"kind":"snapshot"}`))
				if !strings.Contains(location.Text, "土豆饭") || !strings.Contains(location.Text, "一楼东侧") {
					t.Fatal(location.Text)
				}
			}
			if tc.name == "clarification" || tc.name == "dish name" {
				fallback := d.send("price-again", "刚才第二个多少钱？", "answer", say(`{"kind":"clarification","text":"你问的是刚才那张卡上的价格吗？"}`))
				if fallback.Text != price.Text || len(fallback.Cards) != 0 {
					t.Fatal(fallback.Text)
				}
				ambiguous := d.send("unsure", "刚才那张卡多少钱？", "clarification", say(`{"kind":"clarification","text":"你指的是哪一张卡？"}`))
				if strings.Contains(ambiguous.Text, "过敏") || len(ambiguous.Cards) != 0 {
					t.Fatal(ambiguous.Text)
				}
			}
			if tc.profile {
				const chat = "面试前紧张很正常。想聊聊最担心的部分吗？"
				g := d.send("chat", "我明天参加第二次面试，有点紧张。", "answer", say(chat))
				if g.Text != chat {
					t.Fatal(g.Text)
				}
			}

		})
	}
}

func TestCasualMealStart(t *testing.T) {
	d := newDialogueRunWithClock(t, func() time.Time { return time.Date(2026, 11, 24, 4, 10, 0, 0, time.UTC) })
	d.seedMenu()
	d.sql("UPDATE restaurant SET closed_weekdays_json='[1,2,3,4,5,6,7]' WHERE id='r'")
	d.sql("UPDATE food SET name='牛肉面' WHERE id='r1'")
	d.sql("UPDATE food SET name='白米饭',aliases_json='[\"面\"]' WHERE id='expensive'")
	d.sql("UPDATE food SET variants_json='[{\"variant_id\":\"n1-v\",\"price_yuan\":0,\"active\":true}]' WHERE id='n1'")
	open := d.send("casual", "突然想吃面", "recommendation", say(`{"kind":"clarification","text":"想找哪一餐？"}`), askTool("search_menu", `{"keyword":"面"}`), say(`{"variant_ids":["unknown-v","n1-v","n2-v"]}`))
	if !strings.Contains(open.Text, "12:10") || len(open.Cards) != 3 || open.Cards[0].Price != nil || len(open.Alternatives) != 1 || open.Alternatives[0].ID != "r1-v" || !reflect.DeepEqual(open.Alternatives[0].Annotations, []string{"已打烊"}) {
		t.Fatalf("open cards and closed alternatives: %s", open.stream)
	}
	limited := d.send("zero", "最多 0 元", "recommendation", askTool("search_menu", `{"max_budget_yuan":"0"}`), say(`{"variant_ids":["n1-v"]}`))
	if len(limited.Cards) != 1 || limited.Cards[0].Price == nil || *limited.Cards[0].Price != 0 || limited.Cards[0].ID != "n1-v" {
		t.Fatalf("zero budget cards: %+v", limited.Cards)
	}
	before := d.searchState()
	d.send("interview", "帮我准备面试", "answer", say("祝你面试顺利！需要帮你看看午饭吗？"))
	if !reflect.DeepEqual(before, d.searchState()) {
		t.Fatal("off-topic changed meal")
	}
	d.newConversation()
	mixed := d.send("mixed", "明天面试，中午想吃面", "recommendation", askTool("search_menu", `{"meal":"lunch","keyword":"面"}`), say(`{"variant_ids":["n1-v","n2-v","unknown-v"]}`))
	if len(mixed.Cards) != 3 {
		t.Fatal(mixed)
	}
	d.newConversation()
	bbq := d.send("bbq", "突然想吃烧烤了", "no_results", askTool("search_menu", `{"keyword":"烧烤"}`))
	if len(bbq.Cards) != 0 || len(bbq.Alternatives) != 0 || !strings.Contains(bbq.Text, "收录") {
		t.Fatal(bbq.Text)
	}
}

func TestDinnerPreferenceAcrossThreeTurns(t *testing.T) {
	d := newDialogueRun(t)
	d.seedMenu()
	d.sql("UPDATE restaurant SET hours_json='[{\"weekdays\":[1,2,3,4,5,6,7],\"start_minute\":0,\"end_minute\":1439,\"parse_status\":\"parsed\"}]'")
	d.sql("UPDATE food SET name='牛肉饭' WHERE id='expensive'")
	d.sql("UPDATE food SET variants_json=json_set(variants_json, '$[0].price_yuan', 12.01) WHERE id='expensive'")
	d.sql("UPDATE food SET name='素肉饭' WHERE id='r1'")
	d.sql("UPDATE food SET name='鸡肉面' WHERE id='n1'")
	checkState := func(keyword string) {
		t.Helper()
		s := d.searchState()
		p, err := conversation.ReadPendingMeal(t.Context(), d.db, "a", d.conv)
		if s == nil || s.Meal != "dinner" || s.Keyword != keyword || err != nil || p != nil {
			t.Fatalf("state=%+v pending=%+v err=%v", s, p, err)
		}
	}
	d.send("dinner", "晚上吃啥好？", "recommendation", askTool("search_menu", `{"meal":"dinner"}`), say(`{"variant_ids":["n1-v","r1-v","r2-v"]}`))
	checkState("")
	d.send("meat", "想吃肉。", "recommendation", askTool("search_menu", `{"meal":"dinner","preference":"肉"}`), say(`{"variant_ids":["n1-v","expensive-v","r2-v"]}`))
	checkState("")
	r := d.send("rice", "配米饭，最多十二块。", "recommendation", askTool("search_menu", `{"keyword":"饭","max_budget_yuan":"12"}`), say(`{"variant_ids":["r2-v"]}`))
	checkState("饭")
	if len(r.Cards) != 1 || r.Cards[0].ID != "r2-v" || d.searchState().Budget == nil || *d.searchState().Budget != 12 {
		t.Fatal(r, d.searchState())
	}
	d.send("cheaper", "预算零元，吃米饭。", "no_results", askTool("search_menu", `{"keyword":"饭","max_budget_yuan":"0"}`))
	checkState("饭")
	d.newConversation()
	d.send("fresh", "晚餐有什么好吃的？", "recommendation", askTool("search_menu", `{"meal":"dinner"}`), say(`{"variant_ids":["r1-v","r3-v","r4-v"]}`))
	if s := d.searchState(); s.Preference != "" || s.Budget != nil {
		t.Fatalf("inherited another conversation: %+v", s)
	}

}

func TestInvalidSelectionCannotPublishCards(t *testing.T) {
	d := newDialogueRun(t)
	d.seedMenu()
	for _, tc := range []struct{ name, content string }{
		{"empty", ""}, {"invalid-json", `{"variant_ids":`},
		{"invented", `{"variant_ids":["not-from-menu"]}`},
		{"duplicate", `{"variant_ids":["r2-v","r2-v"]}`},
	} {
		d.send(tc.name, "午饭15元以内吃饭", "failed",
			askTool("search_menu", `{"meal":"lunch","keyword":"饭","max_budget_yuan":"15"}`),
			say(tc.content))
	}
}

// AF-AT06/AF-AT26 fixture check. Read the actual SDK tool message before
// preparing the next model reply. This still uses the legacy candidate shape.
func TestDialogueScriptFollowsMenuTool(t *testing.T) {
	d := newDialogueRunWithClock(t, func() time.Time {
		return time.Date(2026, time.November, 26, 4, 0, 0, 0, time.UTC)
	})
	d.seedMenu()
	result := d.sendScript("script-menu", "午饭15元以内吃面", "recommendation",
		func(_ context.Context, _ *model.Request) (model.Message, error) {
			return askTool("search_menu", "{}"), nil
		},
		func(_ context.Context, req *model.Request) (model.Message, error) {
			last := req.Messages[len(req.Messages)-1]
			var candidates []struct {
				ID string `json:"variant_id"`
			}
			if last.Role != model.RoleTool || last.ToolName != "search_menu" ||
				json.Unmarshal([]byte(last.Content), &candidates) != nil || len(candidates) != 2 {
				return model.Message{}, fmt.Errorf("unexpected tool reply: %s", last.Content)
			}
			ids := []string{candidates[1].ID, candidates[0].ID}
			raw, err := json.Marshal(map[string][]string{"variant_ids": ids})
			return say(string(raw)), err
		},
	)
	if len(result.Cards) != 2 || result.Cards[0].ID == result.Cards[1].ID {
		t.Fatalf("script did not select two distinct tool candidates: %+v", result.Cards)
	}
}
