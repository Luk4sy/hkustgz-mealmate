package httpserver

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/agent"
	"github.com/mattn/go-sqlite3"
	"trpc.group/trpc-go/trpc-agent-go/model"
)

// Instrument real SQLite at driver boundaries. No query or business result is
// supplied by the probe. It is armed only after admission and candidate search.
type st14Probe struct {
	armed      atomic.Bool
	firstRead  func()
	writeText  func()
	commit     func() error
	busy       func(string)
	readSeen   atomic.Bool
	updateSeen atomic.Bool
	attempts   atomic.Int32
	commits    atomic.Int32
}

type st14Connector struct {
	path  string
	probe *st14Probe
}

func (c st14Connector) Driver() driver.Driver { return &sqlite3.SQLiteDriver{} }

func (c st14Connector) Connect(context.Context) (driver.Conn, error) {
	p := c.probe
	d := sqlite3.SQLiteDriver{ConnectHook: func(conn *sqlite3.SQLiteConn) error {
		if p.firstRead != nil {
			conn.RegisterAuthorizer(func(op int, table, column, _ string) int {
				if op == sqlite3.SQLITE_READ && table == "food" && column == "variants_json" &&
					p.armed.Load() && p.readSeen.CompareAndSwap(false, true) {
					p.firstRead()
				}
				return sqlite3.SQLITE_OK
			})
		}
		if p.writeText != nil {
			conn.RegisterUpdateHook(func(op int, _, table string, _ int64) {
				if op == sqlite3.SQLITE_UPDATE && table == "message" && p.armed.Load() &&
					p.updateSeen.CompareAndSwap(false, true) {
					p.writeText()
				}
			})
		}
		return nil
	}}
	u := url.URL{Scheme: "file", Path: c.path, RawQuery: "mode=rw&_foreign_keys=on&_busy_timeout=0"}
	conn, err := d.Open(u.String())
	if err != nil {
		return nil, err
	}
	return &st14Conn{conn.(*sqlite3.SQLiteConn), p}, nil
}

type st14Conn struct {
	*sqlite3.SQLiteConn
	probe *st14Probe
}

func (c *st14Conn) detectBusy(query string, err error) {
	var sqliteErr sqlite3.Error
	if c.probe.busy != nil && c.probe.armed.Load() &&
		errors.As(err, &sqliteErr) && sqliteErr.Code == sqlite3.ErrBusy {
		c.probe.busy(query)
	}
}

func (c *st14Conn) Begin() (driver.Tx, error) {
	return c.BeginTx(context.Background(), driver.TxOptions{})
}

func (c *st14Conn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	tx, err := c.SQLiteConn.BeginTx(ctx, opts)
	if err != nil {
		c.detectBusy("BEGIN", err)
		return nil, err
	}
	return &st14Tx{tx, c.probe}, nil
}

func (c *st14Conn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	result, err := c.SQLiteConn.ExecContext(ctx, query, args)
	c.detectBusy(query, err)
	if strings.EqualFold(strings.TrimSuffix(strings.TrimSpace(query), ";"), "COMMIT") {
		err = c.probe.afterCommit(err)
	}
	return result, err
}

func (c *st14Conn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	rows, err := c.SQLiteConn.QueryContext(ctx, query, args)
	c.detectBusy(query, err)
	if err != nil {
		return nil, err
	}
	return &st14Rows{rows, c, query}, nil
}

type st14Rows struct {
	driver.Rows
	conn  *st14Conn
	query string
}

func (r *st14Rows) Next(values []driver.Value) error {
	err := r.Rows.Next(values)
	r.conn.detectBusy(r.query, err)
	return err
}

type st14Tx struct {
	driver.Tx
	probe *st14Probe
}

func (tx *st14Tx) Commit() error {
	return tx.probe.afterCommit(tx.Tx.Commit())
}

func (p *st14Probe) afterCommit(err error) error {
	if !p.armed.Load() {
		return err
	}
	p.attempts.Add(1)
	if err != nil {
		return err
	}
	count := p.commits.Add(1)
	if count == 1 && p.commit != nil {
		return p.commit()
	}
	return nil
}

func st14UseProbe(t *testing.T, d *phaseDialogue, p *st14Probe) {
	t.Helper()
	db := sql.OpenDB(st14Connector{d.dbPath, p})
	d.db = db
	attachPhase1B(d)
	t.Cleanup(func() {
		d.handler.Close()
		_ = db.Close()
	})
}

func st14FinalScript(p *st14Probe) dialogueScript {
	return afterPhase1BTool("search_menu", "query", func(raw json.RawMessage) (model.Message, error) {
		got, err := st14SearchResult(raw, "success", "n1-v", "n2-v")
		if err != nil {
			return model.Message{}, err
		}
		p.armed.Store(true)
		return st14Proposal("finish", "recommend", got.Data.ID, "n1-v"), nil
	})
}

// AF-AT41/43: a second connection changes catalog data before first read and
// after COMMIT. At the read boundary it must be unable to take a write lock.
// Changing legacy text cannot silently turn it into a trusted exclusion.
func TestST14AtomicMenuSnapshot(t *testing.T) {
	for _, mode := range []string{"delete", "wal"} {
		t.Run(mode, func(t *testing.T) {
			d := st14Dialogue(t)
			var gotMode string
			if err := d.db.QueryRow("PRAGMA journal_mode=" + mode).Scan(&gotMode); err != nil || gotMode != mode {
				t.Fatalf("SQLite journal_mode=%q err=%v", gotMode, err)
			}
			d.sql("INSERT INTO user_profile VALUES('a','清淡','无忌口','old')")
			writer, err := d.db.Conn(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer writer.Close()
			if _, err := writer.ExecContext(t.Context(), "PRAGMA busy_timeout=0"); err != nil {
				t.Fatal(err)
			}
			probe := &st14Probe{}
			var reservationErr error
			probe.firstRead = func() {
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()
				_, reservationErr = writer.ExecContext(ctx, "BEGIN IMMEDIATE")
				if reservationErr == nil {
					_, _ = writer.ExecContext(ctx, "ROLLBACK")
				}
			}
			probe.commit = func() error {
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()
				_, err := writer.ExecContext(ctx, "UPDATE food SET variants_json=json_set(variants_json,'$[0].price_yuan',19.50) WHERE id='n1'")
				return err
			}
			st14UseProbe(t, d, probe)
			var query string
			o := st14Send(t, d, st14MealRequest+"，也告诉我番茄面多少钱",
				st14Search(),
				afterPhase1BTool("search_menu", "query", func(raw json.RawMessage) (model.Message, error) {
					got, err := st14SearchResult(raw, "success", "n1-v", "n2-v")
					if err != nil {
						return model.Message{}, err
					}
					query = got.Data.ID
					return phase1BCall("lookup_fact", "price", `{"kind":"dish","food_id":"n1","variant_id":"n1-v"}`), nil
				}),
				afterPhase1BTool("lookup_fact", "price", func(raw json.RawMessage) (model.Message, error) {
					var result struct {
						Status string
						Data   *struct {
							ID string `json:"fact_id"`
						}
					}
					if json.Unmarshal(raw, &result) != nil || result.Status != "success" || result.Data == nil || result.Data.ID == "" ||
						!strings.Contains(string(raw), `"price_yuan":15`) {
						return model.Message{}, fmt.Errorf("missing initial 15 yuan fact: %s", raw)
					}
					ctx, cancel := context.WithTimeout(t.Context(), time.Second)
					defer cancel()
					if _, err := writer.ExecContext(ctx, "UPDATE food SET variants_json=json_set(variants_json,'$[0].price_yuan',13.25), sources_json='[{\"source_id\":\"latest-menu\"}]' WHERE id='n1'"); err != nil {
						return model.Message{}, err
					}
					if _, err := writer.ExecContext(ctx, "UPDATE user_profile SET preferences_text='不吃番茄面',updated_at='later' WHERE user_id='a'"); err != nil {
						return model.Message{}, err
					}
					var proposal map[string]any
					_ = json.Unmarshal([]byte(phase1BFinalize("recommend", &query, []string{"n1-v"}, nil, nil, query)), &proposal)
					proposal["fact_ids"] = []string{result.Data.ID}
					args, err := json.Marshal(proposal)
					probe.armed.Store(true)
					return phase1BCall("finalize_turn", "finish", string(args)), err
				}))
			o.want(t, "completed", "recommendation", 3)
			var sqliteErr sqlite3.Error
			if !probe.readSeen.Load() || !errors.As(reservationErr, &sqliteErr) || sqliteErr.Code != sqlite3.ErrBusy {
				t.Fatalf("final verification must already own the write reservation at first read: read=%t competing writer=%v", probe.readSeen.Load(), reservationErr)
			}
			if probe.commits.Load() != 1 || len(o.result.Cards) != 1 || o.result.Cards[0].ID != "n1-v" ||
				o.result.Cards[0].Price == nil || *o.result.Cards[0].Price != 13.25 ||
				!strings.Contains(o.result.Text, "13.25") || !strings.Contains(string(o.turn.Result), "latest-menu") {
				t.Fatalf("expected one commit with current verified price and source: %s; commits=%d", o.turn.Result, probe.commits.Load())
			}
			var nextPrice float64
			if err := d.db.QueryRow("SELECT json_extract(variants_json,'$[0].price_yuan') FROM food WHERE id='n1'").Scan(&nextPrice); err != nil || nextPrice != 19.5 {
				t.Fatalf("post-commit writer did not become visible to the next query: %.2f %v", nextPrice, err)
			}
			var profile string
			if err := d.db.QueryRow("SELECT preferences_text FROM user_profile WHERE user_id='a'").Scan(&profile); err != nil || profile != "不吃番茄面" {
				t.Fatalf("read-only recommendation modified legacy profile: %q %v", profile, err)
			}
		})
	}
}

// AF-AT39/41: force cancellation after an assistant write but before COMMIT,
// and make a competing transaction hold SQLite's write reservation.
func TestST14TransactionFailureLeavesNoPartialResult(t *testing.T) {
	for _, failure := range []string{"canceled_before_commit", "write_locked", "assistant_write_fails", "commit_constraint"} {
		t.Run(failure, func(t *testing.T) {
			d := st14Dialogue(t)
			writer, err := d.db.Conn(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer writer.Close()
			probe := &st14Probe{}
			var busyQuery string
			switch failure {
			case "canceled_before_commit":
				probe.writeText = func() { d.handler.turns.stop() }
			case "write_locked":
				probe.busy = func(query string) {
					if busyQuery == "" {
						busyQuery = query
					}
				}
			case "assistant_write_fails":
				d.sql(`CREATE TRIGGER st14_no_assistant_update BEFORE UPDATE OF text ON message
					WHEN NEW.role='assistant' BEGIN SELECT RAISE(ABORT,'ST14 injected assistant write failure'); END`)
			case "commit_constraint":
				d.sql(`CREATE TABLE st14_parent(id TEXT PRIMARY KEY);
					CREATE TABLE st14_child(parent_id TEXT REFERENCES st14_parent(id) DEFERRABLE INITIALLY DEFERRED);
					CREATE TRIGGER st14_deferred_check AFTER UPDATE OF text ON message
					WHEN NEW.role='assistant' BEGIN INSERT INTO st14_child VALUES ('missing'); END`)
			}
			st14UseProbe(t, d, probe)
			if failure == "write_locked" {
				// Keep the lock for the entire B execution, then unblock
				// the independent S-T17 failure cleanup.
				d.handler.turns.timeout = 2 * time.Second
				run := d.handler.turns.runner
				d.handler.turns.runner = func(ctx context.Context, in agent.Request) (json.RawMessage, error) {
					defer func() { _, _ = writer.ExecContext(t.Context(), "ROLLBACK") }()
					return run(ctx, in)
				}
			}
			final := st14FinalScript(probe)
			o := st14Send(t, d, st14MealRequest, st14Search(), func(ctx context.Context, req *model.Request) (model.Message, error) {
				proposal, err := final(ctx, req)
				if err == nil && failure == "write_locked" {
					_, err = writer.ExecContext(ctx, "BEGIN IMMEDIATE")
				}
				return proposal, err
			})
			if probe.commits.Load() != 0 {
				t.Fatalf("failed finalization committed %d times", probe.commits.Load())
			}
			switch failure {
			case "canceled_before_commit":
				if !probe.updateSeen.Load() {
					t.Fatalf("never reached assistant write before COMMIT: %v", o.runnerErr)
				}
			case "write_locked":
				if busyQuery == "" {
					t.Fatalf("never attempted the final write while locked (first busy SQL=%q): %v", busyQuery, o.runnerErr)
				}
			case "assistant_write_fails":
				if o.runnerErr == nil || !strings.Contains(o.runnerErr.Error(), "ST14 injected assistant write failure") {
					t.Fatalf("assistant-write fault did not reach runner: %v", o.runnerErr)
				}
			case "commit_constraint":
				var count int
				err := d.db.QueryRow("SELECT count(*) FROM st14_child").Scan(&count)
				if probe.attempts.Load() != 1 || count != 0 || err != nil {
					t.Fatalf("expected one rejected commit and no partial rows: attempts=%d rows=%d query=%v runner=%v",
						probe.attempts.Load(), count, err, o.runnerErr)
				}
			}
			o.want(t, "failed", "", 2)
		})
	}
}

// AF-AT39: the driver commits on SQLite, then reports an ambiguous error.
// Resolve through the existing S-T17 readback seam by original request ID.
func TestST14UncertainCommitUsesOriginalRequest(t *testing.T) {
	for _, readFails := range []bool{false, true} {
		t.Run(fmt.Sprintf("readback_error_%t", readFails), func(t *testing.T) {
			d := st14Dialogue(t)
			probe := &st14Probe{commit: func() error { return errors.New("ST14 lost COMMIT acknowledgement") }}
			st14UseProbe(t, d, probe)
			var readIDs []string
			read := d.handler.turns.readStatus
			d.handler.turns.readStatus = func(ctx context.Context, db *sql.DB, id string) (string, error) {
				readIDs = append(readIDs, id)
				if readFails {
					return "", errors.New("ST14 injected readback failure")
				}
				return read(ctx, db, id)
			}
			o := st14Send(t, d, st14MealRequest, st14Search(), st14FinalScript(probe))
			if probe.commits.Load() != 1 || len(readIDs) != 1 || readIDs[0] != o.turn.RequestID {
				t.Fatalf("expected one real COMMIT and readback of original request %s; commits=%d readIDs=%v runner=%v",
					o.turn.RequestID, probe.commits.Load(), readIDs, o.runnerErr)
			}
			o.want(t, "completed", "recommendation", 2)
			if len(o.result.Cards) != 1 || o.result.Cards[0].ID != "n1-v" {
				t.Fatalf("durable result lost after uncertainty: %s", o.turn.Result)
			}
		})
	}
}
