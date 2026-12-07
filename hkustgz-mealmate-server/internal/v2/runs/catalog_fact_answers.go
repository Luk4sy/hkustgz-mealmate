package runs

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/catalog"
)

type catalogFactLabelItem struct {
	Ref        catalog.Reference            `json:"ref"`
	MenuLabels map[string]catalog.MenuLabel `json:"menu_labels"`
	Variants   []struct {
		ID string `json:"variant_id"`
	} `json:"variants"`
}

func (item catalogFactLabelItem) matches(ref catalog.Reference) bool {
	if len(item.Variants) == 0 {
		return item.Ref == ref
	}
	if item.Ref.RestaurantID != ref.RestaurantID || item.Ref.FoodID != ref.FoodID {
		return false
	}
	for _, variant := range item.Variants {
		if variant.ID == ref.VariantID {
			return true
		}
	}
	return false
}

// The Finalizer has already checked the selected reference and the Observation's
// Run, revision, Catalog digest and constraint version. Only its own private
// projection can supply labels, even if another tool showed the same dish.
func catalogSelectedFactLabels(selection catalogSelection, intent *catalogBoundIntent) map[string]catalog.MenuLabel {
	o := selection.Observation
	if o.Receipt.Status != "ok" || !intent.matchesFactScope(o.Receipt.InputRev, o.Scope.IntentSHA) {
		return nil
	}
	var data struct {
		catalogFactLabelItem
		Items  []catalogFactLabelItem `json:"items"`
		Groups []struct {
			Items []catalogFactLabelItem `json:"items"`
		} `json:"groups"`
	}
	if json.Unmarshal(o.Receipt.Data, &data) != nil {
		return nil
	}
	switch o.Tool {
	case "search_dishes":
		if o.Scope.Purpose == "discover" {
			for _, item := range data.Items {
				if item.matches(selection.Ref) {
					return item.MenuLabels
				}
			}
		}
	case "get_dish_details":
		if o.Scope.DetailAsOf != "shown" && data.matches(selection.Ref) {
			return data.MenuLabels
		}
	case "get_restaurant_menu":
		for _, group := range data.Groups {
			for _, item := range group.Items {
				if item.matches(selection.Ref) {
					return item.MenuLabels
				}
			}
		}
	}
	return nil
}

func catalogFactAnswerText(proposal catalogFinishArgs, items []recommendationItem, selections []catalogSelection,
	intent *catalogBoundIntent) (string, error) {
	var text strings.Builder
	foods := make(map[string]bool, len(items))
	english := proposal.Locale == "en"
	titles := map[string]string{"ingredients": "目录主要食材", "cuisine": "目录菜系", "spice_level": "目录辣度"}
	separator, period := "：", "。"
	if english {
		titles = map[string]string{"ingredients": "Main ingredients (Catalog)", "cuisine": "Cuisine (Catalog)", "spice_level": "Spice level (Catalog)"}
		separator, period = ": ", "."
	}
	byRef := make(map[catalog.Reference]catalogSelection, len(selections))
	for _, selected := range selections {
		byRef[selected.Ref] = selected
	}
	for _, item := range items {
		if item.Type != "dish" {
			continue
		}
		selected, ok := byRef[item.Reference]
		if !ok {
			return "", rejectCatalog("invalid_observation")
		}
		labels := catalogSelectedFactLabels(selected, intent)
		foods[item.FoodID] = true
		if text.Len() != 0 {
			text.WriteByte('\n')
		}
		fmt.Fprintf(&text, "%s · %s\n", item.Name, item.RestaurantName)
		for _, field := range proposal.FactFields {
			value := catalogFactLabelText(field, labels[field], english)
			if value == "" {
				return "", rejectCatalog("invalid_observation")
			}
			fmt.Fprintf(&text, "%s%s%s%s\n", titles[field], separator, value, period)
		}
	}
	if len(foods) == 0 || proposal.Kind == "compare" && len(foods) < 2 {
		return "", rejectCatalog("invalid_observation")
	}
	if slices.Contains(proposal.FactFields, "ingredients") {
		if english {
			text.WriteString("\nThese are main ingredients recorded by the Catalog. The complete ingredient list is unverified, including whether unlisted ingredients are absent.")
		} else {
			text.WriteString("\n以上是目录主要食材标注。完整配料表未核实，未列出的食材也无法确认是否存在。")
		}
	}
	return strings.TrimSpace(text.String()), nil
}

func catalogFactLabelText(field string, label catalog.MenuLabel, english bool) string {
	switch label.Status {
	case "recorded":
		if label.Value == nil {
			return ""
		}
		value := strings.TrimSpace(*label.Value)
		if english && field == "spice_level" {
			switch value {
			case "辣":
				return "spicy"
			case "不辣":
				return "not spicy"
			}
		}
		return value
	case "unknown", "not_applicable":
		if label.Value != nil {
			return ""
		}
		if label.Status == "not_applicable" {
			if english {
				return "not applicable"
			}
			return "不适用"
		}
		if english {
			if field == "spice_level" {
				return "the Catalog does not record this field, so spiciness cannot be confirmed"
			}
			return "the Catalog does not record this field"
		}
		if field == "spice_level" {
			return "目录未提供该项记录，无法确认是否辣"
		}
		return "目录未提供该项记录"
	default:
		return ""
	}
}
