package agent

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/conversation"
	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/menu"
)

// Returned by the verification callback to roll back before handing a
// business correction to the SDK. Driver failures never use this path.
type phaseBFinalCorrection struct {
	phaseBReceipt
	replaceMenu bool
	staleMeal   bool
	staleFact   string
}

func (*phaseBFinalCorrection) Error() string { return "phase 1B final proposal needs correction" }

func (b *phaseBTurn) finalize(ctx context.Context, p phaseBProposal) (phaseBReceipt, error) {
	if b.persisted.Load() || b.proposalOnly.Load() {
		return phaseBReceipt{}, errors.New("duplicate terminal proposal")
	}
	if !b.validProposal(p) {
		return b.reject(toolConflict, "invalid_proposal", "请用当前工具凭据和允许的字段重新提交。"), nil
	}
	meal, ok := b.proposalMeal(p)
	if !ok {
		return b.reject(toolConflict, "invalid_meal_update", "请使用查询所绑定的条件，或重新核对当餐更新。"), nil
	}
	if b.in.FinalizeTurn == nil {
		b.proposalOnly.Store(true)
		return phaseBEmptyReceipt("verification_pending"), nil
	}
	if p.ChoiceRef != nil {
		return b.reject(toolClarify, "choice_publication_unavailable", "这次无法通过对话记录选择，可以在菜品卡片上选择。"), nil
	}
	err := b.in.FinalizeTurn(ctx, func(ctx context.Context, db conversation.VerificationReader) (json.RawMessage, conversation.MealSearchChange, error) {
		return b.verifyFinal(ctx, db, p, meal)
	})
	if err == nil {
		b.persisted.Store(true)
		return phaseBEmptyReceipt(toolSuccess), nil
	}
	var correction *phaseBFinalCorrection
	if !errors.As(err, &correction) {
		return phaseBReceipt{}, err
	}
	if correction.staleFact != "" {
		delete(b.facts, correction.staleFact)
	}
	if correction.staleMeal || correction.replaceMenu {
		b.query = nil
	}
	if correction.replaceMenu {
		if err := b.in.Budget.reserveReselection(ctx); err != nil {
			return phaseBReceipt{}, err
		}
		b.query = correction.Data
	}
	b.issue = &correction.Issues[0]
	return correction.phaseBReceipt, nil
}

func (b *phaseBTurn) proposalMeal(p phaseBProposal) (*conversation.Phase1BMeal, bool) {
	update, q := p.MealUpdate, b.query
	switch {
	case update == nil:
		if p.Action == "recommend" {
			return &q.Conditions, true
		}
		return nil, true
	case update.QueryID != nil:
		if update.Scope != "" || update.ScopeSource != nil || update.Base != nil || update.Patches != nil || q == nil || *update.QueryID != q.QueryID {
			return nil, false
		}
		return &q.Conditions, true
	case len(update.Patches) == 0 || p.QueryID != nil:
		return nil, false
	default:
		c, _, issue := b.bindSearch(phaseBSearch{Scope: update.Scope, ScopeSource: update.ScopeSource, Base: update.Base, Patches: update.Patches})
		return &c, issue == ""
	}
}

func (b *phaseBTurn) verifyFinal(ctx context.Context, db conversation.VerificationReader, p phaseBProposal, meal *conversation.Phase1BMeal) (json.RawMessage, conversation.MealSearchChange, error) {
	var change conversation.MealSearchChange
	now := b.clock()
	if meal != nil || p.QueryID != nil {
		stored, err := conversation.ReadMealSearch(ctx, db, b.in.UserID, b.in.ConversationID)
		if err != nil {
			return nil, change, err
		}
		var current *conversation.Phase1BMeal
		if stored != nil {
			current = stored.Phase1B
		}
		if !samePhaseBMealVersion(b.storedMeal, current) {
			receipt := phaseBRejection(toolConflict, "meal_version_conflict", "本餐条件已更新，请重新确认这餐要用的条件。")
			return nil, change, &phaseBFinalCorrection{phaseBReceipt: receipt, staleMeal: true}
		}
	}
	var snapshot phaseBMenuSnapshot
	var selected []candidate
	if p.QueryID != nil {
		q := b.query
		at, issue := phaseBMealTime(q.Conditions, now)
		if issue != "" {
			return nil, change, errors.New("invalid bound phase 1B menu time")
		}
		var err error
		snapshot, err = b.readMenu(ctx, db, q.Conditions, at, now, q.requiresUpdate)
		if err != nil {
			return nil, change, err
		}
		var valid bool
		selected, valid = verifiedPhaseBSelection(p, q, snapshot)
		if !valid {
			receipt := snapshot.receipt
			if len(receipt.Issues) == 0 {
				note := phaseBRejection(toolConflict, "menu_changed", "菜单已更新，请使用新的查询凭据重新选择或提交空集。")
				receipt.Issues = note.Issues
			}
			return nil, change, &phaseBFinalCorrection{phaseBReceipt: receipt, replaceMenu: true}
		}
	}

	reply, err := b.renderFinal(ctx, db, now, p, snapshot, selected)
	if err != nil {
		return nil, change, err
	}
	if meal != nil {
		change.Set(verifiedPhaseBMeal(*meal, now, selected))
	}
	result, err := json.Marshal(reply)
	return result, change, err
}

func samePhaseBMealVersion(before, current *conversation.Phase1BMeal) bool {
	if before == nil || current == nil {
		return before == current
	}
	return before.Ref == current.Ref && before.Version == current.Version
}

func verifiedPhaseBSelection(p phaseBProposal, offered *phaseBQuery, current phaseBMenuSnapshot) ([]candidate, bool) {
	q := current.receipt.Data
	if q == nil {
		return nil, false
	}
	if p.Action == "no_results" {
		return nil, current.receipt.Status == toolEmpty
	}
	if len(p.VariantIDs) == 0 || len(p.VariantIDs) != min(offered.Target, len(q.Candidates)) {
		return nil, false
	}
	selected := make([]candidate, 0, len(p.VariantIDs))
	for _, id := range p.VariantIDs {
		oi := slices.IndexFunc(offered.Candidates, func(c toolCandidate) bool { return c.VariantID == id })
		if oi < 0 {
			return nil, false
		}
		old := offered.Candidates[oi]
		di := slices.IndexFunc(current.items, func(d menu.Detail) bool {
			return d.ID == old.FoodID && d.RestaurantID == old.RestaurantID
		})
		if di < 0 {
			return nil, false
		}
		dish := current.items[di]
		vi := slices.IndexFunc(dish.Variants, func(v menu.Variant) bool { return v.ID == id })
		if vi < 0 {
			return nil, false
		}
		selected = append(selected, candidate{dish, dish.Variants[vi]})
	}
	return selected, true
}

func verifiedPhaseBMeal(c conversation.Phase1BMeal, now time.Time, selected []candidate) *conversation.MealSearch {
	if c.Ref == "" {
		c.Ref = rand.Text()
	}
	c.Version = rand.Text()
	c.Seen = maps.Clone(c.Seen)
	if c.Seen == nil {
		c.Seen = map[string]bool{}
	}
	if len(selected) != 0 {
		c.LastRestaurants = nil
		for _, item := range selected {
			c.Seen[item.food.ID] = true
			if !slices.Contains(c.LastRestaurants, item.food.RestaurantID) {
				c.LastRestaurants = append(c.LastRestaurants, item.food.RestaurantID)
			}
		}
	}
	return &conversation.MealSearch{Phase1B: &c, At: now, Seen: c.Seen}
}
