package httpapi_test

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/httpapi"
	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runs"
	rt "github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runtime"
	"github.com/mattn/go-sqlite3"
	"net/http/httptest"
)

// A connection-local trigger holds the real SQLite finalization transaction
// after the completed update and before COMMIT. No production hooks are needed.
func TestRuntimeE5CancelInsideTransaction(t *testing.T) {
	m := newModel()
	toolContext := make(chan context.Context, 1)
	f := setup(t, m, rt.Config{Calculate: func(ctx context.Context, a rt.Arguments) (float64, error) {
		toolContext <- ctx
		return rt.Calculate(ctx, a)
	}})
	f.start(t)
	receive(t, m.requests).send(call("calc", "calculator", add))
	q := receive(t, m.requests)
	worker := receive(t, toolContext)
	select {
	case <-worker.Done():
		t.Fatal("tool execution context ended before test")
	default:
	}
	entered, release := make(chan struct{}), make(chan struct{})
	conn, err := f.db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	err = conn.Raw(func(dc any) error {
		return dc.(*sqlite3.SQLiteConn).RegisterFunc("test_commit_gate", func() int { close(entered); <-release; return 1 }, false)
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = conn.ExecContext(t.Context(), `CREATE TEMP TRIGGER gate BEFORE UPDATE OF status ON v2_run WHEN NEW.status='completed' BEGIN SELECT test_commit_gate(); END`)
	conn.Close()
	if err != nil {
		t.Fatal(err)
	}
	q.send(finish("fin", q.obs(t, "calc")))
	receive(t, entered)
	done := make(chan error, 1)
	go func() {
		req, err := http.NewRequest("POST", f.url+"/runs/"+f.id+"/cancel", strings.NewReader("{}"))
		if err == nil {
			req.Header.Set("Authorization", "Bearer test-token")
			var r *http.Response
			r, err = f.client.Do(req)
			if err == nil {
				r.Body.Close()
				if r.StatusCode != 200 {
					err = fmt.Errorf("cancel HTTP %d", r.StatusCode)
				}
			}
		}
		done <- err
	}()
	var signaled bool
	select {
	case <-worker.Done():
		signaled = true
	case <-time.After(500 * time.Millisecond):
	}
	close(release)
	if err := receive(t, done); err != nil {
		t.Fatal(err)
	}
	if !signaled {
		t.Fatal("stop could not reach run while SQLite held its only connection before COMMIT")
	}
	f.end(t, "cancelled")
}
func TestRuntimeE3Reopen(t *testing.T) {
	m := newModel()
	f := setup(t, m, rt.Config{})
	f.start(t)
	first := receive(t, m.requests)
	f.input(t, "x", 202)
	first.send(call("calc1", "calculator", add))
	q := receive(t, m.requests)
	q.send(call("calc2", "calculator", add))
	q = receive(t, m.requests)
	q.send(finish("f", q.obs(t, "calc2")))
	f.end(t, "completed")
	f.manager.Close()
	var ignored int
	var name, path string
	if err := f.db.QueryRow("PRAGMA database_list").Scan(&ignored, &name, &path); err != nil {
		t.Fatal(err)
	}
	f.db.Close()
	reopened, err := runs.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	manager, err := runs.NewManager(context.Background(), reopened, m, rt.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()
	srv := httptest.NewServer(httpapi.DevelopmentHandler(manager, "test-token"))
	defer srv.Close()
	replay := fixture{db: reopened, manager: manager, url: srv.URL + "/api/v2", client: srv.Client(), id: f.id, conversation: f.conversation}
	replay.end(t, "completed")
	if state := replay.input(t, "x", 202); state["state"] != "applied" || state["seq"] != 2.0 {
		t.Fatal(state)
	}
	if n := m.count.Load(); n != 3 {
		t.Fatal(n)
	}
}
func TestRuntimeE5HistoryOrder(t *testing.T) {
	m := newModel()
	f := setup(t, m, rt.Config{})
	// Make chronological order deterministically differ from lexical ordering.
	for _, rid := range []string{"Z-early", "A-late"} {
		_, err := f.db.Exec(`INSERT INTO v2_run(id,conversation,client_id,status,value) VALUES(?,?,?,'completed',1)`, rid, f.conversation, rid)
		if err != nil {
			t.Fatal(err)
		}
		_, err = f.db.Exec(`INSERT INTO v2_input VALUES(?,1,?,?,?,'applied')`, rid, rid, rid, rid)
		if err != nil {
			t.Fatal(err)
		}
	}
	h := f.json(t, "GET", "/conversations/"+f.conversation+"/messages", "", 200)
	items := h["messages"].([]any)
	if len(items) != 4 || items[0].(map[string]any)["run_id"] != "Z-early" {
		t.Fatal(h)
	}
}
func TestDevelopmentRefusesUnrelatedDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "other.db")
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec("CREATE TABLE untouched(x TEXT)")
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	if d, err := runs.Open(path); err == nil {
		d.Close()
		t.Fatal("accepted an unrelated database")
	}
}
