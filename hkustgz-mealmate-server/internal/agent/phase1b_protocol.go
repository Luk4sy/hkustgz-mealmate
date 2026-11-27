package agent

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/conversation"
	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/menu"
)

const toolNotExecuted = "not_executed"
const phaseBProposalFields = "action query_id variant_ids fact_ids issue_id template_id meal_update choice_ref phrase_ids"

type phaseBQuery struct {
	toolQueryData
	Target         int                      `json:"target_count"`
	Version        string                   `json:"criteria_version"`
	Conditions     conversation.Phase1BMeal `json:"conditions"`
	status         string
	requiresUpdate bool
}

type phaseBReceipt struct {
	Status   string        `json:"status"`
	Data     *phaseBQuery  `json:"data"`
	Issues   []phaseBIssue `json:"issues"`
	Warnings []string      `json:"warnings"`
}

type phaseBIssue struct {
	ID string `json:"issue_id"`
	toolIssue
}

func phaseBEmptyReceipt(status string) phaseBReceipt {
	return phaseBReceipt{Status: status, Issues: []phaseBIssue{}, Warnings: []string{}}
}

func (b *phaseBTurn) reject(status, code, message string) phaseBReceipt {
	issue := phaseBIssue{ID: rand.Text(), toolIssue: newMenuIssue(code, "", message, nil, nil)}
	b.issue = &issue
	reply := phaseBEmptyReceipt(status)
	reply.Issues = append(reply.Issues, issue)
	return reply
}

func (b *phaseBTurn) search(ctx context.Context, args phaseBSearch) (phaseBReceipt, error) {
	b.query, b.issue = nil, nil
	condition, at, issue := b.bindSearch(args)
	if issue != "" {
		status, message := toolNotExecuted, "请核对筛选参数或选择澄清。"
		switch issue {
		case "meal_version_conflict", "condition_source_conflict", "target_count_conflict":
			status = toolConflict
		case "invalid_target_count":
			message = "每次可推荐一至三道菜，请确认是否调整数量。"
		case "resume_confirmation_required":
			status, message = toolClarify, "沿用其他会话前需要先展示条件并确认。"
		}
		return b.reject(status, issue, message), nil
	}
	if condition.RestaurantID != "" || condition.Category != "" {
		var found bool
		err := b.db.QueryRowContext(ctx, `SELECT
 (?1='' OR EXISTS(SELECT 1 FROM restaurant WHERE id=?1 AND active=1))
 AND (?2='' OR EXISTS(SELECT 1 FROM food WHERE category=?2 AND active=1))`, condition.RestaurantID, condition.Category).Scan(&found)
		if err != nil {
			return phaseBReceipt{}, err
		}
		if !found {
			return b.reject(toolClarify, "unknown_menu_filter", "请确认餐厅或菜单已收录的类别。"), nil
		}
	}
	requiresUpdate := len(args.Patches) != 0 || args.Scope == "new_meal" || args.Scope == "switch_restaurant" ||
		b.bound != nil && b.bound.requiresUpdate
	b.bound = &phaseBBoundMeal{conditions: condition, requiresUpdate: requiresUpdate}
	if slices.ContainsFunc(condition.Exclusions, func(e conversation.OrdinaryExclusion) bool { return e.Evidence == "unresolved" }) {
		return b.reject(toolClarify, "exclusion_unresolved", "请确认需要排除的普通口味。"), nil
	}
	list, err := menu.SearchForPhase1B(ctx, b.db, b.in.UserID, condition.Keyword, at, condition.BudgetYuan)
	if err != nil {
		return phaseBReceipt{}, err
	}
	var exclusions []string
	for _, exclusion := range condition.Exclusions {
		exclusions = append(exclusions, exclusion.Term)
	}
	q := &phaseBQuery{
		toolQueryData: toolQueryData{QueryID: rand.Text(), Criteria: toolCriteria{
			At: phaseTime(at), Meal: nullableString(condition.Meal), Keyword: nullableString(condition.Keyword),
			Preference: nullableString(condition.Preference), MaxBudgetYuan: budgetString(condition.BudgetYuan),
			Exclusions: append([]string{}, exclusions...),
		}, Candidates: []toolCandidate{}, Alternatives: []toolAlternative{}},
		Target: condition.Target, Version: rand.Text(), Conditions: condition,
		requiresUpdate: requiresUpdate,
	}
	filter := func(items []menu.Detail) []menu.Detail {
		return slices.DeleteFunc(items, func(d menu.Detail) bool { return !phaseBMatches(condition, d) })
	}
	items := filter(list.Items)
	if condition.Preference != "" {
		slices.SortStableFunc(items, func(a, b menu.Detail) int {
			x, y := phaseBMenuLabel(a, condition.Preference), phaseBMenuLabel(b, condition.Preference)
			if x == y {
				return 0
			}
			if x {
				return -1
			}
			return 1
		})
	}
	opts, offered := optionsFor(items)
	for _, opt := range opts {
		c, err := menuToolCandidate(offered[opt.ID])
		if err != nil {
			return phaseBReceipt{}, err
		}
		q.Candidates = append(q.Candidates, c)
	}
	opts, offered = optionsFor(filter(list.Closed))
	for _, opt := range opts {
		c, err := menuToolCandidate(offered[opt.ID])
		if err != nil {
			return phaseBReceipt{}, err
		}
		q.Alternatives = append(q.Alternatives, toolAlternative{toolCandidate: c, ReasonCode: "restaurant_closed"})
	}
	receipt := phaseBEmptyReceipt(toolSuccess)
	receipt.Data = q
	if condition.Date > b.now.In(campusTime).Format(time.DateOnly) {
		receipt.Warnings = append(receipt.Warnings, "按目标日期的已收录菜单和营业安排推荐，无法确认当天实际供餐或库存。")
	}
	priceGap, hoursGap := len(filter(list.UnknownPrices)) > 0, len(filter(list.UnknownHours)) > 0
	switch {
	case len(q.Candidates) == 0 && (priceGap || hoursGap):
		clarification := b.reject(toolClarify, "menu_evidence_missing", "部分菜品缺少可核实的营业或价格信息。")
		clarification.Warnings = receipt.Warnings
		return clarification, nil
	case len(q.Candidates) == 0:
		receipt.Status = toolEmpty
	case len(q.Candidates) < q.Target:
		receipt.Status = toolPartial
		receipt.Warnings = append(receipt.Warnings, "符合本餐条件的菜品少于目标数量。")
	}
	q.status = receipt.Status
	b.query = q
	return receipt, nil
}

func phaseBMatches(c conversation.Phase1BMeal, d menu.Detail) bool {
	if c.Seen[d.ID] || slices.Contains(c.ExcludedRestaurants, d.RestaurantID) ||
		c.RestaurantID != "" && c.RestaurantID != d.RestaurantID ||
		c.Category != "" && (d.Category == nil || c.Category != *d.Category) {
		return false
	}
	return !slices.ContainsFunc(c.Exclusions, func(e conversation.OrdinaryExclusion) bool { return phaseBMenuLabel(d, e.Term) })
}

func phaseBMenuLabel(d menu.Detail, term string) bool {
	match := func(value string) bool { return strings.Contains(strings.ToLower(value), strings.ToLower(term)) }
	if match(d.Name) || d.Category != nil && match(*d.Category) {
		return true
	}
	var tags []json.RawMessage
	if json.Unmarshal(d.Tags, &tags) != nil {
		return false
	}
	for _, tag := range tags {
		var value string
		if json.Unmarshal(tag, &value) == nil && match(value) {
			return true
		}
		var entry struct{ Tag string }
		if json.Unmarshal(tag, &entry) == nil && match(entry.Tag) {
			return true
		}
	}
	return false
}

type phaseBProposal struct {
	Action     string        `json:"action"`
	QueryID    *string       `json:"query_id"`
	VariantIDs []string      `json:"variant_ids"`
	FactIDs    []string      `json:"fact_ids"`
	IssueID    *string       `json:"issue_id"`
	TemplateID *string       `json:"template_id"`
	PhraseIDs  []string      `json:"phrase_ids"`
	MealUpdate *phaseBUpdate `json:"meal_update"`
	ChoiceRef  *string       `json:"choice_ref"`
}

type phaseBUpdate struct {
	QueryID *string       `json:"query_id,omitempty"`
	Scope   string        `json:"scope,omitempty"`
	Base    *phaseBBase   `json:"base,omitempty"`
	Patches []phaseBPatch `json:"patches,omitempty"`
}

type phaseBDecision struct {
	Proposal phaseBProposal
	Query    *phaseBQuery
	Meal     *conversation.MealSearch
	Facts    []phaseBEvidence
	Choice   *card
}

var phaseBTemplates = map[string]string{
	"clarify_meal":            "你希望我帮你选一餐，还是查一道菜的菜单信息？",
	"single_student":          "目前可以帮一位同学选一餐。你想先为自己选什么？",
	"unsupported_suitability": "目前没有可靠的逐菜过敏原数据，无法判断这道菜是否适合。",
}

var phaseBPhrases = map[string]string{
	"greeting":    "你好，我是 MealMate。",
	"acknowledge": "我可以帮你查校园菜单或选一餐。",
}

func (b *phaseBTurn) finalize(_ context.Context, p phaseBProposal) (phaseBReceipt, error) {
	if !b.validProposal(p) {
		return b.reject(toolConflict, "invalid_proposal", "请用当前工具凭据和允许的字段重新提交。"), nil
	}
	if b.decision != nil {
		return phaseBReceipt{}, errors.New("duplicate terminal proposal")
	}
	q := b.query
	decision := &phaseBDecision{Proposal: p}
	for _, id := range p.FactIDs {
		decision.Facts = append(decision.Facts, b.facts[id])
	}
	if p.ChoiceRef != nil {
		decision.Choice = b.choice
	}
	if p.QueryID != nil {
		decision.Query = q
	}
	if p.MealUpdate != nil && p.MealUpdate.QueryID != nil &&
		(p.MealUpdate.Scope != "" || p.MealUpdate.Base != nil || p.MealUpdate.Patches != nil || q == nil || *p.MealUpdate.QueryID != q.QueryID) {
		return b.reject(toolConflict, "invalid_meal_update", "当餐更新必须绑定该查询。"), nil
	}
	if p.Action == "recommend" || p.MealUpdate != nil {
		var c conversation.Phase1BMeal
		if p.MealUpdate == nil || p.MealUpdate.QueryID != nil {
			c = q.Conditions
		} else {
			if len(p.MealUpdate.Patches) == 0 {
				return b.reject(toolNotExecuted, "invalid_meal_update", "当餐条件更新没有提供补丁。"), nil
			}
			args := phaseBSearch{Scope: p.MealUpdate.Scope, Base: p.MealUpdate.Base, Patches: p.MealUpdate.Patches}
			condition, _, issue := b.bindSearch(args)
			if issue != "" || p.QueryID != nil {
				return b.reject(toolConflict, "invalid_meal_update", "请使用查询所绑定的条件，或重新核对当餐更新。"), nil
			}
			c = condition
		}
		if c.Ref == "" {
			c.Ref = rand.Text()
		}
		c.Version = rand.Text()
		c.Seen = maps.Clone(c.Seen)
		if c.Seen == nil {
			c.Seen = map[string]bool{}
		}
		if p.Action == "recommend" {
			c.LastRestaurants = nil
			for _, id := range p.VariantIDs {
				for _, selected := range q.Candidates {
					if selected.VariantID == id {
						c.Seen[selected.FoodID] = true
						if !slices.Contains(c.LastRestaurants, selected.RestaurantID) {
							c.LastRestaurants = append(c.LastRestaurants, selected.RestaurantID)
						}
						break
					}
				}
			}
		}
		decision.Meal = &conversation.MealSearch{Phase1B: &c, At: b.now, Seen: c.Seen}
	}
	b.decision = decision
	// Returning the S-T14 gate to the outer executor is an internal stop.
	return phaseBEmptyReceipt("verification_pending"), nil
}

func (b *phaseBTurn) validProposal(p phaseBProposal) bool {
	if !nonblankList(p.VariantIDs) || !nonblankList(p.FactIDs) || !nonblankList(p.PhraseIDs) ||
		!optionalNonblank(p.QueryID) || !optionalNonblank(p.IssueID) || !optionalNonblank(p.TemplateID) || !optionalNonblank(p.ChoiceRef) {
		return false
	}
	facts := map[string]bool{}
	for _, id := range p.FactIDs {
		if b.facts[id].ID == "" || facts[id] {
			return false
		}
		facts[id] = true
	}
	if p.ChoiceRef != nil && (p.Action != "answer" || b.choice == nil || *p.ChoiceRef != b.choiceID) {
		return false
	}
	q := b.query
	if p.Action == "recommend" || p.Action == "no_results" {
		if q == nil || p.QueryID == nil || *p.QueryID != q.QueryID || q.requiresUpdate && p.MealUpdate == nil || p.IssueID != nil || p.TemplateID != nil || len(p.PhraseIDs) != 0 {
			return false
		}
		if p.Action == "no_results" {
			return q.status == toolEmpty && len(p.VariantIDs) == 0 && len(p.FactIDs) == 0
		}
		if q.status == toolEmpty || len(p.VariantIDs) != min(q.Target, len(q.Candidates)) {
			return false
		}
		seen := map[string]bool{}
		for _, id := range p.VariantIDs {
			i := slices.IndexFunc(q.Candidates, func(c toolCandidate) bool { return c.VariantID == id })
			if i < 0 || seen[q.Candidates[i].FoodID] {
				return false
			}
			seen[q.Candidates[i].FoodID] = true
		}
		return true
	}
	if p.QueryID != nil || len(p.VariantIDs) != 0 {
		return false
	}
	switch p.Action {
	case "answer":
		if p.IssueID != nil || p.TemplateID != nil || p.MealUpdate != nil {
			return false
		}
		if p.ChoiceRef != nil {
			return len(p.PhraseIDs) == 0 && len(p.FactIDs) == 0
		}
		if len(p.FactIDs) > 0 {
			return len(p.PhraseIDs) == 0 || len(p.PhraseIDs) == 1 && phaseBSocial(p.PhraseIDs)
		}
		return phaseBSocial(p.PhraseIDs)
	case "clarify":
		if len(p.PhraseIDs) != 0 || (p.TemplateID == nil) == (p.IssueID == nil) {
			return false
		}
		if p.TemplateID != nil {
			return phaseBTemplates[*p.TemplateID] != "" && (*p.TemplateID != "unsupported_suitability" || p.MealUpdate == nil)
		}
		return b.issue != nil && b.issue.ID == *p.IssueID
	default:
		return false
	}
}

func phaseBSocial(ids []string) bool {
	switch len(ids) {
	case 1:
		return phaseBPhrases[ids[0]] != ""
	case 2:
		return ids[0] == "greeting" && ids[1] == "acknowledge"
	default:
		return false
	}
}
