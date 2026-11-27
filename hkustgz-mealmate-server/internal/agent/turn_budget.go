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
	limits := [...]int{budgetModel: 6, budgetTool: 4, budgetReselect: 1}
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if b.used[kind] >= limits[kind] {
		return errTurnBudget
	}
	b.used[kind]++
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
