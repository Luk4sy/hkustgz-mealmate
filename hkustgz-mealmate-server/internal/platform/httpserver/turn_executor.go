package httpserver

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/agent"
	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/conversation"
)

type turnExecutor struct {
	db         *sql.DB
	runner     agent.Runner
	ctx        context.Context
	stop       context.CancelFunc
	admission  sync.RWMutex
	workers    sync.WaitGroup
	timeout    time.Duration
	commit     func(context.Context, *sql.DB, string, json.RawMessage, conversation.MealSearchChange) error
	readStatus func(context.Context, *sql.DB, string) (string, error)
}

func newTurnExecutor(db *sql.DB, run agent.Runner) *turnExecutor {
	ctx, cancel := context.WithCancel(context.Background())
	return &turnExecutor{
		db: db, runner: run, ctx: ctx, stop: cancel, timeout: 30 * time.Second,
		commit: conversation.CompleteWithMealSearch, readStatus: conversation.StatusByRequestID,
	}
}

// Hold admission until a committed pending turn has a tracked worker.
// SQLite's ownership and idempotency checks decide which submission is fresh.
func (e *turnExecutor) submit(ctx context.Context, owner, id, client, text string) (conversation.Turn, <-chan agent.Update, error) {
	return e.submitCard(ctx, owner, id, client, text, nil)
}

func (e *turnExecutor) submitCard(ctx context.Context, owner, id, client, text string, ref *conversation.CardRef) (conversation.Turn, <-chan agent.Update, error) {
	e.admission.RLock()
	defer e.admission.RUnlock()
	if err := e.ctx.Err(); err != nil {
		return conversation.Turn{}, nil, err
	}
	admitCtx, cancel := context.WithCancel(ctx)
	stopOnShutdown := context.AfterFunc(e.ctx, cancel)
	defer cancel()
	defer stopOnShutdown()
	turn, fresh, err := conversation.AcceptWithCard(admitCtx, e.db, owner, id, client, text, ref)
	if err != nil || !fresh {
		return turn, nil, err
	}
	updates := make(chan agent.Update, 64)
	// A slow subscriber can miss the suffix of the live preview. The committed
	// result always carries the complete text. Never stall a turn on network I/O.
	previewEnded := false
	emit := func(update agent.Update) {
		if previewEnded || update.Text == "" || (update.Name != agent.Progress && update.Name != agent.TextDelta) {
			return
		}
		select {
		case <-ctx.Done():
			previewEnded = true
		case updates <- update:
		default:
			previewEnded = true
		}
	}
	e.workers.Go(func() {
		defer close(updates)
		e.execute(agent.Request{CardRef: ref, UserID: owner, ConversationID: id, RequestID: turn.RequestID, UserMessageID: turn.UserMessage, Text: text, Emit: emit})
	})
	return turn, updates, nil
}

func (e *turnExecutor) close() {
	e.stop()
	// An admission that already committed still has to register its worker.
	e.admission.Lock()
	e.admission.Unlock()
	e.workers.Wait()
}

// Recover runner panics inside the worker, outside the HTTP server's panic boundary.
func (e *turnExecutor) invoke(ctx context.Context, in agent.Request) (result json.RawMessage, err error) {
	defer func() {
		if recover() != nil {
			slog.Error("turn runner panicked", "request_id", in.RequestID)
			err = errors.New("turn runner panicked")
		}
	}()
	return e.runner(ctx, in)
}

func (e *turnExecutor) execute(in agent.Request) {
	runCtx, cancel := context.WithTimeout(e.ctx, e.timeout)
	defer cancel()
	var change conversation.MealSearchChange
	in.MealSearchChange = &change
	in.Budget = agent.NewTurnBudget()
	var finalizing sync.Mutex
	var runnerReturned, finalized bool
	var commitErr error
	in.FinalizeTurn = func(ctx context.Context, verify conversation.TurnVerification) error {
		finalizing.Lock()
		defer finalizing.Unlock()
		if runnerReturned || finalized || commitErr != nil {
			return conversation.ErrNotPending
		}
		err := conversation.VerifyAndComplete(ctx, e.db, in.UserID, in.ConversationID, in.RequestID, verify)
		var uncertain *conversation.TurnCommitError
		switch {
		case err == nil:
			finalized = true
		case errors.As(err, &uncertain):
			commitErr = err
		}
		return err
	}
	result, err := e.invoke(runCtx, in)
	// Wait for any tool that was already finalizing when cancellation ended
	// the SDK run, then close the commit capability for this invocation.
	finalizing.Lock()
	runnerReturned = true
	finalizing.Unlock()
	if runCtx.Err() != nil {
		err = runCtx.Err()
	}
	if err == nil && !finalized && commitErr == nil {
		commitErr = e.commit(runCtx, e.db, in.RequestID, result, change)
		if commitErr == nil {
			return
		}
		err = runCtx.Err()
	}

	// Readback and failure cleanup can outlive the run, but share one bound.
	ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	if finalized || commitErr != nil {
		status, readErr := e.readStatus(ctx, e.db, in.RequestID)
		if readErr != nil {
			slog.Error("could not resolve turn commit", "request_id", in.RequestID, "commit_error", commitErr, "error", readErr)
			return
		}
		if finalized || status != "pending" {
			return
		}
	}
	var f conversation.Failure
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		f = conversation.Failure{Code: "model_timeout", Message: "本轮处理超时，可重新提交", Retryable: true}
	case e.ctx.Err() != nil:
		f = conversation.Failure{Code: "server_interrupted", Message: "服务停止，本轮已中断，可重新提交", Retryable: true}
	case commitErr != nil:
		f = conversation.Failure{Code: "conversation_unavailable", Message: "暂时无法保存本轮结果，可重新提交", Retryable: true}
	default:
		f = conversation.Failure{Code: "agent_unavailable", Message: "本轮处理失败，可重新提交", Retryable: true}
	}
	if err := conversation.Fail(ctx, e.db, in.RequestID, f); err != nil && !errors.Is(err, conversation.ErrNotPending) {
		slog.Error("could not persist turn failure", "request_id", in.RequestID, "error", err)
	}
}
