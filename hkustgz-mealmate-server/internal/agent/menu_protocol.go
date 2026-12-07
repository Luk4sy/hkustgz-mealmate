package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/menu"
)

const (
	toolSuccess  = "success"
	toolPartial  = "partial"
	toolEmpty    = "no_results"
	toolClarify  = "needs_clarification"
	toolConflict = "constraint_conflict"
)

// These types describe the internal search_menu protocol. Candidate provenance,
// query ownership and publication are checked by the caller.
type toolResult struct {
	Status   string         `json:"status"`
	Data     *toolQueryData `json:"data"`
	Issues   []toolIssue    `json:"issues"`
	Warnings []string       `json:"warnings"`
}

type toolQueryData struct {
	QueryID      string            `json:"query_id"`
	Criteria     toolCriteria      `json:"criteria"`
	Candidates   []toolCandidate   `json:"candidates"`
	Alternatives []toolAlternative `json:"alternatives"`
}

type toolCriteria struct {
	At            string   `json:"at"`
	Meal          *string  `json:"meal"`
	Keyword       *string  `json:"keyword"`
	MaxBudgetYuan *string  `json:"max_budget_yuan"`
	Exclusions    []string `json:"exclusions"`
	Preference    *string  `json:"preference,omitempty"`
}

type toolCandidate struct {
	FoodID         string   `json:"food_id"`
	VariantID      string   `json:"variant_id"`
	RestaurantID   string   `json:"restaurant_id"`
	FoodName       string   `json:"food_name"`
	RestaurantName string   `json:"restaurant_name"`
	VariantName    *string  `json:"variant_name"`
	PriceYuan      *float64 `json:"price_yuan"`
	SourceIDs      []string `json:"source_ids"`
}

type toolAlternative struct {
	toolCandidate
	ReasonCode     string   `json:"reason_code"`
	DifferenceYuan *float64 `json:"difference_yuan"`
}

type toolIssue struct {
	Code     string          `json:"code"`
	Field    *string         `json:"field"`
	Message  string          `json:"message"`
	Expected json.RawMessage `json:"expected,omitempty"`
	Actual   json.RawMessage `json:"actual,omitempty"`
}

type menuProposal struct {
	Action     string   `json:"action"`
	QueryID    *string  `json:"query_id"`
	VariantIDs []string `json:"variant_ids"`
	Text       *string  `json:"text"`
}

func decodeMenuProposal(raw []byte) (menuProposal, error) {
	var proposal menuProposal
	if _, err := protocolObject(raw, "action query_id variant_ids text", ""); err != nil {
		return proposal, err
	}
	if err := json.Unmarshal(raw, &proposal); err != nil {
		return menuProposal{}, err
	}
	if err := proposal.validate(); err != nil {
		return menuProposal{}, err
	}
	return proposal, nil
}

func (p menuProposal) validate() error {
	if !nonblankList(p.VariantIDs) || !optionalNonblank(p.QueryID) {
		return errors.New("invalid proposal identifiers")
	}
	ids := make(map[string]bool, len(p.VariantIDs))
	for _, id := range p.VariantIDs {
		if ids[id] {
			return errors.New("repeated proposal variant ID")
		}
		ids[id] = true
	}
	hasQuery, hasVariants := p.QueryID != nil, len(p.VariantIDs) != 0
	switch p.Action {
	case "recommend":
		if hasQuery && hasVariants && p.Text == nil {
			return nil
		}
	case "no_results":
		if hasQuery && !hasVariants && p.Text == nil {
			return nil
		}
	case "clarify":
		if !hasQuery && !hasVariants && p.Text != nil && optionalNonblank(p.Text) {
			return nil
		}
	}
	return errors.New("invalid menu proposal action or fields")
}

// allowed contains only Go-generated wording for the current evidence gap.
func (p menuProposal) clarificationText(allowed []string) (string, error) {
	if p.Action == "clarify" && p.Text != nil && strings.TrimSpace(*p.Text) != "" && slices.Contains(allowed, *p.Text) {
		return *p.Text, nil
	}
	return "", errors.New("clarification does not match the current evidence gap")
}

func decodeToolResult(raw []byte, target int) (toolResult, error) {
	var result toolResult
	fields, err := protocolObject(raw, "status data issues warnings", "")
	if err != nil {
		return result, err
	}
	if err := protocolList(fields["issues"], "code field message", "expected actual"); err != nil {
		return result, fmt.Errorf("issues: %w", err)
	}
	if !bytes.Equal(bytes.TrimSpace(fields["data"]), []byte("null")) {
		if err := checkToolQueryFields(fields["data"]); err != nil {
			return result, err
		}
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return toolResult{}, err
	}
	if err := result.validate(target); err != nil {
		return toolResult{}, err
	}
	return result, nil
}

func (r toolResult) validate(target int) error {
	if target < 1 || r.Issues == nil || !nonblankList(r.Warnings) {
		return errors.New("invalid tool result target or collections")
	}
	for _, issue := range r.Issues {
		if strings.TrimSpace(issue.Code) == "" || strings.TrimSpace(issue.Message) == "" || !optionalNonblank(issue.Field) {
			return errors.New("invalid tool issue")
		}
	}
	if r.Status == toolClarify || r.Status == toolConflict {
		if r.Data == nil && len(r.Issues) != 0 {
			return nil
		}
		return errors.New("blocked query requires an issue and null data")
	}
	if r.Data == nil {
		return errors.New("missing query data")
	}
	if err := r.Data.validate(); err != nil {
		return err
	}
	count := len(r.Data.Candidates)
	switch r.Status {
	case toolSuccess:
		if len(r.Issues) == 0 && count >= target {
			return nil
		}
	case toolPartial:
		if count > 0 && count < target && len(r.Warnings) > 0 {
			return nil
		}
	case toolEmpty:
		if count == 0 && len(r.Issues) > 0 {
			return nil
		}
	}
	return errors.New("invalid tool status or inconsistent query data")
}

func (q toolQueryData) validate() error {
	if strings.TrimSpace(q.QueryID) == "" || q.Candidates == nil || q.Alternatives == nil ||
		!nonblankList(q.Criteria.Exclusions) {
		return errors.New("invalid query identifiers or collections")
	}
	if _, err := time.Parse(time.RFC3339, q.Criteria.At); err != nil {
		return fmt.Errorf("invalid query time: %w", err)
	}
	if m := q.Criteria.Meal; m != nil && *m != "breakfast" && *m != "lunch" && *m != "dinner" {
		return errors.New("invalid query meal")
	}
	if budget := q.Criteria.MaxBudgetYuan; budget != nil {
		if _, ok := menu.ParseBudgetYuan(*budget); !ok {
			return errors.New("invalid query budget")
		}
	}
	candidates := make(map[string]bool, len(q.Candidates))
	for _, c := range q.Candidates {
		if _, exists := candidates[c.VariantID]; exists || !c.valid() {
			return errors.New("invalid or duplicate candidate")
		}
		candidates[c.VariantID] = true
	}
	for _, alt := range q.Alternatives {
		if !alt.valid() || candidates[alt.VariantID] {
			return errors.New("invalid or duplicate alternative candidate")
		}
		candidates[alt.VariantID] = true
		switch alt.ReasonCode {
		case "over_budget":
			if alt.DifferenceYuan == nil || *alt.DifferenceYuan <= 0 || !validProtocolPrice(alt.DifferenceYuan) {
				return errors.New("over-budget alternative requires a positive difference")
			}
		case "different_dish", "closed":
			if alt.DifferenceYuan != nil {
				return errors.New("unexpected alternative price difference")
			}
		default:
			return errors.New("invalid alternative reason")
		}
	}
	return nil
}

func (c toolCandidate) valid() bool {
	return nonblankList([]string{c.FoodID, c.VariantID, c.RestaurantID, c.FoodName, c.RestaurantName}) &&
		nonblankList(c.SourceIDs) && validProtocolPrice(c.PriceYuan)
}

func validProtocolPrice(price *float64) bool {
	if price == nil {
		return true
	}
	_, err := menu.PriceFen(*price)
	return err == nil
}

func nonblankList(values []string) bool {
	if values == nil {
		return false
	}
	return !slices.ContainsFunc(values, func(value string) bool { return strings.TrimSpace(value) == "" })
}

func optionalNonblank(value *string) bool {
	return value == nil || strings.TrimSpace(*value) != ""
}

const toolCandidateFields = "food_id variant_id restaurant_id food_name restaurant_name variant_name price_yuan source_ids"

func checkToolQueryFields(raw []byte) error {
	fields, err := protocolObject(raw, "query_id criteria candidates alternatives", "")
	if err != nil {
		return err
	}
	if _, err := protocolObject(fields["criteria"], "at meal keyword max_budget_yuan exclusions", "preference"); err != nil {
		return fmt.Errorf("criteria: %w", err)
	}
	if err := protocolList(fields["candidates"], toolCandidateFields, ""); err != nil {
		return fmt.Errorf("candidates: %w", err)
	}
	return protocolList(fields["alternatives"], toolCandidateFields+" reason_code difference_yuan", "")
}

func protocolList(raw []byte, required, optional string) error {
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return err
	}
	if items == nil {
		return errors.New("expected a non-null array")
	}
	for i, item := range items {
		if _, err := protocolObject(item, required, optional); err != nil {
			return fmt.Errorf("item %d: %w", i, err)
		}

	}
	return nil
}

// Inspect keys before typed decoding, which otherwise accepts duplicates and
// case-insensitive names and cannot distinguish a missing nullable field.
func protocolObject(raw []byte, required, optional string) (map[string]json.RawMessage, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	start, err := decoder.Token()
	if err != nil || start != json.Delim('{') {
		return nil, errors.New("expected a JSON object")
	}
	mandatory := strings.Fields(required)
	allowed := append(slices.Clone(mandatory), strings.Fields(optional)...)
	fields := make(map[string]json.RawMessage, len(allowed))
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return nil, err
		}
		key, ok := token.(string)
		if !ok || !slices.Contains(allowed, key) {
			return nil, errors.New("unexpected protocol field")
		}
		if _, exists := fields[key]; exists {
			return nil, fmt.Errorf("duplicate protocol field %q", key)
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil, err
		}
		fields[key] = value
	}
	if end, err := decoder.Token(); err != nil || end != json.Delim('}') {
		return nil, errors.New("incomplete JSON object")
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, errors.New("unexpected trailing JSON")
	}
	for _, key := range mandatory {
		if _, exists := fields[key]; !exists {
			return nil, fmt.Errorf("missing protocol field %q", key)
		}
	}
	return fields, nil
}
