package runs

import (
	"context"
	"database/sql"
	"errors"
	"sync"

	rt "github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runtime"
	"trpc.group/trpc-go/trpc-agent-go/model"
)

// Manager owns a single development service and its workers. HTTP clients only subscribe.
type Manager struct {
	db            *sql.DB
	ctx           context.Context
	stop          context.CancelCauseFunc
	model         model.Model
	config        rt.Config
	mu            sync.Mutex
	pendingStarts map[startKey]*pendingAdmission // protected by mu
	activeMu      sync.RWMutex
	active        map[string]*live
	settlements   map[string]settlementState
	wg            sync.WaitGroup
}
type live struct {
	id                string
	owner             string
	m                 *Manager
	gate              sync.Mutex
	pendingInput      *pendingAdmission   // protected by gate
	catalogIntent     *catalogBoundIntent // written only by the Run tool worker
	catalogUnresolved []catalogPendingClause
	catalogQuestion   *catalogIntentQuestion
	catalogDigest     string
	ctx               context.Context
	session           *rt.Session
	ready             chan struct{}
	cancel            context.CancelCauseFunc
}
type startKey struct{ owner, conversation string }

func NewManager(parent context.Context, db *sql.DB, provider model.Model, c rt.Config) (*Manager, error) {
	if provider == nil {
		return nil, errors.New("development model required")
	}
	ctx, stop := context.WithCancelCause(parent)
	m := &Manager{
		db: db, ctx: ctx, stop: stop, model: provider, config: c.Defaults(),
		active: make(map[string]*live), settlements: make(map[string]settlementState),
		pendingStarts: make(map[startKey]*pendingAdmission),
	}
	err := transaction(ctx, db, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, "SELECT id FROM v2_run WHERE status='running'")
		if err != nil {
			return err
		}
		var ids []string
		for rows.Next() {
			var i string
			if err := rows.Scan(&i); err != nil {
				rows.Close()
				return err
			}
			ids = append(ids, i)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
		for _, i := range ids {
			if err := terminal(ctx, tx, i, "failed", "server_interrupted"); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		stop(err)
		return nil, err
	}
	return m, nil
}
func (m *Manager) Close() {
	m.stop(rt.Fault("service_stopped"))
	m.mu.Lock()
	m.mu.Unlock()
	m.wg.Wait()
}
func (m *Manager) Start(ctx context.Context, owner, conv, client, text string) (Snapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ctx.Err() != nil {
		return Snapshot{}, rt.Fault("service_stopped")
	}
	key := startKey{owner, conv}
	if p := m.pendingStarts[key]; p != nil {
		if err := p.resolve(m.db); err != nil && err != notCommitted {
			return Snapshot{}, err
		}
	}
	rid := id()
	input := rt.Input{Seq: 1, Ticket: id(), Text: text}
	existing := false
	err := admissionTransaction(ctx, m.db, func(tx *sql.Tx) error {
		var owns int
		if err := tx.QueryRowContext(ctx, "SELECT 1 FROM v2_conversation WHERE id=? AND owner=?", conv, owner).Scan(&owns); err != nil {
			return err
		}
		var prev, original string
		err := tx.QueryRowContext(ctx, `SELECT r.id,i.text FROM v2_run r JOIN v2_input i ON i.run_id=r.id AND i.seq=1 WHERE r.conversation=? AND r.client_id=?`, conv, client).Scan(&prev, &original)
		if err == nil {
			if original != text {
				return rt.Fault("id_conflict")
			}
			rid = prev
			existing = true
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		var active int
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM v2_run WHERE conversation=? AND status='running'", conv).Scan(&active); err != nil {
			return err
		}
		if active != 0 {
			return rt.Fault("conversation_busy")
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO v2_run(id,conversation,client_id,status) VALUES(?,?,?,'running')", rid, conv, client); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO v2_input VALUES(?,1,?,?,?,'queued')", rid, client, input.Ticket, text); err != nil {
			return err
		}
		return emit(ctx, tx, rid, "accepted", inputPayload(1, "queued"))
	})
	if err != nil && err != errCommitAck {
		return Snapshot{}, err
	}
	if existing {
		// This read-only replay did not acquire the right to launch a worker.
		snap, readErr := m.Snapshot(ctx, owner, rid)
		if err == errCommitAck && readErr != nil {
			return Snapshot{}, admissionPending
		}
		return snap, readErr
	}
	launch := func() error { return m.launch(owner, rid, input) }
	if err == errCommitAck {
		a := admission{owner: owner, conversation: conv, runID: rid, clientID: client, input: input}
		err = m.confirmAdmission(m.ctx, &m.mu, a, launch, func(p *pendingAdmission) {
			if p == nil {
				delete(m.pendingStarts, key)
			} else {
				m.pendingStarts[key] = p
			}
		})
	} else {
		err = launch()
	}
	if err != nil {
		return Snapshot{}, err
	}
	return m.Snapshot(ctx, owner, rid)
}

// Called once for a new, confirmed admission while m.mu is held.
func (m *Manager) launch(owner, rid string, input rt.Input) error {
	timed, timeout := context.WithTimeout(m.ctx, m.config.Timeout)
	worker, cancel := context.WithCancelCause(timed)
	l := &live{id: rid, owner: owner, m: m, ready: make(chan struct{}), cancel: cancel, ctx: worker}
	session, err := rt.New(m.model, l, m.config)
	if err != nil {
		cancel(err)
		timeout()
		m.endExecution(l, err)
		return err
	}
	l.session = session
	m.activeMu.Lock()
	m.active[rid] = l
	m.activeMu.Unlock()
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		defer timeout()
		defer cancel(nil)
		err := session.Run(worker, owner, rid, input, func() { close(l.ready) })
		if worker.Err() != nil {
			err = context.Cause(worker)
		}
		m.endExecution(l, err)
	}()
	return nil
}

func (m *Manager) find(id string) *live {
	m.activeMu.RLock()
	defer m.activeMu.RUnlock()
	return m.active[id]
}

func (m *Manager) Append(ctx context.Context, owner, rid, client, text string) (InputState, error) {
	l := m.find(rid)
	if l != nil {
		if l.owner != owner {
			return InputState{}, sql.ErrNoRows
		}
		select {
		case <-l.ready:
		case <-ctx.Done():
			return InputState{}, ctx.Err()
		}
		l.gate.Lock()
		defer l.gate.Unlock()
		// Preserve input order if a previous append's COMMIT is still unknown.
		if p := l.pendingInput; p != nil {
			if err := p.resolve(m.db); err != nil && err != notCommitted {
				return InputState{}, err
			}
		}
	}
	phase := m.settlementPhase(owner, rid)
	if phase == phaseRecovering {
		return InputState{}, rt.Fault("settlement_pending")
	}
	readCtx := ctx
	if phase == phaseSettling {
		var cancel context.CancelFunc
		readCtx, cancel = context.WithTimeout(ctx, settlementAttemptTimeout)
		defer cancel()
	}
	snap, err := m.Snapshot(readCtx, owner, rid)
	if err != nil {
		if m.settlementPhase(owner, rid) != "" {
			return InputState{}, rt.Fault("settlement_pending")
		}
		return InputState{}, err
	}
	if snap.SettlementPhase != "" {
		return InputState{}, rt.Fault("settlement_pending")
	}
	var state InputState
	var previous string
	err = m.db.QueryRowContext(ctx, "SELECT seq,state,text FROM v2_input WHERE run_id=? AND client_id=? AND seq>1", rid, client).Scan(&state.Seq, &state.State, &previous)
	if err == nil {
		if previous != text {
			return InputState{}, rt.Fault("id_conflict")
		}
		return inputState(state.Seq, state.State), nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return InputState{}, err
	}
	if snap.Status == "running" && m.settlementPhase(owner, rid) != "" {
		return InputState{}, rt.Fault("settlement_pending")
	}
	if l == nil || snap.Status != "running" || m.find(rid) != l || l.ctx.Err() != nil {
		return InputState{}, rt.Fault("run_closed")
	}
	i := rt.Input{Ticket: id(), Text: text}
	err = admissionTransaction(ctx, m.db, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, "UPDATE v2_run SET accepted_rev=accepted_rev+1 WHERE id=? AND status='running' RETURNING accepted_rev", rid).Scan(&i.Seq); errors.Is(err, sql.ErrNoRows) {
			return rt.Fault("run_closed")
		} else if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO v2_input VALUES(?,?,?,?,?,'queued')", rid, i.Seq, client, i.Ticket, text); err != nil {
			return err
		}
		return emit(ctx, tx, rid, "input_state", inputPayload(i.Seq, "queued"))
	})
	enqueue := func() error {
		if l.ctx.Err() != nil || m.find(rid) != l {
			return rt.Fault("run_closed")
		}
		if err := l.session.Steer(rid, i); err != nil {
			l.cancel(rt.Fault("undelivered"))
			return rt.Fault("undelivered")
		}
		return nil
	}
	switch err {
	case nil:
		err = enqueue()
	case errCommitAck:
		a := admission{owner: owner, conversation: snap.Conversation, runID: rid, clientID: client, input: i}
		err = m.confirmAdmission(l.ctx, &l.gate, a, enqueue, func(p *pendingAdmission) { l.pendingInput = p })
	}
	if err != nil {
		return InputState{}, err
	}
	return inputState(i.Seq, "queued"), nil
}
func (m *Manager) Cancel(ctx context.Context, owner, rid string) (Snapshot, error) {
	// Signal the verified active owner before waiting on a SQLite writer.
	l := m.find(rid)
	if l == nil {
		snap, err := m.Snapshot(ctx, owner, rid)
		if err != nil || snap.Status != "running" {
			return snap, err
		}
		// A persisted Start may still be waiting for a readable receipt. Serialize
		// with launch, then honour cancellation without ever starting that worker.
		m.mu.Lock()
		l = m.find(rid)
		if l == nil {
			defer m.mu.Unlock()
			if p := m.pendingStarts[startKey{owner, snap.Conversation}]; p != nil && p.runID == rid {
				if err := m.cancelRun(ctx, rid, catalogPendingSnapshot{}); err != nil {
					return Snapshot{}, err
				}
				p.discard()
			}
			return m.Snapshot(ctx, owner, rid)
		}
		m.mu.Unlock()
	}
	if l.owner != owner {
		return Snapshot{}, sql.ErrNoRows
	}
	l.cancel(rt.Fault("user_cancelled"))
	l.gate.Lock()
	defer l.gate.Unlock()
	if m.find(rid) != l {
		return m.Snapshot(ctx, owner, rid)
	}
	if err := m.cancelRun(ctx, rid, l.catalogPendingOnTermination()); err != nil {
		return Snapshot{}, err
	}
	return m.Snapshot(ctx, owner, rid)
}

func (m *Manager) cancelRun(ctx context.Context, rid string, pending catalogPendingSnapshot) error {
	return transaction(ctx, m.db, func(tx *sql.Tx) error {
		if err := terminal(ctx, tx, rid, "cancelled", "user_cancelled"); err != nil {
			return err
		}
		return pending.persist(ctx, tx, rid)
	})
}
