package runs

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"sync"
	"time"

	rt "github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runtime"
)

var errCommitAck = errors.New("admission COMMIT outcome needs verification")

const (
	admissionPending = rt.Fault("admission_pending")
	notCommitted     = rt.Fault("commit_failed")
)

// Pin the writer until its outcome is known. On a COMMIT error retire that
// physical connection before readback, even with the development pool size of one.
func admissionTransaction(ctx context.Context, db *sql.DB, write func(*sql.Tx) error) error {
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := write(tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		// database/sql can return a cancelled context before attempting Commit.
		_ = tx.Rollback()
		_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		return errCommitAck
	}
	return nil
}

type admission struct {
	owner, conversation, runID, clientID string
	input                                rt.Input
}

// Read the Run, input identity and public acceptance event in one snapshot.
// An incomplete or mismatched record authorizes no action. No client can
// supply the server-issued ticket that distinguishes this attempted write.
func (a admission) verify(ctx context.Context, db *sql.DB) error {
	kind := "input_state"
	if a.input.Seq == 1 {
		kind = "accepted"
	}
	var owner, conv, initialClient, status string
	var revision, events int
	var client, ticket, text sql.NullString
	var usedClient, awaitingDispatch bool
	err := db.QueryRowContext(ctx, `SELECT c.owner,r.conversation,r.client_id,r.status,r.accepted_rev,i.client_id,i.ticket,i.text,
		EXISTS(SELECT 1 FROM v2_input WHERE run_id=r.id AND client_id=?),
		(SELECT count(*) FROM v2_event WHERE run_id=r.id AND kind=?
			AND json_extract(data,'$.input_seq')=? AND json_extract(data,'$.delivery_state')='accepted'
			AND json_extract(data,'$.run_id')=r.id AND json_extract(data,'$.conversation_id')=r.conversation),
		COALESCE(i.state='queued' AND r.applied_rev<i.seq AND (i.seq>1 OR r.models=0),0)
		FROM v2_run r LEFT JOIN v2_conversation c ON c.id=r.conversation
		LEFT JOIN v2_input i ON i.run_id=r.id AND i.seq=? WHERE r.id=?`,
		a.clientID, kind, a.input.Seq, a.input.Seq, a.runID).
		Scan(&owner, &conv, &initialClient, &status, &revision, &client, &ticket, &text, &usedClient, &events, &awaitingDispatch)
	if errors.Is(err, sql.ErrNoRows) && a.input.Seq == 1 {
		return notCommitted
	}
	if err != nil || owner != a.owner || conv != a.conversation {
		return admissionPending
	}
	if a.input.Seq > 1 && revision < a.input.Seq && !client.Valid && !usedClient && events == 0 {
		return notCommitted
	}
	if revision != a.input.Seq || (a.input.Seq == 1 && initialClient != a.clientID) ||
		!client.Valid || client.String != a.clientID || !ticket.Valid || ticket.String != a.input.Ticket ||
		!text.Valid || text.String != a.input.Text || events != 1 {
		return admissionPending
	}
	if status != "running" {
		return rt.Fault("run_closed")
	}
	if !awaitingDispatch {
		return admissionPending
	}
	return nil
}

// Only the originating admission owns the still-unperformed launch/enqueue.
// Replays and background retries resolve it under the same Start or live gate.
// Consume it before activation: an enqueue needs no subsequent ledger write.
type pendingAdmission struct {
	admission
	ctx      context.Context
	done     chan struct{}
	activate func() error
	forget   func()
}

func (p *pendingAdmission) discard() {
	p.forget()
	close(p.done)
}

func (p *pendingAdmission) resolve(db *sql.DB) error {
	select {
	case <-p.done:
		return nil // Another caller resolved or cancelled it under the gate.
	default:
	}
	check, cancel := context.WithTimeout(p.ctx, settlementAttemptTimeout)
	err := p.verify(check, db)
	cancel()
	if p.ctx.Err() != nil {
		err = context.Cause(p.ctx)
	}
	if err == admissionPending {
		return err
	}
	p.discard()
	if err != nil {
		return err
	}
	return p.activate()
}

func (m *Manager) confirmAdmission(ctx context.Context, gate *sync.Mutex, a admission, activate func() error, remember func(*pendingAdmission)) error {
	p := &pendingAdmission{
		admission: a, ctx: ctx, done: make(chan struct{}), activate: activate,
		forget: func() { remember(nil) },
	}
	if err := p.resolve(m.db); err != admissionPending {
		return err
	}
	remember(p)
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		for delay := 25 * time.Millisecond; ; delay = min(delay*2, time.Second) {
			select {
			case <-p.done:
				return
			case <-ctx.Done():
			case <-time.After(delay):
			}
			gate.Lock()
			err := p.resolve(m.db)
			gate.Unlock()
			if err != admissionPending {
				return
			}
		}
	}()
	return admissionPending
}
