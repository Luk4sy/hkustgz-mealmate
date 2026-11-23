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
	db        *sql.DB
	runner    agent.Runner
	ctx       context.Context
	stop      context.CancelFunc
	admission sync.RWMutex
	workers   sync.WaitGroup
}

func newTurnExecutor(db *sql.DB, run agent.Runner) *turnExecutor {
	ctx, cancel := context.WithCancel(context.Background())
	return &turnExecutor{db: db, runner: run, ctx: ctx, stop: cancel}
}

// Hold admission until a committed pending turn has a tracked worker.
// SQLite's ownership and idempotency checks decide which submission is fresh.
func (e *turnExecutor) submit(ctx context.Context, owner, id, client, text string) (conversation.Turn, <-chan agent.Update, error) {
	e.admission.RLock()
	defer e.admission.RUnlock()
	if err := e.ctx.Err(); err != nil {
		return conversation.Turn{}, nil, err
	}
	turn, fresh, err := conversation.Accept(ctx, e.db, owner, id, client, text)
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
		e.execute(agent.Request{UserID: owner, ConversationID: id, RequestID: turn.RequestID, Text: text, Emit: emit})
	})
	return turn, updates, nil
}

func (e *turnExecutor) close() {
	e.admission.Lock()
	e.stop()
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
	runCtx, cancel := context.WithTimeout(e.ctx, 30*time.Second)
	var change conversation.MealSearchChange
	in.MealSearchChange = &change
	result, err := e.invoke(runCtx, in)
	if runCtx.Err() != nil {
		err = runCtx.Err()
	}
	cancel()
	var f conversation.Failure
	switch {
	case err == nil:
		ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
		err = conversation.CompleteWithMealSearch(ctx, e.db, in.RequestID, result, change)
		stop()
		if err == nil || errors.Is(err, conversation.ErrNotPending) {
			return
		}
		f = conversation.Failure{Code: "conversation_unavailable", Message: "暂时无法保存本轮结果，可重新提交", Retryable: true}
	case errors.Is(err, context.DeadlineExceeded):
		f = conversation.Failure{Code: "model_timeout", Message: "本轮处理超时，可重新提交", Retryable: true}
	case e.ctx.Err() != nil:
		f = conversation.Failure{Code: "server_interrupted", Message: "服务停止，本轮已中断，可重新提交", Retryable: true}
	default:
		f = conversation.Failure{Code: "agent_unavailable", Message: "本轮处理失败，可重新提交", Retryable: true}
	}
	ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	if err := conversation.Fail(ctx, e.db, in.RequestID, f); err != nil && !errors.Is(err, conversation.ErrNotPending) {
		slog.Error("could not persist turn failure", "request_id", in.RequestID, "error", err)
	}
}
