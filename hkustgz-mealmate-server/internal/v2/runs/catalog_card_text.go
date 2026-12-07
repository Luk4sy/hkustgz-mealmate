package runs

import (
	"fmt"
	"strings"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/catalog"
)

func catalogCardFactsText(p catalogFinishArgs, items []recommendationItem, shown map[catalog.Reference]bool, rejected int) string {
	dimensions := []string{"restaurant", "variant", "price"}
	header, original, omitted := "卡片信息", "（原卡显示）", "还有 %d 个选项未通过核验。"
	labels := map[string]string{"price": "价格", "restaurant": "餐厅", "variant": "规格", "category": "分类", "hours": "收录的营业安排"}
	unknown, open, closed := "未知", "营业", "不营业"
	if p.Locale == "en" {
		header, original, omitted = "Card details", " (as shown)", "%d options did not pass verification."
		labels = map[string]string{"price": "Price", "restaurant": "Restaurant", "variant": "Variant", "category": "Category", "hours": "Recorded hours"}
		unknown, open, closed = "Unknown", "Open", "Closed"
	}
	if p.Compare != nil {
		dimensions = p.Compare.Dimensions
		header = "对比"
		if p.Locale == "en" {
			header = "Comparison"
		}
	}
	var text strings.Builder
	text.WriteString(header)
	for _, item := range items {
		restaurant := item.RestaurantName
		if item.Type == "restaurant" {
			restaurant = item.Name
		}
		hours := unknown
		if item.HoursState != nil {
			switch *item.HoursState {
			case "open":
				hours = open
			case "closed":
				hours = closed
			}
		}
		facts := map[string]string{"restaurant": restaurant, "hours": hours, "price": catalogFactPrice(item, p.Locale)}
		if item.VariantLabel != nil {
			facts["variant"] = *item.VariantLabel
		}
		if item.Category != nil {
			facts["category"] = *item.Category
		}

		fmt.Fprintf(&text, "\n- %s", item.Name)
		if shown[item.Reference] {
			text.WriteString(original)
		}
		written := map[string]bool{}
		for _, dimension := range dimensions {
			if written[dimension] {
				continue
			}
			value := facts[dimension]
			if value == "" {
				value = unknown
			}
			fmt.Fprintf(&text, " · %s %s", labels[dimension], value)
			written[dimension] = true
		}
	}
	if rejected > 0 {
		text.WriteByte('\n')
		fmt.Fprintf(&text, omitted, rejected)
	}
	return text.String()
}

func catalogFactPrice(item recommendationItem, locale string) string {
	if item.PriceFen == nil || item.PriceBasis == nil {
		return ""
	}
	price := catalogMoney(*item.PriceFen)
	if locale == "en" {
		price += " yuan"
		switch *item.PriceBasis {
		case "listed":
			return price
		case "starting_at":
			return "from " + price
		case "reference":
			return price + " (reference price)"
		}
		return ""
	}
	price += " 元"
	switch *item.PriceBasis {
	case "listed":
		return price
	case "starting_at":
		return price + "起"
	case "reference":
		return price + "（参考价）"
	default:
		return ""
	}
}
