package httpapi_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	rt "github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runtime"
)

// Exercise the wire adapter with dynamic data: the finish ID exists only in
// the SDK tool observation delivered to the second HTTP request.
func TestRuntimeE6ProviderFinish(t *testing.T) {
	var attempts atomic.Int32
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var packet struct {
			Messages []struct {
				Role, Content string
				ID            string `json:"tool_call_id"`
			}
		}
		raw, err := io.ReadAll(r.Body)
		if err != nil || json.Unmarshal(raw, &packet) != nil {
			t.Error("invalid completion input")
			return
		}
		id, name, args := "http-calc", "calculator", `{"op":"mul","a":6,"b":7}`
		if attempts.Add(1) == 2 {
			tail := packet.Messages[len(packet.Messages)-1]
			var receipt struct {
				ID    string `json:"obs_id"`
				Value float64
			}
			if tail.Role != "tool" || tail.ID != "http-calc" || json.Unmarshal([]byte(tail.Content), &receipt) != nil || receipt.ID == "" || receipt.Value != 42 {
				t.Error("invalid native tool receipt")
				return
			}
			id, name, args = "http-finish", "finish", fmt.Sprintf(`{"obs_id":%q}`, receipt.ID)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"id":"stub","object":"chat.completion","model":"stub","choices":[{"index":0,"finish_reason":"tool_calls","message":{"role":"assistant","content":"","tool_calls":[{"id":%q,"type":"function","function":{"name":%q,"arguments":%q}}]}}]}`, id, name, args)
	}))
	defer stub.Close()
	f := setup(t, rt.NewProvider("stub", "test", stub.URL, stub.Client(), 0), rt.Config{})
	f.start(t)
	s := f.end(t, "completed")
	if s["model_calls"] != 2.0 || s["http_attempts"] != 2.0 || attempts.Load() != 2 || s["value"] != 42.0 {
		t.Fatal(s, attempts.Load())
	}
}
func TestRuntimeE6HTTPDeadline(t *testing.T) {
	entered, stopped := make(chan struct{}), make(chan struct{})
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		close(entered)
		<-r.Context().Done()
		close(stopped)
	}))
	defer stub.Close()
	f := setup(t, rt.NewProvider("stub", "test", stub.URL, stub.Client(), 0), rt.Config{Timeout: 500 * time.Millisecond})
	f.start(t)
	receive(t, entered)
	receive(t, stopped)
	s := f.end(t, "failed")
	if s["error_code"] != "deadline_exceeded" {
		t.Fatal(s)
	}
}
func TestRuntimeE5DeferredCommitFailure(t *testing.T) {
	m := newModel()
	f := setup(t, m, rt.Config{})
	f.start(t)
	receive(t, m.requests).send(call("c", "calculator", add))
	q := receive(t, m.requests)
	_, err := f.db.Exec(`CREATE TABLE test_parent(id INTEGER PRIMARY KEY);CREATE TABLE test_child(parent INTEGER REFERENCES test_parent(id) DEFERRABLE INITIALLY DEFERRED);
 CREATE TRIGGER test_commit_error AFTER UPDATE OF status ON v2_run WHEN NEW.status='completed' BEGIN INSERT INTO test_child VALUES(88); END;`)
	if err != nil {
		t.Fatal(err)
	}
	q.send(finish("fin", q.obs(t, "c")))
	s := f.end(t, "failed")
	if s["error_code"] != "commit_failed" {
		t.Fatal(s)
	}
	hist := f.json(t, "GET", "/conversations/"+f.conversation+"/messages", "", 200)
	if strings.Contains(fmt.Sprint(hist), "assistant") {
		t.Fatal(hist)
	}
}
