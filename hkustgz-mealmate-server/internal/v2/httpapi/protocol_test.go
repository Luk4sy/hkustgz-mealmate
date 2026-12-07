package httpapi_test

import (
	rt "github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runtime"
	"io"
	"strings"
	"testing"
	"trpc.group/trpc-go/trpc-agent-go/model"
)

func TestRuntimeE4CanonicalReplay(t *testing.T) {
	m := newModel()
	f := setup(t, m, rt.Config{})
	f.start(t)
	receive(t, m.requests).send(call("c", "calculator", add))
	q := receive(t, m.requests)
	first := q.obs(t, "c")
	q.send(call("c", "calculator", `{ "b": 7, "a": 5, "op": "add" }`))
	q = receive(t, m.requests)
	q.send(finish("f", first))
	f.end(t, "completed")
	var n int
	if err := f.db.QueryRow("SELECT COUNT(*) FROM v2_observation").Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}
func TestRuntimeE4InvalidDelta(t *testing.T) {
	m := newModel()
	f := setup(t, m, rt.Config{})
	f.start(t)
	q := receive(t, m.requests)
	q.reply <- &model.Response{Done: true, Choices: []model.Choice{{Message: model.Message{Role: model.RoleAssistant, ToolCalls: []model.ToolCall{call("normal", "calculator", add)}}, Delta: model.Message{ToolCalls: []model.ToolCall{call("delta", "finish", `{}`)}}}}}
	s := f.end(t, "failed")
	if s["tool_proposals"] != 2.0 {
		t.Fatalf("lost tool proposals in malformed completion: %+v", s)
	}
}
func TestRuntimeE5UndeliveredInput(t *testing.T) {
	m := newModel()
	f := setup(t, m, rt.Config{})
	f.start(t)
	receive(t, m.requests)
	f.input(t, "queued", 202)
	f.json(t, "POST", "/runs/"+f.id+"/cancel", "{}", 200)
	f.end(t, "cancelled")
	resp := f.req(t, "GET", "/runs/"+f.id+"/events", "")
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	s := string(body)
	pos := strings.Index(s, `"state":"undelivered"`)
	if pos < 0 || pos > strings.Index(s, "event: done") {
		t.Fatalf("queued input outcome missing before terminal: %s", s)
	}
}
