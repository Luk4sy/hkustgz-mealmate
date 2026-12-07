package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runs"
	rt "github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runtime"
	"github.com/mattn/go-sqlite3"
	"trpc.group/trpc-go/trpc-agent-go/tool"
)

// Signal from inside the first actual SQLite terminal write, then reject every
// such write until the test explicitly removes the trigger.
func blockSettlement(t *testing.T, f *fixture) <-chan struct{} {
	t.Helper()
	attempted := make(chan struct{})
	var first sync.Once
	conn, err := f.db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	err = conn.Raw(func(driver any) error {
		return driver.(*sqlite3.SQLiteConn).RegisterFunc("settlement_attempt", func() int {
			first.Do(func() { close(attempted) })
			return 1
		}, false)
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = conn.ExecContext(t.Context(), `CREATE TEMP TRIGGER reject_settle BEFORE UPDATE OF status ON v2_run WHEN NEW.status='failed' BEGIN SELECT settlement_attempt(); SELECT RAISE(ABORT,'injected write outage'); END`)
	if err != nil {
		t.Fatal(err)
	}
	return attempted
}

func TestSettlementRecoveryAfterDatabaseOutage(t *testing.T) {
	m := newModel()
	f := setup(t, m, rt.Config{})
	f.start(t)
	q := receive(t, m.requests)
	attempted := blockSettlement(t, f)
	q.send()
	receive(t, attempted)
	// Outlast the baseline's 2-second abandonment window, starting from the DB barrier.
	<-time.After(2150 * time.Millisecond)
	s := f.json(t, "GET", "/runs/"+f.id, "", 200)
	resp := f.req(t, "POST", "/runs/"+f.id+"/inputs", `{"client_input_id":"late","text":"more"}`)
	defer resp.Body.Close()
	var reply object
	if err := json.NewDecoder(resp.Body).Decode(&reply); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusServiceUnavailable || resp.Header.Get("Retry-After") == "" || reply["code"] != "settlement_pending" {
		t.Fatal(resp.StatusCode, resp.Header.Get("Retry-After"), reply)
	}
	if s["status"] != "running" || s["settlement_phase"] != "recovering" {
		t.Fatal(s)
	}
	if _, err := f.db.Exec("DROP TRIGGER reject_settle"); err != nil {
		t.Fatal(err)
	}
	f.client.Timeout = 5 * time.Second
	final := f.end(t, "failed")
	if final["error_code"] != "missing_finish" || final["settlement_phase"] != nil {
		t.Fatal(final)
	}
	hist := f.json(t, "GET", "/conversations/"+f.conversation+"/messages", "", 200)
	messages := hist["messages"].([]any)
	if len(messages) != 1 || messages[0].(map[string]any)["role"] != "user" {
		t.Fatal(hist)
	}
	var terminalEvents, results, totalInputs int
	err := f.db.QueryRow(`SELECT (SELECT count(*) FROM v2_event WHERE run_id=? AND kind='done'),(SELECT count(*) FROM v2_event WHERE run_id=? AND kind='result'),(SELECT count(*) FROM v2_input WHERE run_id=?)`, f.id, f.id, f.id).Scan(&terminalEvents, &results, &totalInputs)
	if err != nil || terminalEvents != 1 || results != 0 || totalInputs != 1 || m.count.Load() != 1 {
		t.Fatal(terminalEvents, results, totalInputs, m.count.Load(), err)
	}
}

func TestSettlementRecoveryShutdownAndRestart(t *testing.T) {
	m := newModel()
	f := setup(t, m, rt.Config{})
	f.start(t)
	q := receive(t, m.requests)
	attempted := blockSettlement(t, f)
	q.send()
	receive(t, attempted)
	stopped := make(chan struct{})
	go func() { f.manager.Close(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("shutdown is blocked on settlement recovery")
	}
	var state string
	if err := f.db.QueryRow("SELECT status FROM v2_run WHERE id=?", f.id).Scan(&state); err != nil || state != "running" {
		t.Fatal(state, err)
	}
	var seq int
	var name, path string
	if err := f.db.QueryRow("PRAGMA database_list").Scan(&seq, &name, &path); err != nil {
		t.Fatal(err)
	}
	// Closing this connection drops its TEMP fault trigger. Startup now reads
	// the running row from disk through a genuinely new SQLite connection.
	if err := f.db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := runs.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	restarted, err := runs.NewManager(context.Background(), reopened, m, rt.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	got, err := restarted.Snapshot(t.Context(), "local-developer", f.id)
	if err != nil || got.Status != "failed" || got.Error != "server_interrupted" {
		t.Fatalf("recovered snapshot: %+v, err=%v", got, err)
	}
	events, err := restarted.Events(t.Context(), "local-developer", f.id, 0)
	var ends int
	for _, event := range events {
		if event.Kind == "done" {
			ends++
		}
	}
	if err != nil || ends != 1 {
		t.Fatal(ends, err)
	}
}

// Even a trusted tool returning a committed receipt is not proof of a durable row.
func TestSettlementRecoveryRequiresDurableFinish(t *testing.T) {
	m := newModel()
	f := setupConfig(t, m, rt.Config{Tools: []rt.ToolDefinition{{
		Declaration: tool.Declaration{Name: "finish", InputSchema: &tool.Schema{Type: "object"}},
		Validate:    func(json.RawMessage) bool { return true },
		Execute: func(context.Context, rt.Ledger, rt.Step, string, json.RawMessage) (rt.Receipt, error) {
			return rt.Receipt{Status: "committed"}, nil
		},
	}}})
	f.client.Timeout = 2 * time.Second
	f.start(t)
	receive(t, m.requests).send(call("false-ack", "finish", "{}"))
	if got := f.end(t, "failed"); got["error_code"] != "missing_finish" {
		t.Fatal(got)
	}
}
