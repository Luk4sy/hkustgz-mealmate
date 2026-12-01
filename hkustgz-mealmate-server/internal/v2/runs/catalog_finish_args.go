package runs

import (
	"bytes"
	"encoding/json"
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

type catalogComparison struct {
	Dimensions []string           `json:"dimensions"`
	Preferred  *catalog.Reference `json:"preferred_ref"`
}

type catalogFinishArgs struct {
	Kind         string              `json:"kind"`
	Refs         []catalogFinishRef  `json:"refs"`
	Alternatives []catalogFinishRef  `json:"alternative_refs"`
	Reasons      []string            `json:"reason_codes"`
	Compare      *catalogComparison  `json:"comparison"`
	Issue        *catalogFinishIssue `json:"issue"`
	KnowledgeObs *string             `json:"knowledge_obs"`
	Locale       string              `json:"locale"`
}

func parseCatalogFinish(raw []byte) (catalogFinishArgs, error) {
	var p catalogFinishArgs
	if err := decodeCatalogObject(raw, &p); err != nil {
		return p, err
	}
	if p.Locale != "zh-CN" && p.Locale != "en" {
		return p, rejectCatalog("invalid_arguments")
	}
	if p.Kind != "clarify" && p.Issue != nil || p.Kind != "compare" && p.Compare != nil ||
		p.Kind != "knowledge" && p.KnowledgeObs != nil {
		return p, rejectCatalog("invalid_arguments")
	}
	minimum := 1
	switch p.Kind {
	case "recommend", "search", "detail", "no_results":
	case "compare":
		minimum = 2
		if p.Compare == nil || len(p.Compare.Dimensions) == 0 {
			return p, rejectCatalog("invalid_arguments")
		}
		for _, dimension := range p.Compare.Dimensions {
			if !slices.Contains(catalogComparisonDimensions, dimension) {
				return p, rejectCatalog("invalid_arguments")
			}
		}
	case "clarify":
		if p.Issue == nil || p.Issue.Observation == "" || len(p.Refs) != 0 || len(p.Alternatives) != 0 || len(p.Reasons) != 0 {
			return p, rejectCatalog("invalid_arguments")
		}
		switch p.Issue.Code {
		case "price_unknown", "price_not_listed", "hours_unknown":
		default:
			return p, rejectCatalog("invalid_arguments")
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
