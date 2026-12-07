package httpapi_test

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	rt "github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runtime"
	"trpc.group/trpc-go/trpc-agent-go/model"
)

func TestRuntimeE4(t *testing.T) {
	for _, tc := range []struct {
		name  string
		calls []model.ToolCall
		code  string
		count int
	}{
		{"two_calculators", []model.ToolCall{call("x", "calculator", add), call("y", "calculator", add)}, "multiple_tool_calls", 2},
		{"finish_in_batch", []model.ToolCall{call("a", "calculator", add), call("b", "finish", `{}`)}, "multiple_tool_calls", 2},
		{"unknown", []model.ToolCall{call("z", "nonexistent", `{}`)}, "unknown_tool", 1},
		{"free_text", nil, "missing_finish", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newModel()
			var executed atomic.Int32
			f := setup(t, m, rt.Config{Calculate: func(ctx context.Context, a rt.Arguments) (float64, error) {
				executed.Add(1)
				return rt.Calculate(ctx, a)
			}})
			f.start(t)
			receive(t, m.requests).send(tc.calls...)
			s := f.end(t, "failed")
			if s["error_code"] != tc.code || s["tool_proposals"] != float64(tc.count) || executed.Load() != 0 {
				t.Fatal(s, executed.Load())
			}
		})
	}
	t.Run("recover_invalid_and_budget", func(t *testing.T) {
		m := newModel()
		f := setup(t, m, rt.Config{ToolLimit: 2})
		f.start(t)
		receive(t, m.requests).send(call("bad", "calculator", `{"op":"add","a":"wrong","b":4}`))
		q := receive(t, m.requests)
		if q.obs(t, "bad")["code"] != "invalid_arguments" {
			t.Fatal("missing correction")
		}
		q.send(call("ok", "calculator", add))
		q = receive(t, m.requests)
		q.send(finish("over", q.obs(t, "ok")))
		s := f.end(t, "failed")
		if s["error_code"] != "tool_budget" || s["tool_proposals"] != 3.0 {
			t.Fatal(s)
		}
	})
	t.Run("duplicate_id", func(t *testing.T) {
		m := newModel()
		var n atomic.Int32
		f := setup(t, m, rt.Config{Calculate: func(ctx context.Context, a rt.Arguments) (float64, error) { n.Add(1); return rt.Calculate(ctx, a) }})
		f.start(t)
		receive(t, m.requests).send(call("dup", "calculator", add))
		q := receive(t, m.requests)
		first := q.obs(t, "dup")
		q.send(call("dup", "calculator", add))
		q = receive(t, m.requests)
		q.send(finish("done", first))
		f.end(t, "completed")
		if n.Load() != 1 {
			t.Fatal(n.Load())
		}
	})
	t.Run("changed_duplicate", func(t *testing.T) {
		m := newModel()
		f := setup(t, m, rt.Config{})
		f.start(t)
		receive(t, m.requests).send(call("dup", "calculator", add))
		q := receive(t, m.requests)
		q.send(call("dup", "finish", `{"obs_id":"other"}`))
		if s := f.end(t, "failed"); s["error_code"] != "call_id_conflict" {
			t.Fatal(s)
		}
	})
	t.Run("model_limit", func(t *testing.T) {
		m := newModel()
		f := setup(t, m, rt.Config{ModelLimit: 1})
		f.start(t)
		receive(t, m.requests).send(call("c", "calculator", add))
		f.end(t, "failed")
		if m.count.Load() != 1 {
			t.Fatal(m.count.Load())
		}
	})
}
func TestRuntimeE5(t *testing.T) {
	t.Run("disconnect_then_cancel_model", func(t *testing.T) {
		m := newModel()
		f := setup(t, m, rt.Config{})
		f.start(t)
		receive(t, m.requests)
		stream := f.req(t, "GET", "/runs/"+f.id+"/events", "")
		buf := bufio.NewReader(stream.Body)
		for {
			line, err := buf.ReadString('\n')
			if err != nil {
				t.Fatal(err)
			}
			if strings.HasPrefix(line, "event: accepted") {
				break
			}
		}
		stream.Body.Close()
		if s := f.json(t, "GET", "/runs/"+f.id, "", 200); s["status"] != "running" {
			t.Fatal(s)
		}
		f.json(t, "POST", "/runs/"+f.id+"/cancel", `{}`, 200)
		receive(t, m.cancelled)
		f.end(t, "cancelled")
	})
	for _, mode := range []string{"cancel_tool", "deadline", "shutdown"} {
		t.Run(mode, func(t *testing.T) {
			m := newModel()
			entered := make(chan struct{})
			stopped := make(chan struct{})
			c := rt.Config{Calculate: func(ctx context.Context, _ rt.Arguments) (float64, error) {
				close(entered)
				<-ctx.Done()
				close(stopped)
				return 0, ctx.Err()
			}}
			if mode == "deadline" {
				c.Timeout = 400 * time.Millisecond
			}
			f := setup(t, m, c)
			f.start(t)
			receive(t, m.requests).send(call("c", "calculator", add))
			receive(t, entered)
			status := "failed"
			switch mode {
			case "cancel_tool":
				f.json(t, "POST", "/runs/"+f.id+"/cancel", `{}`, 200)
				status = "cancelled"
			case "shutdown":
				f.manager.Close()
			}
			receive(t, stopped)
			f.end(t, status)
		})
	}
	t.Run("commit_failure", func(t *testing.T) {
		m := newModel()
		f := setup(t, m, rt.Config{})
		f.start(t)
		receive(t, m.requests).send(call("c", "calculator", add))
		q := receive(t, m.requests)
		_, err := f.db.Exec(`CREATE TRIGGER reject_completed BEFORE UPDATE OF status ON v2_run WHEN NEW.status='completed' BEGIN SELECT RAISE(ABORT,'commit fault'); END`)
		if err != nil {
			t.Fatal(err)
		}
		q.send(finish("f", q.obs(t, "c")))
		f.end(t, "failed")
		hist := f.json(t, "GET", "/conversations/"+f.conversation+"/messages", "", 200)
		if strings.Contains(fmt.Sprint(hist), "assistant") {
			t.Fatal(hist)
		}
	})
	t.Run("committed_wins", func(t *testing.T) {
		m := newModel()
		f := setup(t, m, rt.Config{})
		f.start(t)
		receive(t, m.requests).send(call("c", "calculator", add))
		q := receive(t, m.requests)
		q.send(finish("f", q.obs(t, "c")))
		before := f.end(t, "completed")
		after := f.json(t, "POST", "/runs/"+f.id+"/cancel", "{}", 200)
		if after["status"] != "completed" || before["value"] != after["value"] {
			t.Fatal(before, after)
		}
	})
}
func TestRuntimeE6(t *testing.T) {
	if os.Getenv("MEALMATE_SLICE1_LOG_PROBE") != "1" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestRuntimeE6$", "-test.v")
		cmd.Env = append(os.Environ(), "MEALMATE_SLICE1_LOG_PROBE=1")
		out, err := cmd.CombinedOutput()
		if strings.Contains(string(out), "SLICE_PRIVATE_") {
			t.Fatal("private canary reached subprocess logs")
		}
		if err != nil || !strings.Contains(string(out), "E6 provider evidence") {
			t.Fatalf("probe failed %v: %s", err, out)
		}
		t.Log(strings.TrimSpace(string(out)))
		return
	}
	rt.QuietSDK()
	for _, tc := range []struct {
		name    string
		retries int
		success bool
	}{{"no_retry", 0, false}, {"one_retry", 1, true}} {
		t.Run(tc.name, func(t *testing.T) {
			var hits atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := hits.Add(1)
				w.Header().Set("Content-Type", "application/json")
				if r.Header.Get("Authorization") != "Bearer SLICE_PRIVATE_KEY" {
					t.Error("bad auth")
				}
				body, _ := io.ReadAll(r.Body)
				if n == 1 {
					w.Header().Set("retry-after-ms", "1")
					w.WriteHeader(429)
					fmt.Fprint(w, `{"error":{"message":"SLICE_PRIVATE_PROVIDER","type":"rate_limit_error"}}`)
					return
				}
				if !strings.Contains(string(body), "calculator") {
					t.Error("provider did not receive declared tools")
				}
				fmt.Fprint(w, `{"id":"p","object":"chat.completion","model":"stub","choices":[{"index":0,"finish_reason":"tool_calls","message":{"role":"assistant","content":"","tool_calls":[{"id":"p1","type":"function","function":{"name":"calculator","arguments":"{\"op\":\"add\",\"a\":5,\"b\":7}"}}]}}]}`)
			}))
			defer server.Close()
			m := rt.NewProvider("stub", "SLICE_PRIVATE_KEY", server.URL, server.Client(), tc.retries)
			f := setup(t, m, rt.Config{Calculate: func(context.Context, rt.Arguments) (float64, error) {
				return 0, errors.New("SLICE_PRIVATE_TOOL_RESULT")
			}})
			f.id = f.json(t, "POST", "/conversations/"+f.conversation+"/runs", `{"client_message_id":"req","text":"SLICE_PRIVATE_PROMPT"}`, 202)["run_id"].(string)
			s := f.end(t, "failed")
			want := int32(1)
			code := "provider_error"
			if tc.success {
				want = 2
				code = "tool_failed"
			}
			if hits.Load() != want || s["http_attempts"] != float64(want) || s["model_calls"] != 1.0 || s["error_code"] != code {
				t.Fatal("attempt counts or failure classification mismatch", hits.Load(), s["model_calls"], s["error_code"])
			}
			t.Logf("E6 provider evidence: logical=1 http=%d status=%s", hits.Load(), code)
		})
	}
}
