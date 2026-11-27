package agent

import (
	"context"
	"crypto/rand"
	"errors"
	"slices"
	"strings"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/menu"
	"trpc.group/trpc-go/trpc-agent-go/tool"
	"trpc.group/trpc-go/trpc-agent-go/tool/function"
)

var errMenuPublicationPending = errors.New("validated menu proposal awaits final verification")

// A fresh exchange lives only inside one authenticated worker. Its latest
// receipt represents the current condition version and offered variant IDs.
type menuExchange struct {
	current  *toolResult
	target   int
	proposal *menuProposal
}

func phaseMenuLookupTool(saved bool, lookup func(context.Context, menuArgs) (toolResult, error)) tool.Tool {
	if saved {
		return function.NewFunctionTool(func(ctx context.Context, _ struct{}) (toolResult, error) {
			return lookup(ctx, menuArgs{})
		}, function.WithName("search_menu"), function.WithDescription("用已核实的本餐条件换一批；只调用空对象。"))
	}
	return function.NewFunctionTool(lookup,
		function.WithName("search_menu"), function.WithDescription("按本轮和已确认的条件查校园菜单。所有参数可省略；保留原话中明确的条件。返回五态 JSON 工具结果。"))
}

func blockedMenu(issue toolIssue) toolResult {
	status := toolClarify
	switch issue.Code {
	case "budget_conflict", "meal_conflict", "keyword_conflict", "preference_conflict", "exclusions_conflict":
		status = toolConflict
	}
	return toolResult{Status: status, Issues: []toolIssue{issue}, Warnings: []string{}}
}

func (d *modelTurn) searchMenu(ctx context.Context, args menuArgs) (toolResult, error) {
	exchange := d.phaseMenu
	// The previous ID is no longer valid once a later call has started,
	// including calls blocked by hard constraints.
	exchange.current = nil
	d.searched = true
	t := mealTurn{resumed: d.memory.resumed, dialogue: true, db: d.meal.db, in: d.meal.in, now: d.meal.now}
	issue, err := d.memory.bindPhaseSearch(&t, args)
	if err != nil {
		return toolResult{}, err
	}
	if issue != nil {
		result := blockedMenu(*issue)
		exchange.current = &result
		return result, nil
	}
	emit(t.in, Progress, "正在核对校园菜单。")
	result, err := t.phaseToolResult(ctx, exchange.target)
	if err != nil {
		return toolResult{}, err
	}
	if err := result.validate(exchange.target); err != nil {
		return toolResult{}, err
	}
	d.meal, exchange.current = t, &result
	return result, nil
}

func (t *mealTurn) phaseCandidates(ctx context.Context) (menu.PersonalCandidates, error) {
	keyword := t.criteria.keyword
	if t.allowRelated && keyword == "牛肉面" {
		keyword = "面"
	}
	list, err := menu.SearchForPhase1(ctx, t.db, t.in.UserID, keyword, t.criteria.at, t.criteria.budget)
	if err != nil {
		return menu.PersonalCandidates{}, err
	}
	filter := func(items []menu.Detail) []menu.Detail {
		return slices.DeleteFunc(items, func(d menu.Detail) bool {
			return t.preference == "肉" && lacksMeatLabel(d) || t.seen[d.ID] || slices.Contains(t.excludedRestaurants, d.RestaurantID)
		})
	}
	list.Items = filter(list.Items)
	list.Closed = filter(list.Closed)
	list.UnknownPrices = filter(list.UnknownPrices)
	list.UnknownHours = filter(list.UnknownHours)
	if t.preferredDish != "" {
		exact := func(d menu.Detail) bool {
			return d.Name == t.preferredDish || (t.preferredDish == t.criteria.keyword && strings.Contains(d.Name, t.preferredDish))
		}
		if slices.ContainsFunc(list.Items, exact) {
			list.Items = slices.DeleteFunc(list.Items, func(d menu.Detail) bool { return !exact(d) })
		}
	}
	return list, nil
}

func (t *mealTurn) phaseToolResult(ctx context.Context, target int) (toolResult, error) {
	dietaryIssue := newMenuIssue("dietary_evidence_missing", "exclusions", missingDietaryEvidence, nil, nil)
	if len(t.exclusions) != 0 {
		return blockedMenu(dietaryIssue), nil
	}
	list, err := t.phaseCandidates(ctx)
	if err != nil {
		return toolResult{}, err
	}
	if list.Status == menu.RestrictionCheckRequired {
		return blockedMenu(dietaryIssue), nil
	}
	result := toolResult{
		Status: toolSuccess, Issues: []toolIssue{}, Warnings: []string{},
		Data: &toolQueryData{
			QueryID: rand.Text(),
			Criteria: toolCriteria{At: phaseTime(t.criteria.at), Meal: nullableString(t.criteria.meal), Keyword: nullableString(t.criteria.keyword),
				MaxBudgetYuan: budgetString(t.criteria.budget), Exclusions: append([]string{}, t.exclusions...), Preference: nullableString(t.preference)},
			Candidates: []toolCandidate{}, Alternatives: []toolAlternative{},
		},
	}
	opts, offered := optionsFor(list.Items)
	for _, opt := range opts {
		got, err := menuToolCandidate(offered[opt.ID])
		if err != nil {
			return toolResult{}, err
		}
		result.Data.Candidates = append(result.Data.Candidates, got)
	}
	n := len(result.Data.Candidates)
	priceGap, hoursGap := len(list.UnknownPrices) != 0, len(list.UnknownHours) != 0
	switch {
	case n == 0 && priceGap:
		return blockedMenu(newMenuIssue("price_evidence_missing", "max_budget_yuan", "有符合其他条件的菜没有标价，暂时无法确认是否在预算内。", nil, nil)), nil
	case n == 0 && hoursGap:
		return blockedMenu(newMenuIssue("hours_evidence_missing", "meal", "有符合其他条件的菜缺少可核实的营业时间，暂时无法确认是否供应。", nil, nil)), nil
	case n == 0:
		result.Status = toolEmpty
		result.Issues = append(result.Issues, newMenuIssue("no_matching_dishes", "", t.emptyMessage(), nil, nil))
		alts, restricted, err := t.phaseAlternatives(ctx, list.Closed)
		if err != nil {
			return toolResult{}, err
		}
		if restricted {
			return blockedMenu(dietaryIssue), nil
		}
		result.Data.Alternatives = alts
	case n < target:
		result.Status = toolPartial
		result.Warnings = append(result.Warnings, "已核实的合格菜品少于本次目标数量。")
		if priceGap || hoursGap {
			result.Warnings = append(result.Warnings, "其他菜品有价格或营业信息待核对。")
		}
	}
	return result, nil
}

func menuToolCandidate(c candidate) (toolCandidate, error) {
	d, v := c.food, c.variant
	a := newAnswer()
	ids, err := a.addSources(map[string]bool{}, d.RestaurantSources, d.FoodSources, v.Sources)
	return toolCandidate{FoodID: d.ID, VariantID: v.ID, RestaurantID: d.RestaurantID,
		FoodName: d.Name, RestaurantName: d.RestaurantName, VariantName: v.Name, PriceYuan: v.PriceYuan, SourceIDs: ids}, err
}

func (t mealTurn) phaseAlternatives(ctx context.Context, closed []menu.Detail) ([]toolAlternative, bool, error) {
	alternatives := []toolAlternative{}
	if t.nextBatch {
		return alternatives, false, nil
	}
	seen := map[string]bool{}
	add := func(c candidate, reason string, diff *float64) error {
		if seen[c.variant.ID] {
			return nil
		}
		got, err := menuToolCandidate(c)
		if err != nil {
			return err
		}
		seen[c.variant.ID] = true
		alternatives = append(alternatives, toolAlternative{got, reason, diff})
		return nil
	}
	servings := mealServings(closed)
	for _, c := range servings[:min(2, len(servings))] {
		if err := add(c, "closed", nil); err != nil {
			return nil, false, err
		}
	}
	if t.criteria.budget == nil || t.criteria.keyword == "" || t.allowRelated {
		return alternatives, false, nil
	}
	ceiling, err := menu.PriceFen(*t.criteria.budget)
	if err != nil {
		return nil, false, err
	}
	for _, reason := range []string{"different_dish", "over_budget"} {
		spec := t
		if reason == "different_dish" {
			spec.criteria.keyword = ""
		} else {
			spec.criteria.budget = nil
		}
		list, err := spec.phaseCandidates(ctx)
		if err != nil || list.Status == menu.RestrictionCheckRequired {
			return nil, list.Status == menu.RestrictionCheckRequired, err
		}
		var best *candidate
		var price int64
		for _, c := range mealServings(list.Items) {
			if c.variant.PriceYuan == nil {
				continue
			}
			fen, err := menu.PriceFen(*c.variant.PriceYuan)
			if err != nil {
				return nil, false, err
			}
			if reason == "over_budget" && fen <= ceiling {
				continue
			}
			if best == nil || fen < price {
				best, price = &c, fen
			}
		}
		if best != nil {
			var difference *float64
			if reason == "over_budget" {
				v := float64(price-ceiling) / 100
				difference = &v
			}
			if err := add(*best, reason, difference); err != nil {
				return nil, false, err
			}
		}
	}
	return alternatives, false, nil
}

func (m *menuExchange) validateProposal(p menuProposal) error {
	result := m.current
	if result == nil {
		return errors.New("menu proposal has no current tool result")
	}
	if p.Action == "clarify" {
		if result.Data != nil {
			return errors.New("menu query has no unresolved issue for clarification")
		}
		allowed := make([]string, 0, len(result.Issues))
		for _, issue := range result.Issues {
			allowed = append(allowed, issue.Message)
		}
		_, err := p.clarificationText(allowed)
		return err
	}
	if result.Data == nil || p.QueryID == nil || *p.QueryID != result.Data.QueryID {
		return errors.New("menu proposal query is not current")
	}
	if p.Action == "no_results" {
		if result.Status != toolEmpty {
			return errors.New("empty proposal conflicts with tool result")
		}
		return nil
	}
	if result.Status != toolSuccess && result.Status != toolPartial {
		return errors.New("recommendation requires a verified candidate set")
	}
	if len(p.VariantIDs) != min(m.target, len(result.Data.Candidates)) {
		return errors.New("invalid recommendation size")
	}
	for _, id := range p.VariantIDs {
		if !slices.ContainsFunc(result.Data.Candidates, func(c toolCandidate) bool { return c.VariantID == id }) {
			return errors.New("variant is outside the current query")
		}
	}
	return nil
}

func (d *modelTurn) runMenuAttempt(ctx context.Context) (menuProposal, *answer, error) {
	reply, _, _, err := d.attempt(ctx, false, false)
	if err != nil || reply != nil {
		return menuProposal{}, reply, err
	}
	if d.phaseMenu.proposal == nil {
		return menuProposal{}, nil, errors.New("missing menu proposal")
	}
	return *d.phaseMenu.proposal, nil, nil
}
