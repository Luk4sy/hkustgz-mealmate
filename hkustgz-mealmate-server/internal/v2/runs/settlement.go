package runs

import (
	"context"
	"database/sql"
	"slices"
	"time"

	rt "github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runtime"
)

const (
	phaseSettling            = "settling"
	phaseRecovering          = "recovering"
	settlementAttemptTimeout = 250 * time.Millisecond
)

type settlementState struct {
	owner, phase string
}

func (m *Manager) settlementPhase(owner, id string) string {
	m.activeMu.RLock()
	defer m.activeMu.RUnlock()
	state := m.settlements[id]
	if state.owner == owner {
		return state.phase
	}
	return ""
}

type catalogPendingSnapshot struct {
	owner, digest string
	additions     []catalogPendingClause
}

func (l *live) catalogPendingOnTermination() catalogPendingSnapshot {
	// Failure cannot spend an uncommitted release, even within the same
	// input revision. Retain only additions sourced to this Run.
	pending := slices.Clone(l.catalogUnresolved)
	if intent := l.catalogIntent; intent != nil {
		pending = mergeCatalogPending(pending, intent.pendingBefore)
		pending = mergeCatalogPending(pending, intent.pending)
	}
	pending = slices.DeleteFunc(pending, func(c catalogPendingClause) bool { return c.RunID != l.id })
	return catalogPendingSnapshot{l.owner, l.catalogDigest, pending}
}

func (p catalogPendingSnapshot) persist(ctx context.Context, tx *sql.Tx, runID string) error {
	if len(p.additions) == 0 {
		return nil
	}
	// Recovery needs only the persisted Run identity and the validated
	// additions. It can outlive the worker and the SDK session.
	owner := live{id: runID, owner: p.owner}
	return owner.saveTerminatedCatalogPending(ctx, tx, p.digest, p.additions)
}

// Hand off the intended terminal outcome and validated pending clauses.
// The recovery job has no reference to the SDK session or worker context.
func (m *Manager) endExecution(l *live, cause error) {
	l.gate.Lock()
	pending := l.catalogPendingOnTermination()
	m.activeMu.Lock()
	delete(m.active, l.id)
	m.settlements[l.id] = settlementState{l.owner, phaseSettling}
	m.activeMu.Unlock()
	l.gate.Unlock()
	// The SDK or a tool can report success. Only the original durable row
	// establishes completion; if it is still running, no finish was committed.
	status, code := "failed", "missing_finish"
	if cause != nil {
		code = rt.Code(cause)
	}
	if code == "user_cancelled" {
		status = "cancelled"
	}
	m.wg.Add(1)
	go m.settle(l.id, l.owner, status, code, pending)
}

func (m *Manager) settle(id, owner, status, code string, pending catalogPendingSnapshot) {
	defer m.wg.Done()
	defer func() {
		m.activeMu.Lock()
		delete(m.settlements, id)
		m.activeMu.Unlock()
	}()
	// Allow one bounded cleanup even on graceful shutdown. Subsequent recovery
	// belongs to the service lifetime. Startup recovers a still-running row.
	parent := context.WithoutCancel(m.ctx)
	for delay := 25 * time.Millisecond; ; delay = min(delay*2, time.Second) {
		ctx, cancel := context.WithTimeout(parent, settlementAttemptTimeout)
		err := transaction(ctx, m.db, func(tx *sql.Tx) error {
			var prior string
			if err := tx.QueryRowContext(ctx, "SELECT status FROM v2_run WHERE id=?", id).Scan(&prior); err != nil {
				return err
			}
			if prior != "running" {
				return nil
			}
			if err := terminal(ctx, tx, id, status, code); err != nil {
				return err
			}
			return pending.persist(ctx, tx, id)
		})
		cancel()
		if err == nil {
			return
		}
		m.activeMu.Lock()
		m.settlements[id] = settlementState{owner, phaseRecovering}
		m.activeMu.Unlock()
		select {
		case <-m.ctx.Done():
			return
		case <-time.After(delay):
		}
		parent = m.ctx
	}
}
