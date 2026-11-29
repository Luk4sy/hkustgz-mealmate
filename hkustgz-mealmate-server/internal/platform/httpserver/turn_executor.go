package httpserver

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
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

type turnStream struct {
	updates <-chan agent.Update
	price   *pricePublication
}

type priceStreamOutcome struct {
	status                             string
	terminal                           string
	committedDeltaAttempted            bool
	committedDeltaWritten              bool
	terminalAttempted, terminalWritten bool
	doneAttempted, doneWritten         bool
}

// A fresh card turn owns this record until its worker and HTTP stream finish.
// Either can end first, including when the client disconnects before SQL runs.
type pricePublication struct {
	mu                             sync.Mutex
	requestID, assistantMessageID  string
	observations                   []string
	selected                       map[string]bool
	commitResult, persistedStatus  string
	workerFinished, streamFinished bool
	stream                         priceStreamOutcome
}

func (p *pricePublication) observe(id string, selected bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if selected {
		if p.selected == nil {
			p.selected = make(map[string]bool)
		}
		p.selected[id] = true
	}
	if !slices.Contains(p.observations, id) {
		p.observations = append(p.observations, id)
	}
}

func (p *pricePublication) finishWorker(commit, status string) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.commitResult, p.persistedStatus, p.workerFinished = commit, status, true
	p.logIfFinished()
}

func (p *pricePublication) finishStream(outcome priceStreamOutcome) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stream, p.streamFinished = outcome, true
	p.logIfFinished()
}

func (p *pricePublication) logIfFinished() {
	if !p.workerFinished || !p.streamFinished {
		return
	}
	status := p.persistedStatus
	if p.stream.status != "" {
		status = p.stream.status
	}
	for _, id := range p.observations {
		adoptedID := ""
		if p.selected[id] && status == "completed" && (p.commitResult == "committed" || p.commitResult == "recovered_completed") {
			adoptedID = id
		}
		slog.Info("result_publication", "phase", "result_publication",
			"request_id", p.requestID, "assistant_message_id", p.assistantMessageID,
			"observation_id", id, "adopted_observation_id", adoptedID,
			"commit_result", p.commitResult, "persisted_status", status, "status", status,
			"sse_committed_delta_attempted", p.stream.committedDeltaAttempted,
			"sse_committed_delta_written", p.stream.committedDeltaWritten,
			"sse_terminal_event", p.stream.terminal, "sse_terminal_attempted", p.stream.terminalAttempted,
			"sse_terminal_written", p.stream.terminalWritten, "sse_done_attempted", p.stream.doneAttempted,
			"sse_done_written", p.stream.doneWritten)
	}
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
	turn, stream, err := e.submitCard(ctx, owner, id, client, text, nil)
	if stream == nil {
		return turn, nil, err
	}
	return turn, stream.updates, err
}

func (e *turnExecutor) submitCard(ctx context.Context, owner, id, client, text string, ref *conversation.CardRef) (conversation.Turn, *turnStream, error) {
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
	stream := &turnStream{updates: updates, price: &pricePublication{requestID: turn.RequestID, assistantMessageID: turn.AssistantMessage}}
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
		e.execute(agent.Request{CardRef: ref, UserID: owner, ConversationID: id, RequestID: turn.RequestID, Text: text, Emit: emit}, stream.price)
	})
	return turn, stream, nil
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

func (e *turnExecutor) execute(in agent.Request, price *pricePublication) {
	runCtx, cancel := context.WithTimeout(e.ctx, e.timeout)
	defer cancel()
	commitResult, persistedStatus := "not_attempted", "unknown"
	if price != nil {
		in.PriceObservation = price.observe
		defer func() { price.finishWorker(commitResult, persistedStatus) }()
	}
	var change conversation.MealSearchChange
	in.MealSearchChange = &change
	in.Budget = agent.NewTurnBudget()
	result, err := e.invoke(runCtx, in)
	if runCtx.Err() != nil {
		err = runCtx.Err()
	}
	var commitErr error
	if err == nil {
		commitErr = e.commit(runCtx, e.db, in.RequestID, result, change)
		if commitErr == nil {
			commitResult, persistedStatus = "committed", "completed"
			return
		}
		commitResult = "failed"
		err = runCtx.Err()
	}

	// Readback and failure cleanup can outlive the run, but share one bound.
	ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	if commitErr != nil {
		status, readErr := e.readStatus(ctx, e.db, in.RequestID)
		if readErr != nil {
			commitResult = "unknown"
			slog.Error("could not resolve turn commit", "request_id", in.RequestID, "commit_error", commitErr, "error", readErr)
			return
		}
		if status != "pending" {
			persistedStatus = status
			if status == "completed" {
				commitResult = "recovered_completed"
			}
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
	if err := conversation.Fail(ctx, e.db, in.RequestID, f); err == nil {
		persistedStatus = "failed"
	} else if !errors.Is(err, conversation.ErrNotPending) {
		slog.Error("could not persist turn failure", "request_id", in.RequestID, "error", err)
	}
}
