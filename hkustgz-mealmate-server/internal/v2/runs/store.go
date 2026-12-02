package runs

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"

	rt "github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runtime"
	_ "github.com/mattn/go-sqlite3"
)

const applicationID = 1296904753
const schema = `
CREATE TABLE v2_conversation(id TEXT PRIMARY KEY,owner TEXT NOT NULL);
CREATE TABLE v2_run(id TEXT PRIMARY KEY,conversation TEXT NOT NULL REFERENCES v2_conversation(id),client_id TEXT NOT NULL,
 status TEXT NOT NULL CHECK(status IN ('running','completed','cancelled','failed')),
 accepted_rev INTEGER NOT NULL DEFAULT 1,applied_rev INTEGER NOT NULL DEFAULT 0,models INTEGER NOT NULL DEFAULT 0,proposals INTEGER NOT NULL DEFAULT 0,
 value REAL,message_id TEXT NOT NULL DEFAULT '',text TEXT NOT NULL DEFAULT '',error_code TEXT NOT NULL DEFAULT '',UNIQUE(conversation,client_id));
CREATE UNIQUE INDEX v2_one_active ON v2_run(conversation) WHERE status='running';
CREATE TABLE v2_input(run_id TEXT NOT NULL REFERENCES v2_run(id),seq INTEGER NOT NULL,client_id TEXT NOT NULL,ticket TEXT NOT NULL,text TEXT NOT NULL,
 state TEXT NOT NULL,PRIMARY KEY(run_id,seq),UNIQUE(run_id,client_id));
CREATE TABLE v2_model(run_id TEXT NOT NULL REFERENCES v2_run(id),model_no INTEGER NOT NULL,input_rev INTEGER NOT NULL,invocation_id TEXT NOT NULL,http_attempts INTEGER NOT NULL DEFAULT 0,PRIMARY KEY(run_id,model_no));
CREATE TABLE v2_call(run_id TEXT NOT NULL,model_no INTEGER NOT NULL,input_rev INTEGER NOT NULL,invocation_id TEXT NOT NULL,call_id TEXT NOT NULL,tool TEXT NOT NULL,
 FOREIGN KEY(run_id,model_no) REFERENCES v2_model(run_id,model_no));
CREATE TABLE v2_observation(id TEXT PRIMARY KEY,run_id TEXT NOT NULL REFERENCES v2_run(id),input_rev INTEGER NOT NULL,call_id TEXT NOT NULL,value REAL NOT NULL,UNIQUE(run_id,call_id));
CREATE TABLE v2_event(run_id TEXT NOT NULL REFERENCES v2_run(id),seq INTEGER NOT NULL,kind TEXT NOT NULL,data TEXT NOT NULL,PRIMARY KEY(run_id,seq));`

// Open creates a private development database, or reopens an identified Slice 1 database.
// Existing unrelated databases are inspected via a read-only connection before any write.
func Open(path string) (*sql.DB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	u := url.URL{Scheme: "file", Path: abs}
	file, err := os.OpenFile(abs, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	fresh := err == nil
	if fresh {
		if err = file.Close(); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrExist) {
		return nil, err
	} else {
		read, err := sql.Open("sqlite3", u.String()+"?mode=ro")
		if err != nil {
			return nil, err
		}
		var id int
		err = read.QueryRow("PRAGMA application_id").Scan(&id)
		read.Close()
		if err != nil || id != applicationID {
			return nil, errors.New("existing file is not a Slice 1 database")
		}
	}
	db, err := sql.Open("sqlite3", u.String()+"?mode=rw&_foreign_keys=on&_busy_timeout=50&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	err = migrateRuntime(context.Background(), db, fresh)
	if err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}
func transaction(ctx context.Context, db *sql.DB, fn func(*sql.Tx) error) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

type object = map[string]any

func emit(ctx context.Context, tx *sql.Tx, id, kind string, payload object) error {
	var seq int
	var conv string
	if err := tx.QueryRowContext(ctx, `SELECT conversation,(SELECT COALESCE(MAX(seq),0)+1 FROM v2_event WHERE run_id=v2_run.id) FROM v2_run WHERE id=?`, id).Scan(&conv, &seq); err != nil {
		return err
	}
	payload["run_id"] = id
	payload["conversation_id"] = conv
	payload["seq"] = seq
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO v2_event VALUES(?,?,?,?)", id, seq, kind, string(data))
	return err
}
func id() string { return rand.Text() }

type Snapshot struct {
	Recommendation  *RecommendationResult `json:"recommendation_result,omitempty"`
	SettlementPhase string                `json:"settlement_phase,omitempty"`
	Inputs          []InputState          `json:"inputs"`
	MessageID       string                `json:"message_id,omitempty"`
	Text            string                `json:"text,omitempty"`
	HTTPAttempts    int                   `json:"http_attempts"`
	ID              string                `json:"run_id"`
	Conversation    string                `json:"conversation_id"`
	Status          string                `json:"status"`
	Value           *float64              `json:"value,omitempty"`
	Error           string                `json:"error_code,omitempty"`
	Models          int                   `json:"model_calls"`
	Proposals       int                   `json:"tool_proposals"`
}

func (m *Manager) Snapshot(ctx context.Context, owner, id string) (Snapshot, error) {
	var s Snapshot
	var inputJSON []byte
	// A single SQLite statement keeps the Run and its ordered inputs in one snapshot.
	err := m.db.QueryRowContext(ctx, `SELECT r.id,r.conversation,r.status,r.value,r.message_id,r.text,r.error_code,r.models,r.proposals,
		(SELECT COALESCE(sum(http_attempts),0) FROM v2_model WHERE run_id=r.id),
		(SELECT json_group_array(json_object('seq',seq,'state',state) ORDER BY seq) FROM v2_input WHERE run_id=r.id)
		FROM v2_run r JOIN v2_conversation c ON c.id=r.conversation WHERE r.id=? AND c.owner=?`, id, owner).
		Scan(&s.ID, &s.Conversation, &s.Status, &s.Value, &s.MessageID, &s.Text, &s.Error, &s.Models, &s.Proposals, &s.HTTPAttempts, &inputJSON)
	if err != nil {
		return Snapshot{}, err
	}
	if err := json.Unmarshal(inputJSON, &s.Inputs); err != nil {
		return Snapshot{}, err
	}
	for i, input := range s.Inputs {
		s.Inputs[i] = inputState(input.Seq, input.State)
	}
	if s.Status == "running" {
		s.SettlementPhase = m.settlementPhase(owner, id)
	}
	if s.Status == "completed" && s.Value == nil {
		s.Recommendation, err = m.readRecommendationResult(ctx, id)
		if err != nil {
			return Snapshot{}, err
		}
		if s.Recommendation.Text != s.Text {
			return Snapshot{}, rt.Fault("result_integrity")
		}
	}
	return s, nil
}
func (m *Manager) Locate(ctx context.Context, owner, conv, client string) (Snapshot, error) {
	var id string
	err := m.db.QueryRowContext(ctx, `SELECT r.id FROM v2_run r JOIN v2_conversation c ON c.id=r.conversation WHERE c.owner=? AND c.id=? AND r.client_id=?`, owner, conv, client).Scan(&id)
	if err != nil {
		return Snapshot{}, err
	}
	return m.Snapshot(ctx, owner, id)
}
func (m *Manager) Conversation(ctx context.Context, owner string) (string, error) {
	i := id()
	_, err := m.db.ExecContext(ctx, "INSERT INTO v2_conversation VALUES(?,?)", i, owner)
	return i, err
}
func (m *Manager) History(ctx context.Context, owner, conv string) ([]object, error) {
	var ok int
	if err := m.db.QueryRowContext(ctx, "SELECT 1 FROM v2_conversation WHERE id=? AND owner=?", conv, owner).Scan(&ok); err != nil {
		return nil, err
	}
	rows, err := m.db.QueryContext(ctx, `
SELECT h.id,h.seq,h.role,h.text,h.message_id,h.state,h.value
FROM (
 SELECT r.rowid AS turn_no,r.id,i.seq,'user' AS role,i.text,r.id||'-'||i.seq AS message_id,i.state,NULL AS value
 FROM v2_run r JOIN v2_input i ON i.run_id=r.id WHERE conversation=?
 UNION ALL
 SELECT rowid,id,accepted_rev+1,'assistant',text,message_id,'',value
 FROM v2_run WHERE conversation=? AND status='completed'
) h
ORDER BY h.turn_no,h.seq`, conv, conv)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []object{}
	var dining []int
	for rows.Next() {
		var id, role, text, messageID, state string
		var seq int
		var value sql.NullFloat64
		if err := rows.Scan(&id, &seq, &role, &text, &messageID, &state, &value); err != nil {
			return nil, err
		}
		message := object{"run_id": id, "role": role, "text": text, "id": messageID}
		if role == "user" {
			message["input_seq"] = seq
			message["delivery_state"] = inputState(seq, state).Delivery
		} else if !value.Valid {
			dining = append(dining, len(out))
		}
		out = append(out, message)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	for _, i := range dining {
		result, err := m.readRecommendationResult(ctx, out[i]["run_id"].(string))
		if err != nil {
			return nil, err
		}
		if result.Text != out[i]["text"] {
			return nil, rt.Fault("result_integrity")
		}
		out[i]["recommendation_result"] = result
	}
	return out, nil
}

type Event struct {
	Seq  int
	Kind string
	Data string
}

func (m *Manager) Events(ctx context.Context, owner, id string, after int) ([]Event, error) {
	snapshot, err := m.Snapshot(ctx, owner, id)
	if err != nil {
		return nil, err
	}
	rows, err := m.db.QueryContext(ctx, "SELECT seq,kind,data FROM v2_event WHERE run_id=? AND seq>? ORDER BY seq", id, after)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		var e Event
		if err := rows.Scan(&e.Seq, &e.Kind, &e.Data); err != nil {
			return nil, err
		}
		if err := projectLegacyInputEvent(&e); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	for i := range out {
		if err := m.projectCatalogResultEvent(ctx, &out[i], id, snapshot.Recommendation); err != nil {
			return nil, err
		}
	}
	return out, nil
}
func terminal(ctx context.Context, tx *sql.Tx, id, status, code string) error {
	r, err := tx.ExecContext(ctx, "UPDATE v2_run SET status=?,error_code=? WHERE id=? AND status='running'", status, code, id)
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err != nil || n == 0 {
		return err
	}
	if err := promoteCatalogPending(ctx, tx, id); err != nil {
		return err
	}
	if err := transitionInputs(ctx, tx, id, 0, "queued", "undelivered"); err != nil {
		return err
	}
	if err := transitionInputs(ctx, tx, id, 0, "dispatched", "uncertain"); err != nil {
		return err
	}
	if status == "failed" {
		if err := emit(ctx, tx, id, "error", object{"code": code}); err != nil {
			return err
		}
	}
	return emit(ctx, tx, id, "done", object{"status": status})
}

func (l *live) BeginModel(ctx context.Context, inputs []rt.Input, inv string) (step rt.Step, err error) {
	step.Invocation = inv
	err = transaction(ctx, l.m.db, func(tx *sql.Tx) error {
		var prior, accepted, models int
		if err := tx.QueryRowContext(ctx, "SELECT applied_rev,accepted_rev,models FROM v2_run WHERE id=? AND status='running'", l.id).Scan(&prior, &accepted, &models); err != nil {
			return err
		}
		rev := len(inputs)
		if rev < 1 || rev < prior || rev > accepted {
			return rt.Fault("unbound_input")
		}
		for i, input := range inputs {
			var ticket string
			if err := tx.QueryRowContext(ctx, "SELECT ticket FROM v2_input WHERE run_id=? AND seq=? AND state<>'undelivered'", l.id, i+1).Scan(&ticket); err != nil {
				return err
			}
			if input.Seq != i+1 || input.Ticket != ticket {
				return rt.Fault("unbound_input")
			}
		}
		step.ModelNo, step.Rev = models+1, rev
		if step.ModelNo > l.m.config.ModelLimit {
			return rt.Fault("model_budget")
		}
		if _, err := tx.ExecContext(ctx, "UPDATE v2_run SET applied_rev=?,models=? WHERE id=?", rev, step.ModelNo, l.id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO v2_model(run_id,model_no,input_rev,invocation_id) VALUES(?,?,?,?)", l.id, step.ModelNo, rev, inv); err != nil {
			return err
		}
		if err := transitionInputs(ctx, tx, l.id, rev, "queued", "dispatched"); err != nil {
			return err
		}
		return emit(ctx, tx, l.id, "progress", object{"stage": "model_request", "input_rev": rev, "model_no": step.ModelNo})
	})
	return
}
