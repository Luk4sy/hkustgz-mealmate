package httpapi_test

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	rt "github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runtime"
	"trpc.group/trpc-go/trpc-agent-go/tool"
)

func TestCalculatorDisabledByDefault(t *testing.T) {
	for _, tc := range []struct{ name, args string }{{"calculator", add}, {"finish", `{"obs_id":"untrusted"}`}} {
		t.Run(tc.name, func(t *testing.T) {
			m := newModel()
			f := setupConfig(t, m, rt.Config{Timeout: time.Second})
			f.start(t)
			req := receive(t, m.requests)
			if len(req.toolNames) != 0 {
				t.Fatalf("default SDK request declared %v", req.toolNames)
			}
			req.send(call("forged", tc.name, tc.args))
			got := f.end(t, "failed")
			if got["error_code"] != "unknown_tool" || got["tool_proposals"] != 1.0 {
				t.Fatal(got)
			}
			var records int
			if err := f.db.QueryRow("SELECT count(*) FROM v2_observation WHERE run_id=?", f.id).Scan(&records); err != nil || records != 0 {
				t.Fatalf("observations=%d err=%v", records, err)
			}
		})
	}
	t.Run("independent registration", func(t *testing.T) {
		def := rt.ToolDefinition{
			Declaration: tool.Declaration{Name: "probe", InputSchema: &tool.Schema{Type: "object"}},
			Validate:    func(args json.RawMessage) bool { return string(args) == "{}" },
			Execute: func(context.Context, rt.Ledger, rt.Step, string, json.RawMessage) (rt.Receipt, error) {
				return rt.Receipt{Status: "observed"}, nil
			},
		}
		m := newModel()
		f := setupConfig(t, m, rt.Config{Tools: []rt.ToolDefinition{def}})
		f.start(t)
		q := receive(t, m.requests)
		if !slices.Equal(q.toolNames, []string{"probe"}) {
			t.Fatalf("custom SDK request declared %v", q.toolNames)
		}
		q.send(call("probe-call", "probe", `{}`))
		q = receive(t, m.requests)
		if got := q.obs(t, "probe-call")["status"]; got != "observed" {
			t.Fatal(got)
		}
		q.send(call("not-registered", "finish", `{"obs_id":"untrusted"}`))
		if got := f.end(t, "failed"); got["error_code"] != "unknown_tool" || got["tool_proposals"] != 2.0 {
			t.Fatal(got)
		}
		var recorded string
		if err := f.db.QueryRow("SELECT tool FROM v2_call WHERE run_id=? AND call_id='probe-call'", f.id).Scan(&recorded); err != nil || recorded != "probe" {
			t.Fatalf("ledger tool=%q err=%v", recorded, err)
		}
	})
}

func TestCalculatorEnabledInDevelopment(t *testing.T) {
	m := newModel()
	f := setup(t, m, rt.Config{})
	f.start(t)
	q := receive(t, m.requests)
	if !slices.Equal(q.toolNames, []string{"calculator", "finish"}) {
		t.Fatalf("development SDK request declared %v", q.toolNames)
	}
	q.send(call("dev-calc", "calculator", add))
	q = receive(t, m.requests)
	q.send(finish("dev-finish", q.obs(t, "dev-calc")))
	if got := f.end(t, "completed"); got["value"] != 12.0 || got["model_calls"] != 2.0 {
		t.Fatal(got)
	}
}
