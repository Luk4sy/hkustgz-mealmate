package httpapi_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/httpapi"
	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runs"
	rt "github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runtime"
	"trpc.group/trpc-go/trpc-agent-go/model"
)

type request struct {
	toolNames []string
	messages  []model.Message
	reply     chan *model.Response
}
type controlled struct {
	requests  chan request
	cancelled chan struct{}
	count     atomic.Int32
}

func newModel() *controlled {
	return &controlled{requests: make(chan request, 8), cancelled: make(chan struct{}, 8)}
}
func (*controlled) Info() model.Info { return model.Info{Name: "controlled"} }
func (m *controlled) GenerateContent(ctx context.Context, q *model.Request) (<-chan *model.Response, error) {
	m.count.Add(1)
	r := request{toolNames: slices.Sorted(maps.Keys(q.Tools)), messages: append([]model.Message(nil), q.Messages...), reply: make(chan *model.Response, 1)}
	out := make(chan *model.Response, 1)
	m.requests <- r
	go func() {
		defer close(out)
		select {
		case <-ctx.Done():
			m.cancelled <- struct{}{}
		case v := <-r.reply:
			out <- v
		}
	}()
	return out, nil
}
func receive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(4 * time.Second):
		t.Fatal("timed out awaiting experimental barrier")
		var z T
		return z
	}
}
func call(id, name, args string) model.ToolCall {
	return model.ToolCall{ID: id, Type: "function", Function: model.FunctionDefinitionParam{Name: name, Arguments: []byte(args)}}
}
func (r request) send(calls ...model.ToolCall) {
	reason := "tool_calls"
	msg := model.NewAssistantMessage("")
	msg.ToolCalls = calls
	if len(calls) == 0 {
		reason = "stop"
		msg.Content = "unverified private value"
	}
	r.reply <- &model.Response{Object: model.ObjectTypeChatCompletion, Done: true, Choices: []model.Choice{{Message: msg, FinishReason: &reason}}}
}

type object = map[string]any

func (r request) obs(t *testing.T, id string) object {
	t.Helper()
	for _, m := range r.messages {
		if m.Role == model.RoleTool && m.ToolID == id {
			var v object
			if err := json.Unmarshal([]byte(m.Content), &v); err != nil {
				t.Fatal(err)
			}
			return v
		}
	}
	t.Fatalf("missing role=tool receipt for %s", id)
	return nil
}

type fixture struct {
	url, conversation, id string
	db                    *sql.DB
	manager               *runs.Manager
	client                *http.Client
}

func setup(t *testing.T, m model.Model, c rt.Config) *fixture {
	t.Helper()
	return setupConfig(t, m, rt.WithDevelopmentCalculator(c))
}
func setupConfig(t *testing.T, m model.Model, c rt.Config) *fixture {
	t.Helper()
	db, err := runs.Open(filepath.Join(t.TempDir(), "slice1.db"))
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := runs.NewManager(context.Background(), db, m, c)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(httpapi.DevelopmentHandler(mgr, "test-token"))
	f := &fixture{url: srv.URL + "/api/v2", db: db, manager: mgr, client: srv.Client()}
	t.Cleanup(func() { mgr.Close(); srv.Close(); db.Close() })
	f.conversation = f.json(t, "POST", "/conversations", `{}`, 201)["id"].(string)
	return f
}
func (f *fixture) req(t *testing.T, method, path, body string) *http.Response {
	t.Helper()
	r, err := http.NewRequest(method, f.url+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Authorization", "Bearer test-token")
	r.Header.Set("Content-Type", "application/json")
	resp, err := f.client.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}
func (f *fixture) json(t *testing.T, m, p, b string, want int) object {
	t.Helper()
	r := f.req(t, m, p, b)
	defer r.Body.Close()
	raw, err := io.ReadAll(r.Body)
	if err != nil || r.StatusCode != want {
		t.Fatalf("%s %s got %d %s, want %d", m, p, r.StatusCode, raw, want)
	}
	var v object
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	return v
}
func (f *fixture) start(t *testing.T) {
	f.id = f.json(t, "POST", "/conversations/"+f.conversation+"/runs", `{"client_message_id":"req","text":"calculate"}`, 202)["run_id"].(string)
}
func (f *fixture) input(t *testing.T, id string, status int) object {
	return f.json(t, "POST", "/runs/"+f.id+"/inputs", fmt.Sprintf(`{"client_input_id":%q,"text":"same text"}`, id), status)
}
func (f *fixture) end(t *testing.T, status string) object {
	t.Helper()
	r := f.req(t, "GET", "/runs/"+f.id+"/events", "")
	raw, err := io.ReadAll(r.Body)
	r.Body.Close()
	if err != nil || !bytes.Contains(raw, []byte("event: done")) {
		t.Fatalf("bad event stream: %s %v", raw, err)
	}
	snap := f.json(t, "GET", "/runs/"+f.id, "", 200)
	if snap["status"] != status {
		t.Fatalf("want %s, got %+v\n%s", status, snap, raw)
	}
	if (status == "completed") != bytes.Contains(raw, []byte("event: result")) || bytes.Contains(raw, []byte("unverified private value")) {
		t.Fatalf("wrong publication %s", raw)
	}
	replay := f.json(t, "GET", "/conversations/"+f.conversation+"/requests/req", "", 200)
	if fmt.Sprint(replay) != fmt.Sprint(snap) {
		t.Fatalf("replay mismatch %#v %#v", snap, replay)
	}
	return snap
}

const add = `{"op":"add","a":5,"b":7}`

func finish(id string, v object) model.ToolCall {
	return call(id, "finish", fmt.Sprintf(`{"obs_id":%q}`, v["obs_id"]))
}
func TestRuntimeE1(t *testing.T) {
	m := newModel()
	f := setup(t, m, rt.Config{})
	f.start(t)
	receive(t, m.requests).send(call("first", "calculator", add))
	q := receive(t, m.requests)
	v := q.obs(t, "first")
	if v["value"] != 12.0 || v["input_rev"] != 1.0 {
		t.Fatal(v)
	}
	q.send(call("second", "calculator", fmt.Sprintf(`{"op":"mul","a":%v,"b":3}`, v["value"])))
	q = receive(t, m.requests)
	v = q.obs(t, "second")
	if v["value"] != 36.0 {
		t.Fatal(v)
	}
	q.send(finish("end", v))
	s := f.end(t, "completed")
	if s["value"] != 36.0 || m.count.Load() != 3 {
		t.Fatal(s, m.count.Load())
	}
	var invocations, calls int
	if err := f.db.QueryRow("SELECT count(DISTINCT invocation_id),count(*) FROM v2_call WHERE run_id=?", f.id).Scan(&invocations, &calls); err != nil || invocations != 1 || calls != 3 {
		t.Fatal(invocations, calls, err)
	}
	hist := f.json(t, "GET", "/conversations/"+f.conversation+"/messages", "", 200)
	if !strings.Contains(fmt.Sprint(hist), "36") {
		t.Fatal(hist)
	}
}
func TestRuntimeE2(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	m := newModel()
	var n atomic.Int32
	f := setup(t, m, rt.Config{Calculate: func(ctx context.Context, a rt.Arguments) (float64, error) {
		if n.Add(1) == 1 {
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
				return 0, ctx.Err()
			}
		}
		return rt.Calculate(ctx, a)
	}})
	f.start(t)
	receive(t, m.requests).send(call("c1", "calculator", add))
	receive(t, entered)
	for i, id := range []string{"one", "two", "one"} {
		v := f.input(t, id, 202)
		if v["seq"] != []float64{2, 3, 2}[i] {
			t.Fatal(v)
		}
	}
	var accepted, applied int
	if err := f.db.QueryRow("SELECT accepted_rev,applied_rev FROM v2_run WHERE id=?", f.id).Scan(&accepted, &applied); err != nil || accepted != 3 || applied != 1 {
		t.Fatal(accepted, applied, err)
	}
	close(release)
	q := receive(t, m.requests)
	q.obs(t, "c1")
	var sequence []string
	for _, msg := range q.messages {
		if msg.Role == model.RoleTool {
			sequence = append(sequence, msg.ToolID)
		}
		if msg.Role == model.RoleUser {
			var e struct {
				Seq  int    `json:"input_seq"`
				Text string `json:"text"`
			}
			if json.Unmarshal([]byte(msg.Content), &e) == nil && e.Text == "same text" {
				sequence = append(sequence, fmt.Sprint(e.Seq))
			}
		}
	}
	if strings.Join(sequence, ",") != "c1,2,3" {
		t.Fatal(sequence)
	}
	q.send(call("c3", "calculator", add))
	q = receive(t, m.requests)
	q.send(finish("done", q.obs(t, "c3")))
	f.end(t, "completed")
}
func TestRuntimeE3(t *testing.T) {
	m := newModel()
	f := setup(t, m, rt.Config{})
	f.start(t)
	receive(t, m.requests).send(call("calc1", "calculator", add))
	old := receive(t, m.requests)
	v := old.obs(t, "calc1")
	f.input(t, "late", 202)
	old.send(finish("old-finish", v))
	next := receive(t, m.requests)
	if got := next.obs(t, "old-finish"); got["code"] != "input_changed" || got["input_rev"] != 1.0 {
		t.Fatal(got)
	}
	next.send(finish("stale-observation", v))
	next = receive(t, m.requests)
	if got := next.obs(t, "stale-observation")["code"]; got != "invalid_observation" {
		t.Fatal(got)
	}
	next.send(call("calc2", "calculator", `{"op":"add","a":40,"b":2}`))
	next = receive(t, m.requests)
	next.send(finish("new-finish", next.obs(t, "calc2")))
	s := f.end(t, "completed")
	if s["value"] != 42.0 {
		t.Fatal(s)
	}
	if f.input(t, "too-late", 409)["code"] != "run_closed" {
		t.Fatal("late input accepted")
	}
	rows, err := f.db.Query("SELECT model_no,input_rev,call_id,invocation_id FROM v2_call WHERE run_id=? ORDER BY rowid", f.id)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var trace []string
	var invocation string
	for rows.Next() {
		var no, rev int
		var id, inv string
		if err := rows.Scan(&no, &rev, &id, &inv); err != nil {
			t.Fatal(err)
		}
		if inv == "" || (invocation != "" && inv != invocation) {
			t.Fatal(inv)
		}
		invocation = inv
		trace = append(trace, fmt.Sprintf("%d/%d/%s", no, rev, id))
	}
	want := "1/1/calc1 2/1/old-finish 3/2/stale-observation 4/2/calc2 5/2/new-finish"
	if strings.Join(trace, " ") != want {
		t.Fatal(trace)
	}
	t.Log("model_request/input_rev/call_id:", trace)
}
