package httpapi_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/httpapi"
	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runs"
	rt "github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runtime"
	"github.com/mattn/go-sqlite3"
)

// Use the real driver for every statement. A trigger tags the transaction
// that wrote completed, so an unrelated model/observation commit cannot arm the fault.
type ackConnector struct {
	dsn           string
	committed     chan string
	release       chan struct{}
	lost          atomic.Bool
	readback      chan [2]string
	successWrites atomic.Int32
}

func (p *ackConnector) Driver() driver.Driver { return &sqlite3.SQLiteDriver{} }
func (p *ackConnector) Connect(context.Context) (driver.Conn, error) {
	raw, err := p.Driver().Open(p.dsn)
	if err != nil {
		return nil, err
	}
	c := &ackConn{SQLiteConn: raw.(*sqlite3.SQLiteConn), probe: p}
	if err = c.RegisterFunc("e7_completed", func(id string) int {
		c.finalID = id
		p.successWrites.Add(1)
		return 1
	}, false); err != nil {
		_ = c.Close()
		return nil, err
	}
	return c, nil
}

type ackConn struct {
	*sqlite3.SQLiteConn
	probe   *ackConnector
	finalID string
}

func (c *ackConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	tx, err := c.SQLiteConn.BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	c.finalID = ""
	return &ackTx{Tx: tx, conn: c}, nil
}

type ackTx struct {
	driver.Tx
	conn *ackConn
}

func (tx *ackTx) Commit() error {
	if err := tx.Tx.Commit(); err != nil {
		return err
	}
	p := tx.conn.probe
	if tx.conn.finalID != "" && !p.lost.Load() {
		p.committed <- tx.conn.finalID
		<-p.release // Let an independent read-only connection inspect the committed row.
		p.lost.Store(true)
		return errors.New("test: lost acknowledgement after successful native COMMIT")
	}
	return nil
}

// This connection belongs only to the application. Capture the row it actually
// scans after the driver's error, before the test calls any public read endpoint.
func (c *ackConn) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	rows, err := c.SQLiteConn.QueryContext(ctx, q, args)
	if err != nil {
		return nil, err
	}
	if c.probe.lost.Load() && len(args) == 1 && len(rows.Columns()) == 1 && rows.Columns()[0] == "status" {
		if runID, ok := args[0].Value.(string); ok {
			return &ackRows{Rows: rows, runID: runID, probe: c.probe}, nil
		}
	}
	return rows, nil
}

type ackRows struct {
	driver.Rows
	runID string
	probe *ackConnector
}

func (r *ackRows) Next(values []driver.Value) error {
	if err := r.Rows.Next(values); err != nil {
		return err
	}
	if state, ok := values[0].(string); ok {
		select {
		case r.probe.readback <- [2]string{r.runID, state}:
		default:
		}
	}
	return nil
}

func TestRuntimeE7CommitAcknowledgementLost(t *testing.T) {
	path := filepath.Join(t.TempDir(), "slice1-e7.db")
	seed, err := runs.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = seed.Close(); err != nil {
		t.Fatal(err)
	}
	u := url.URL{Scheme: "file", Path: path}
	observer, err := sql.Open("sqlite3", u.String()+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = observer.Close() })
	p := &ackConnector{dsn: u.String() + "?mode=rw&_foreign_keys=on&_busy_timeout=50&_txlock=immediate", committed: make(chan string, 1), release: make(chan struct{}), readback: make(chan [2]string, 1)}
	appDB := sql.OpenDB(p)
	appDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = appDB.Close() })
	_, err = appDB.Exec("CREATE TRIGGER e7_mark AFTER UPDATE OF status ON v2_run WHEN NEW.status='completed' BEGIN SELECT e7_completed(NEW.id); END")
	if err != nil {
		t.Fatal(err)
	}
	model := newModel()
	manager, err := runs.NewManager(t.Context(), appDB, model, rt.WithDevelopmentCalculator(rt.Config{}))
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(httpapi.DevelopmentHandler(manager, "test-token"))
	t.Cleanup(func() { manager.Close(); server.Close() })
	release := sync.OnceFunc(func() { close(p.release) })
	defer release()
	f := fixture{url: server.URL + "/api/v2", client: server.Client()}
	f.conversation = f.json(t, "POST", "/conversations", "{}", 201)["id"].(string)
	f.start(t)
	receive(t, model.requests).send(call("calc", "calculator", add))
	fin := receive(t, model.requests)
	fin.send(finish("finish", fin.obs(t, "calc")))

	if committedID := receive(t, p.committed); committedID != f.id {
		t.Fatalf("native COMMIT for %q, want %q", committedID, f.id)
	}
	var state, messageID, text string
	if err := observer.QueryRow("SELECT status,message_id,text FROM v2_run WHERE id=?", f.id).Scan(&state, &messageID, &text); err != nil {
		t.Fatal(err)
	}
	if state != "completed" || messageID == "" || text != "12" {
		t.Fatalf("unexpected durable result before ack loss: %q/%q/%q", state, messageID, text)
	}
	release()
	if got := receive(t, p.readback); got != [2]string{f.id, "completed"} {
		t.Fatalf("application read back %v", got)
	}

	snap := f.end(t, "completed") // Also checks the client_message_id lookup.
	if snap["message_id"] != messageID || snap["text"] != text || snap["value"] != 12.0 {
		t.Fatal(snap)
	}
	replay := f.json(t, "POST", "/conversations/"+f.conversation+"/runs", "{\"client_message_id\":\"req\",\"text\":\"calculate\"}", 202)
	cancel := f.json(t, "POST", "/runs/"+f.id+"/cancel", "{}", 200)
	if replay["run_id"] != f.id || replay["status"] != "completed" || cancel["status"] != "completed" || cancel["message_id"] != messageID {
		t.Fatal(replay, cancel)
	}
	hist := f.json(t, "GET", "/conversations/"+f.conversation+"/messages", "", 200)["messages"].([]any)
	if len(hist) != 2 {
		t.Fatalf("history: %v", hist)
	}
	saved := hist[1].(object)
	if saved["role"] != "assistant" || saved["id"] != messageID || saved["text"] != text {
		t.Fatal(saved)
	}

	sse := f.req(t, "GET", "/runs/"+f.id+"/events", "")
	defer sse.Body.Close()
	raw, err := io.ReadAll(sse.Body)
	if err != nil {
		t.Fatal(err)
	}
	var results, dones int
	for _, frame := range strings.Split(string(raw), "\n\n") {
		if strings.Contains(frame, "event: result\n") {
			results++
			_, data, _ := strings.Cut(frame, "data: ")
			var v object
			if err := json.Unmarshal([]byte(data), &v); err != nil {
				t.Fatal(err)
			}
			if v["message_id"] != messageID || v["text"] != text || v["value"] != 12.0 {
				t.Fatal(v)
			}
		}
		if strings.Contains(frame, "event: done\n") {
			dones++
		}
	}
	if results != 1 || dones != 1 || p.successWrites.Load() != 1 || model.count.Load() != 2 {
		t.Fatalf("result events=%d done=%d completed writes=%d model calls=%d", results, dones, p.successWrites.Load(), model.count.Load())
	}
}
