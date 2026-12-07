// Package finalize verifies chosen V2 menu specifications and commits only
// results built from the verified facts.
package finalize

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/catalog"
)

var ErrInvalidSelection = errors.New("selection must reference a distinct observed specification")

type Rejection struct {
	Reference catalog.Reference
	Reason    catalog.Exclusion
}

type Result struct {
	Matches  []catalog.Variant
	Rejected []Rejection
}

// Correction means none of the observed selections is still valid.
type Correction struct{ Rejected []Rejection }

func (*Correction) Error() string { return "no selected menu specification passed final verification" }

// ReadFacts shares the Catalog's read path and uses the final transaction's
// snapshot even if the row was changed inside this transaction.
func ReadFacts(ctx context.Context, tx *sql.Tx, ref catalog.Reference) (catalog.Variant, error) {
	return catalog.ReadVariant(ctx, tx, ref)
}

// VerifyVariant applies the shared eligibility check to an exact reference
// in the caller's read snapshot.
func VerifyVariant(ctx context.Context, db catalog.Reader, filter catalog.Filter, ref catalog.Reference) (catalog.Variant, catalog.Exclusion, error) {
	current, err := catalog.ReadVariant(ctx, db, ref)
	if errors.Is(err, sql.ErrNoRows) {
		return catalog.Variant{}, catalog.EntityMissing, nil
	}
	if err != nil {
		return catalog.Variant{}, "", fmt.Errorf("reread menu specification: %w", err)
	}
	reason, err := filter.Check(current)
	if err != nil {
		return catalog.Variant{}, "", fmt.Errorf("check current menu specification: %w", err)
	}
	return current, reason, nil
}

// Finish receives the server-held observation and conditions, plus the IDs
// chosen from that observation. Use a pool from catalog.Open to reserve the
// writer before reading. persist writes the result and related state to tx.
// It must not publish events or use another connection.
func Finish(ctx context.Context, db *sql.DB, filter catalog.Filter, observed []catalog.Variant, selections []catalog.Reference,
	persist func(context.Context, *sql.Tx, Result) error,
) (Result, error) {
	if err := filter.Validate(); err != nil {
		return Result{}, err
	}
	picks, err := bindSelections(observed, selections)
	if err != nil {
		return Result{}, err
	}
	if persist == nil {
		return Result{}, errors.New("finalization requires transactional persistence")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return Result{}, fmt.Errorf("begin catalog finalization: %w", err)
	}
	defer tx.Rollback()

	verified, err := verify(ctx, tx, filter, picks)
	if err != nil {
		return Result{}, err
	}
	if len(verified.Matches) == 0 {
		return Result{}, &Correction{Rejected: verified.Rejected}
	}
	// Hand both callers independent value snapshots of the same facts.
	toPersist := Result{Matches: slices.Clone(verified.Matches), Rejected: slices.Clone(verified.Rejected)}
	if err := persist(ctx, tx, toPersist); err != nil {
		return Result{}, fmt.Errorf("persist verified result: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if err := tx.Commit(); err != nil {
		return Result{}, fmt.Errorf("commit verified result: %w", err)
	}
	return verified, nil
}

func bindSelections(observed []catalog.Variant, selections []catalog.Reference) ([]catalog.Variant, error) {
	if len(selections) == 0 {
		return nil, ErrInvalidSelection
	}
	byRef := make(map[catalog.Reference]catalog.Variant, len(observed))
	for _, v := range observed {
		byRef[v.Reference] = v
	}
	picks := make([]catalog.Variant, 0, len(selections))
	for _, ref := range selections {
		v, ok := byRef[ref]
		if !ref.Complete() || !ok {
			return nil, ErrInvalidSelection
		}
		delete(byRef, ref)
		picks = append(picks, v)
	}
	return picks, nil
}

func verify(ctx context.Context, tx *sql.Tx, filter catalog.Filter, observed []catalog.Variant) (Result, error) {
	var result Result
	for _, old := range observed {
		current, reason, err := VerifyVariant(ctx, tx, filter, old.Reference)
		if err != nil {
			return Result{}, err
		}
		if reason == "" && (current.PriceFen != old.PriceFen || current.PriceBasis != old.PriceBasis) {
			reason = catalog.PriceChanged
		}
		if reason != "" {
			result.Rejected = append(result.Rejected, Rejection{old.Reference, reason})
			continue
		}
		result.Matches = append(result.Matches, current)
	}
	return result, nil
}
