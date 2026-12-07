package runs

import (
	"bytes"
	"encoding/json"
	"io"
	"slices"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/catalog"
)

type catalogFinishRef struct {
	Observation string             `json:"obs_id"`
	Entity      *catalog.Reference `json:"entity_ref,omitempty"`
}

type catalogFinishIssue struct {
	Observation string `json:"obs_id"`
	Code        string `json:"code"`
}

func (issue *catalogFinishIssue) UnmarshalJSON(raw []byte) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	start, err := dec.Token()
	if err != nil || start != json.Delim('{') {
		return rejectCatalog("invalid_arguments")
	}
	var fields catalogFinishIssue
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return rejectCatalog("invalid_arguments")
		}
		var target *string
		switch key {
		case "obs_id":
			target = &fields.Observation
		case "code":
			target = &fields.Code
		default:
			return rejectCatalog("invalid_arguments")
		}
		if *target != "" || dec.Decode(target) != nil || *target == "" {
			return rejectCatalog("invalid_arguments")
		}
	}
	end, err := dec.Token()
	if err != nil || end != json.Delim('}') || fields.Observation == "" || fields.Code == "" {
		return rejectCatalog("invalid_arguments")
	}
	*issue = fields
	return nil
}

var catalogComparisonDimensions = []string{"price", "restaurant", "variant", "category", "hours"}
var catalogFinishReasons = []string{"budget", "main_meal", "name", "restaurant", "category", "hours"}
var catalogPublicFactFields = []string{"ingredients", "cuisine", "spice_level"}

type catalogFinishDialogue struct {
	Code string `json:"code"`
	Seq  int    `json:"source_input_seq"`
}

func (dialogue *catalogFinishDialogue) UnmarshalJSON(raw []byte) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	start, err := dec.Token()
	if err != nil || start != json.Delim('{') {
		return rejectCatalog("invalid_arguments")
	}
	var fields catalogFinishDialogue
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return rejectCatalog("invalid_arguments")
		}
		switch key {
		case "code":
			if fields.Code != "" || dec.Decode(&fields.Code) != nil || fields.Code == "" {
				return rejectCatalog("invalid_arguments")
			}
		case "source_input_seq":
			if fields.Seq != 0 || dec.Decode(&fields.Seq) != nil || fields.Seq < 1 {
				return rejectCatalog("invalid_arguments")
			}
		default:
			return rejectCatalog("invalid_arguments")
		}
	}
	end, err := dec.Token()
	_, approved := catalogDialogueQuestions[fields.Code]
	if err != nil || end != json.Delim('}') || !approved || fields.Seq < 1 {
		return rejectCatalog("invalid_arguments")
	}
	*dialogue = fields
	return nil
}

type catalogComparison struct {
	Dimensions []string           `json:"dimensions"`
	Preferred  *catalog.Reference `json:"preferred_ref"`
}

type catalogFinishArgs struct {
	Kind         string                 `json:"kind"`
	Refs         []catalogFinishRef     `json:"refs"`
	Alternatives []catalogFinishRef     `json:"alternative_refs"`
	Reasons      []string               `json:"reason_codes"`
	Compare      *catalogComparison     `json:"comparison"`
	Issue        *catalogFinishIssue    `json:"issue"`
	KnowledgeObs *string                `json:"knowledge_obs"`
	Locale       string                 `json:"locale"`
	Dialogue     *catalogFinishDialogue `json:"dialogue,omitempty"`
	FactFields   []string               `json:"fact_fields,omitempty"`
}

// Inspect the original keys before struct decoding can fold their case or
// replace an earlier field value.
func validateCatalogFinishEnvelope(raw []byte) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	start, err := dec.Token()
	if err != nil || start != json.Delim('{') {
		return rejectCatalog("invalid_arguments")
	}
	seen := make(map[string]bool)
	nullReferences := false
	for dec.More() {
		key, err := dec.Token()
		name, ok := key.(string)
		if err != nil || !ok || seen[name] {
			return rejectCatalog("invalid_arguments")
		}
		switch name {
		case "kind", "refs", "alternative_refs", "reason_codes", "comparison", "issue", "knowledge_obs", "locale", "dialogue", "fact_fields":
		default:
			return rejectCatalog("invalid_arguments")
		}
		seen[name] = true
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return rejectCatalog("invalid_arguments")
		}
		if name == "fact_fields" && bytes.Equal(value, []byte("null")) {
			return rejectCatalog("invalid_arguments")
		}
		if (name == "refs" || name == "alternative_refs") && bytes.Equal(value, []byte("null")) {
			nullReferences = true
		}
	}
	if end, err := dec.Token(); err != nil || end != json.Delim('}') {
		return rejectCatalog("invalid_arguments")
	}
	if _, err := dec.Token(); err != io.EOF || (seen["dialogue"] && (seen["issue"] || nullReferences)) {
		return rejectCatalog("invalid_arguments")
	}
	return nil
}

func parseCatalogFinish(raw []byte) (catalogFinishArgs, error) {
	if err := validateCatalogFinishEnvelope(raw); err != nil {
		return catalogFinishArgs{}, err
	}
	var wire struct {
		catalogFinishArgs
		Dialogue catalogFinishDialogue `json:"dialogue"`
	}
	if err := decodeCatalogObject(raw, &wire); err != nil {
		return catalogFinishArgs{}, err
	}
	p := wire.catalogFinishArgs
	if wire.Dialogue.Seq != 0 {
		p.Dialogue = &wire.Dialogue
	}
	if p.Locale != "zh-CN" && p.Locale != "en" {
		return p, rejectCatalog("invalid_arguments")
	}
	if p.Kind != "clarify" && (p.Issue != nil || p.Dialogue != nil) || p.Kind != "compare" && p.Compare != nil ||
		p.Kind != "knowledge" && p.KnowledgeObs != nil {
		return p, rejectCatalog("invalid_arguments")
	}
	if p.FactFields != nil {
		if len(p.FactFields) == 0 || (p.Kind != "search" && p.Kind != "detail" && p.Kind != "compare") {
			return p, rejectCatalog("invalid_arguments")
		}
		for i, field := range p.FactFields {
			if !slices.Contains(catalogPublicFactFields, field) || slices.Contains(p.FactFields[:i], field) {
				return p, rejectCatalog("invalid_arguments")
			}
		}
	}
	minimum := 1
	switch p.Kind {
	case "recommend", "search", "detail", "no_results":
	case "compare":
		minimum = 2
		if p.Compare == nil || p.Compare.Dimensions == nil || len(p.Compare.Dimensions) == 0 && len(p.FactFields) == 0 {
			return p, rejectCatalog("invalid_arguments")
		}
		for _, dimension := range p.Compare.Dimensions {
			if !slices.Contains(catalogComparisonDimensions, dimension) {
				return p, rejectCatalog("invalid_arguments")
			}
		}
	case "clarify":
		if (p.Issue == nil) == (p.Dialogue == nil) || len(p.Refs) != 0 || len(p.Alternatives) != 0 || len(p.Reasons) != 0 {
			return p, rejectCatalog("invalid_arguments")
		}
		if p.Issue != nil {
			switch p.Issue.Code {
			case "price_unknown", "price_not_listed", "hours_unknown":
			default:
				return p, rejectCatalog("invalid_arguments")
			}
		}
		minimum = 0
	case "chat":
		if len(p.Refs) != 0 || len(p.Alternatives) != 0 {
			return p, rejectCatalog("invalid_arguments")
		}
		minimum = 0
	case "knowledge":
		if p.KnowledgeObs == nil || *p.KnowledgeObs == "" {
			return p, rejectCatalog("invalid_arguments")
		}
		return p, rejectCatalog("source_not_available")
	default:
		return p, rejectCatalog("invalid_arguments")
	}
	if len(p.Refs) < minimum {
		return p, rejectCatalog("invalid_arguments")
	}
	for _, reason := range p.Reasons {
		if !slices.Contains(catalogFinishReasons, reason) {
			return p, rejectCatalog("invalid_arguments")
		}
	}
	for _, refs := range [][]catalogFinishRef{p.Refs, p.Alternatives} {
		for _, ref := range refs {
			if ref.Observation == "" || (ref.Entity != nil && (ref.Entity.RestaurantID == "" ||
				ref.Entity.FoodID == "" && ref.Entity.VariantID != "")) {
				return p, rejectCatalog("invalid_arguments")
			}
		}
	}
	return p, nil
}
