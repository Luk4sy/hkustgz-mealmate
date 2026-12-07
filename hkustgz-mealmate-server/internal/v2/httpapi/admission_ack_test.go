package httpapi_test

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runs"
	rt "github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runtime"
	"trpc.group/trpc-go/trpc-agent-go/model"
)

const (
	startTrigger  = "CREATE TRIGGER mark_admission AFTER INSERT ON v2_run BEGIN SELECT tag_commit(NEW.id); END;"
	appendTrigger = "CREATE TRIGGER mark_admission AFTER INSERT ON v2_input WHEN NEW.seq=2 BEGIN SELECT tag_commit(NEW.run_id); END;"
	startBody     = `{"client_message_id":"req","text":"calculate"}`
	appendBody    = `{"client_input_id":"extra","text":"try again"}`
)

// A deferred FK forces the real SQLite Commit (after all INSERTs and events)
// to roll back. The same driver barrier exposes the absence to the observer.
func rejectCommit(tableAndWhen string) string {
	return `CREATE TABLE parent(id INTEGER PRIMARY KEY);
CREATE TABLE child(id INTEGER REFERENCES parent(id) DEFERRABLE INITIALLY DEFERRED);
CREATE TRIGGER reject_admission AFTER INSERT ON ` + tableAndWhen + ` BEGIN INSERT INTO child VALUES(42); END;`
}

type postResult struct {
	status int
	body   object
	retry  string
	err    error
}

func postAsync(f *fixture, path, body string) <-chan postResult {
	done := make(chan postResult, 1)
	go func() {
		req, err := http.NewRequest(http.MethodPost, f.url+path, strings.NewReader(body))
		if err != nil {
			done <- postResult{err: err}
			return
		}
		req.Header.Set("Authorization", "Bearer test-token")
		req.Header.Set("Content-Type", "application/json")
		resp, err := f.client.Do(req)
		if err != nil {
			done <- postResult{err: err}
			return
		}
		defer resp.Body.Close()
		result := postResult{status: resp.StatusCode, retry: resp.Header.Get("Retry-After")}
		result.err = json.NewDecoder(resp.Body).Decode(&result.body)
		done <- result
	}()
	return done
}

func (r postResult) expect(t *testing.T, status int, code string) {
	t.Helper()
	if r.err != nil || r.status != status || (code != "" && r.body["code"] != code) {
		t.Fatalf("got HTTP %d %v (%v), want %d %s", r.status, r.body, r.err, status, code)
	}
}

func integer(t *testing.T, db *sql.DB, want int, query string, args ...any) {
	t.Helper()
	var got int
	if err := db.QueryRow(query, args...).Scan(&got); err != nil || got != want {
		t.Fatalf("%s: got %d, want %d, err=%v", query, got, want, err)
	}
}

func independentRead(t *testing.T, p *ackConnector) {
	t.Helper()
	if receive(t, p.reader) == p.writer.Load() {
		t.Fatal("application readback reused the physical connection that lost the acknowledgement")
	}
}

func databaseFile(t *testing.T, db *sql.DB) string {
	t.Helper()
	var path string
	if err := db.QueryRow("SELECT file FROM pragma_database_list WHERE name='main'").Scan(&path); err != nil {
		t.Fatal(err)
	}
	return path
}

// Mutate only the deliberately inconsistent receipt in the temporary fixture,
// independently of the writer still held at the driver barrier.
func alterReceipt(t *testing.T, observer *sql.DB, query string, args ...any) {
	t.Helper()
	writer, err := sql.Open("sqlite3", databaseFile(t, observer)+"?mode=rw")
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	result, err := writer.Exec(query, args...)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}

func TestRuntimeE8StartCommitAcknowledgementLost(t *testing.T) {
	for _, scenario := range []string{"committed", "rolled_back", "read_unavailable", "inconsistent_event", "cancel_before_launch", "shutdown_during_read_outage"} {
		t.Run(scenario, func(t *testing.T) {
			m := newModel()
			trigger := startTrigger
			if scenario == "rolled_back" {
				trigger += rejectCommit("v2_run")
			}
			f, observer, p, release := setupAck(t, m, rt.WithDevelopmentCalculator(rt.Config{}), trigger)
			defer release()
			p.readOutage.Store(scenario == "read_unavailable" || scenario == "cancel_before_launch" || scenario == "shutdown_during_read_outage")
			path := "/conversations/" + f.conversation + "/runs"
			reply := postAsync(f, path, startBody)
			f.id = receive(t, p.committed)
			rows := 1
			if scenario == "rolled_back" {
				rows = 0
			}
			if (p.nativeErr != nil) != (rows == 0) {
				t.Fatalf("native COMMIT: %v", p.nativeErr)
			}
			integer(t, observer, rows, "SELECT count(*) FROM v2_run WHERE id=? AND conversation=? AND client_id='req' AND status='running'", f.id, f.conversation)
			integer(t, observer, rows, "SELECT count(*) FROM v2_input WHERE run_id=? AND seq=1 AND client_id='req' AND text='calculate'", f.id)
			integer(t, observer, rows, "SELECT count(*) FROM v2_event WHERE run_id=? AND kind='accepted'", f.id)
			if m.count.Load() != 0 {
				t.Fatal("worker started before confirmation")
			}
			const setEventSeq = "UPDATE v2_event SET data=json_set(data,'$.input_seq',?) WHERE run_id=? AND kind='accepted'"
			if scenario == "inconsistent_event" {
				alterReceipt(t, observer, setEventSeq, 42, f.id)
			}
			release()
			r := receive(t, reply)
			switch scenario {
			case "rolled_back":
				r.expect(t, 503, "commit_failed")
				independentRead(t, p)
				f.manager.Close()
				if m.count.Load() != 0 {
					t.Fatal("uncommitted worker executed")
				}
				return
			case "read_unavailable", "inconsistent_event", "cancel_before_launch", "shutdown_during_read_outage":
				r.expect(t, 503, "admission_pending")
				independentRead(t, p)
				if r.retry == "" || m.count.Load() != 0 {
					t.Fatalf("unconfirmed start: %+v, calls=%d", r, m.count.Load())
				}
				receive(t, postAsync(f, path, startBody)).expect(t, 503, "admission_pending")
				if scenario == "cancel_before_launch" {
					if got := f.json(t, "POST", "/runs/"+f.id+"/cancel", "{}", 200); got["status"] != "cancelled" {
						t.Fatalf("cancelled before launch: %v", got)
					}
					p.readOutage.Store(false)
					f.end(t, "cancelled")
					replay := f.json(t, "POST", path, startBody, 202)
					if replay["run_id"] != f.id || replay["status"] != "cancelled" || m.count.Load() != 0 {
						t.Fatal(replay, m.count.Load())
					}
					assertInputViews(t, f, "undelivered")
					return
				}
				if scenario == "shutdown_during_read_outage" {
					file := databaseFile(t, observer)
					closed := make(chan struct{})
					go func() { f.manager.Close(); close(closed) }()
					receive(t, closed)
					db, err := runs.Open(file)
					if err != nil {
						t.Fatal(err)
					}
					defer db.Close()
					restarted, err := runs.NewManager(t.Context(), db, m, rt.WithDevelopmentCalculator(rt.Config{}))
					if err != nil {
						t.Fatal(err)
					}
					defer restarted.Close()
					s, err := restarted.Start(t.Context(), "local-developer", f.conversation, "req", "calculate")
					if err != nil || s.ID != f.id || s.Status != "failed" || s.Error != "server_interrupted" || m.count.Load() != 0 {
						t.Fatal(s, err, m.count.Load())
					}
					integer(t, observer, 1, "SELECT count(*) FROM v2_event WHERE kind='done'")
					return
				}
				if scenario == "inconsistent_event" {
					alterReceipt(t, observer, setEventSeq, 1, f.id)
				}
				p.readOutage.Store(false)
			default:
				r.expect(t, 202, "")
				if r.body["run_id"] != f.id {
					t.Fatal(r.body)
				}
				independentRead(t, p)
			}
			// A recovery after an outage must also make progress without a client retry.
			first := receive(t, m.requests)
			for _, ch := range []<-chan postResult{postAsync(f, path, startBody), postAsync(f, path, startBody)} {
				replay := receive(t, ch)
				replay.expect(t, 202, "")
				if replay.body["run_id"] != f.id {
					t.Fatal(replay)
				}
			}
			if f.json(t, "POST", path, `{"client_message_id":"req","text":"other"}`, 409)["code"] != "id_conflict" {
				t.Fatal("start id conflict lost")
			}
			// Supply one trusted calculator observation as a fixture so the real
			// finish tool can complete in exactly one logical model request.
			if _, err := f.db.Exec("INSERT INTO v2_observation VALUES('fixture',?,1,'fixture-call',12)", f.id); err != nil {
				t.Fatal(err)
			}
			first.send(finish("finish", object{"obs_id": "fixture"}))
			s := f.end(t, "completed")
			replay := f.json(t, "POST", path, startBody, 202)
			if replay["run_id"] != f.id || replay["status"] != "completed" || s["value"] != 12.0 || m.count.Load() != 1 {
				t.Fatal(s, replay, m.count.Load())
			}
			assertInputViews(t, f, "response_received")
			integer(t, observer, 1, "SELECT count(*) FROM v2_run")
			integer(t, observer, 1, "SELECT count(*) FROM v2_input")
			integer(t, observer, 1, "SELECT count(*) FROM v2_event WHERE kind='accepted'")
			integer(t, observer, 1, "SELECT count(DISTINCT invocation_id) FROM v2_model")
		})
	}
}

func checkEnvelope(t *testing.T, q request, seq, want int, ticket string) {
	t.Helper()
	count := 0
	for _, msg := range q.messages {
		if msg.Role != model.RoleUser {
			continue
		}
		var i rt.Input
		if err := json.Unmarshal([]byte(msg.Content), &i); err != nil {
			t.Fatal(err)
		}
		if i.Seq == seq {
			count++
			if i.Ticket != ticket || i.Text != "try again" {
				t.Fatal(i)
			}
		}
	}
	if count != want {
		t.Fatalf("model request contained %d copies of input %d, want %d", count, seq, want)
	}
}

func TestRuntimeE9AppendCommitAcknowledgementLost(t *testing.T) {
	for _, scenario := range []string{"committed", "rolled_back", "read_unavailable", "mismatched_ticket", "shutdown_during_read_outage", "ledger_fails_after_enqueue"} {
		t.Run(scenario, func(t *testing.T) {
			m := newModel()
			trigger := appendTrigger
			if scenario == "rolled_back" {
				trigger += rejectCommit("v2_input WHEN NEW.seq=2")
			}
			f, observer, p, release := setupAck(t, m, rt.WithDevelopmentCalculator(rt.Config{}), trigger)
			defer release()
			f.start(t)
			first := receive(t, m.requests)
			p.readOutage.Store(scenario == "read_unavailable" || scenario == "shutdown_during_read_outage")
			path := "/runs/" + f.id + "/inputs"
			reply := postAsync(f, path, appendBody)
			if id := receive(t, p.committed); id != f.id {
				t.Fatal(id)
			}
			want := 1
			if scenario == "rolled_back" {
				want = 0
			}
			if (p.nativeErr != nil) != (want == 0) {
				t.Fatalf("native COMMIT: %v", p.nativeErr)
			}
			integer(t, observer, want, "SELECT count(*) FROM v2_input WHERE run_id=? AND client_id='extra' AND seq=2 AND text='try again' AND state='queued'", f.id)
			integer(t, observer, 1+want, "SELECT accepted_rev FROM v2_run WHERE id=?", f.id)
			integer(t, observer, 1, "SELECT applied_rev FROM v2_run WHERE id=?", f.id)
			ticket := ""
			if want == 1 {
				if err := observer.QueryRow("SELECT ticket FROM v2_input WHERE run_id=? AND seq=2", f.id).Scan(&ticket); err != nil || ticket == "" {
					t.Fatal(ticket, err)
				}
			}
			const setTicket = "UPDATE v2_input SET ticket=? WHERE run_id=? AND seq=2"
			if scenario == "mismatched_ticket" {
				alterReceipt(t, observer, setTicket, "another-ticket", f.id)
			}
			release()
			r := receive(t, reply)
			if scenario == "rolled_back" {
				r.expect(t, 503, "commit_failed")
				independentRead(t, p)
				first.send(call("calc", "calculator", add))
				next := receive(t, m.requests)
				checkEnvelope(t, next, 2, 0, "")
				next.send(finish("finish", next.obs(t, "calc")))
				f.end(t, "completed")
				assertInputViews(t, f, "response_received")
				return
			}
			if scenario == "read_unavailable" || scenario == "mismatched_ticket" || scenario == "shutdown_during_read_outage" {
				r.expect(t, 503, "admission_pending")
				if r.retry == "" {
					t.Fatal("missing Retry-After")
				}
				independentRead(t, p)
				receive(t, postAsync(f, path, appendBody)).expect(t, 503, "admission_pending")
				receive(t, postAsync(f, path, `{"client_input_id":"later","text":"other"}`)).expect(t, 503, "admission_pending")
				integer(t, observer, 2, "SELECT accepted_rev FROM v2_run WHERE id=?", f.id)
				if scenario == "shutdown_during_read_outage" {
					closed := make(chan struct{})
					go func() { f.manager.Close(); close(closed) }()
					receive(t, closed)
					receive(t, m.cancelled)
					f.end(t, "failed")
					assertInputViews(t, f, "uncertain", "undelivered")
					if replay := f.json(t, "POST", path, appendBody, 202); replay["seq"] != 2.0 || replay["delivery_state"] != "undelivered" || m.count.Load() != 1 {
						t.Fatal(replay, m.count.Load())
					}
					return
				}
				if scenario == "mismatched_ticket" {
					alterReceipt(t, observer, setTicket, ticket, f.id)
				}
				p.readOutage.Store(false)
			} else {
				r.expect(t, 202, "")
				independentRead(t, p)
				if r.body["seq"] != 2.0 || r.body["delivery_state"] != "accepted" {
					t.Fatal(r.body)
				}
			}
			// Replays while the first model request is still held may only
			// report accepted. All share the same ticket and queue insertion.
			replayA, replayB := postAsync(f, path, appendBody), postAsync(f, path, appendBody)
			for _, ch := range []<-chan postResult{replayA, replayB} {
				replayed := receive(t, ch)
				replayed.expect(t, 202, "")
				if replayed.body["seq"] != 2.0 || replayed.body["delivery_state"] != "accepted" {
					t.Fatal(replayed.body)
				}
			}
			if scenario == "ledger_fails_after_enqueue" {
				if _, err := f.db.Exec(`CREATE TRIGGER fail_dispatch BEFORE UPDATE OF state ON v2_input WHEN NEW.seq=2 AND NEW.state='dispatched' BEGIN SELECT RAISE(ABORT,'unavailable'); END`); err != nil {
					t.Fatal(err)
				}
			}
			first.send(call("calc", "calculator", add))
			if scenario == "ledger_fails_after_enqueue" {
				f.end(t, "failed")
				assertInputViews(t, f, "response_received", "undelivered")
				if replay := f.json(t, "POST", path, appendBody, 202); replay["seq"] != 2.0 || replay["delivery_state"] != "undelivered" || m.count.Load() != 1 {
					t.Fatal(replay, m.count.Load())
				}
				return
			}
			next := receive(t, m.requests)
			checkEnvelope(t, next, 2, 1, ticket)
			assertInputViews(t, f, "response_received", "dispatched")
			replay := f.json(t, "POST", path, appendBody, 202)
			if replay["seq"] != 2.0 || replay["delivery_state"] != "dispatched" {
				t.Fatal(replay)
			}
			if f.json(t, "POST", path, `{"client_input_id":"extra","text":"different"}`, 409)["code"] != "id_conflict" {
				t.Fatal("input id conflict lost")
			}
			next.send(call("calc2", "calculator", add))
			last := receive(t, m.requests)
			checkEnvelope(t, last, 2, 1, ticket)
			last.send(finish("finish", last.obs(t, "calc2")))
			s := f.end(t, "completed")
			assertInputViews(t, f, "response_received", "response_received")
			if replay := f.json(t, "POST", path, appendBody, 202); replay["seq"] != 2.0 || replay["delivery_state"] != "response_received" || s["value"] != 12.0 {
				t.Fatal(s, replay)
			}
			if got := inputTransitions(t, f)[2]; !slices.Equal(got, []string{"accepted", "dispatched", "response_received"}) {
				t.Fatal(got)
			}
			integer(t, observer, 1, "SELECT count(*) FROM v2_input WHERE run_id=? AND client_id='extra'", f.id)
			integer(t, observer, 2, "SELECT accepted_rev FROM v2_run WHERE id=?", f.id)
			integer(t, observer, 1, "SELECT count(*) FROM v2_event WHERE run_id=? AND kind='done'", f.id)
		})
	}
}
