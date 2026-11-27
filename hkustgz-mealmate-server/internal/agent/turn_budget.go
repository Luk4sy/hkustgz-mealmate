package agent

import (
	"context"
	"errors"
	"sync"
)

var errTurnBudget = errors.New("turn execution budget exhausted")

type budgetKind int

const (
	budgetModel budgetKind = iota
	budgetTool
	budgetReselect
)

var turnLimits = [...]int{budgetModel: 6, budgetTool: 4, budgetReselect: 1}

// TurnBudget is owned by one accepted turn and shared by every SDK attempt.
type TurnBudget struct {
	mu   sync.Mutex
	used [3]int
}

func NewTurnBudget() *TurnBudget { return &TurnBudget{} }

func (b *TurnBudget) reserve(ctx context.Context, kind budgetKind) error {
	if err := ctx.Err(); err != nil || b == nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if b.used[kind] >= turnLimits[kind] {
		return errTurnBudget
	}
	b.used[kind]++
	return nil
}

// A replacement needs one more model decision and one more finalize attempt.
func (b *TurnBudget) reserveReselection(ctx context.Context) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if b.used[budgetReselect] >= turnLimits[budgetReselect] ||
		b.used[budgetModel] >= turnLimits[budgetModel] || b.used[budgetTool] >= turnLimits[budgetTool] {
		return errTurnBudget
	}
	b.used[budgetReselect]++
	return nil
}

type turnBudgetContextKey struct{}

func withTurnBudget(ctx context.Context, b *TurnBudget) context.Context {
	return context.WithValue(ctx, turnBudgetContextKey{}, b)
}

func turnBudgetFromContext(ctx context.Context) *TurnBudget {
	b, _ := ctx.Value(turnBudgetContextKey{}).(*TurnBudget)
	return b
}
