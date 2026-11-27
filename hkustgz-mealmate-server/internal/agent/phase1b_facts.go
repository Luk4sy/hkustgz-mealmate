package agent

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/conversation"
	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/menu"
)

type phaseBFactArgs struct {
	Kind         string `json:"kind"`
	Name         string `json:"name,omitempty"`
	RestaurantID string `json:"restaurant_id,omitempty"`
	FoodID       string `json:"food_id,omitempty"`
	VariantID    string `json:"variant_id,omitempty"`
	Date         string `json:"date,omitempty"`
	Scope        string `json:"scope,omitempty"`
	MessageID    string `json:"message_id,omitempty"`
	Positions    []int  `json:"positions,omitempty"`
	Addon        string `json:"addon,omitempty"`
}

type phaseBEvidence struct {
	ID    string          `json:"fact_id"`
	Input phaseBFactArgs  `json:"-"`
	Data  json.RawMessage `json:"facts"`
}

type phaseBFactReceipt struct {
	phaseBReceipt
	Evidence *phaseBEvidence `json:"data"`
}

func (b *phaseBTurn) lookup(ctx context.Context, args phaseBFactArgs) (phaseBFactReceipt, error) {
	var data any
	var err error
	var missing bool
	at := b.now.In(campusTime)
	for _, term := range []string{args.Name, args.RestaurantID, args.FoodID, args.VariantID, args.MessageID, args.Addon} {
		if len([]rune(term)) > 120 || term != strings.TrimSpace(term) {
			return b.factIssue(toolNotExecuted, "invalid_fact_argument", "请核对菜单查询对象。"), nil
		}
	}
	switch args.Kind {
	case "dish":
		ref := b.in.CardRef
		click := ref != nil && ref.FoodID != ""
		if click {
			if args.FoodID != "" && args.FoodID != ref.FoodID ||
				args.RestaurantID != "" && args.RestaurantID != ref.RestaurantID ||
				args.MessageID != "" && args.MessageID != ref.MessageID ||
				ref.VariantID != "" && args.VariantID != "" && args.VariantID != ref.VariantID {
				return b.factIssue(toolConflict, "card_reference_conflict", "查询对象与点开的菜品卡片不一致，请按原卡片查询。"), nil
			}
			args.FoodID, args.RestaurantID, args.MessageID = ref.FoodID, ref.RestaurantID, ref.MessageID
			args.Name = ""
			if ref.VariantID != "" {
				args.VariantID = ref.VariantID
			}
		}
		if args.Name == "" && args.FoodID == "" {
			return b.factIssue(toolNotExecuted, "missing_object", "你想查哪道菜？"), nil
		}
		items, lookupErr := b.dishFacts(ctx, args)
		data, err = items, lookupErr
		missing = args.FoodID != "" && len(items) == 0
	case "restaurants":
		if args.Scope != "" && args.Scope != "open_now" {
			return b.factIssue(toolNotExecuted, "invalid_fact_scope", "请选择查询所有餐厅或目前营业的餐厅。"), nil
		}
		var restaurants []menu.Restaurant
		restaurants, err = menu.Restaurants(ctx, b.db, at)
		if args.Scope == "open_now" {
			restaurants = slices.DeleteFunc(restaurants, func(r menu.Restaurant) bool { return !r.Open() })
		}
		data = restaurants
	case "restaurant_menu":
		id := args.RestaurantID
		if id == "" && args.Name != "" {
			var restaurants []menu.Restaurant
			restaurants, err = menu.Restaurants(ctx, b.db, at)
			if err == nil {
				matches := menu.MatchRestaurants(restaurants, args.Name)
				if len(matches) == 1 {
					id = matches[0].ID
				}
			}
		}
		if err == nil && id == "" {
			missing = true
		}
		if err == nil && !missing {
			var items []menu.Detail
			items, err = menu.RestaurantMenu(ctx, b.db, id)
			data = phaseBMenuFacts(items)
		}
	case "hours":
		if args.Date != "" {
			at, err = time.ParseInLocation(time.DateOnly, args.Date, campusTime)
			if err != nil {
				return b.factIssue(toolNotExecuted, "invalid_fact_date", "请核对要查询的日期。"), nil
			}
		}
		id := args.RestaurantID
		if b.in.CardRef != nil && id == "" && args.Name == "" {
			id = b.in.CardRef.RestaurantID
		}
		var out []menu.RestaurantHours
		out, err = menu.HoursForDate(ctx, b.db, id, args.Name, at)
		missing = len(out) != 1
		data = struct {
			Date  string                 `json:"date"`
			Hours []menu.RestaurantHours `json:"hours"`
		}{at.Format(time.DateOnly), out}
	case "snapshot", "compare", "addon_price":
		var cards []card
		cards, err = b.referencedCards(ctx, args)
		missing = len(cards) == 0 || args.Kind == "compare" && len(cards) < 2
		data = cards
		if !missing && err == nil && args.Kind == "addon_price" {
			if len(cards) != 1 || args.Addon == "" {
				missing = true
			} else {
				data, err = b.addonFact(ctx, cards[0], args.Addon)
				missing = data == nil
			}
		}
	default:
		return b.factIssue(toolNotExecuted, "unsupported_fact_kind", "请选用已支持的菜单查询。"), nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return phaseBFactReceipt{}, err
	}
	if missing || errors.Is(err, sql.ErrNoRows) {
		return b.factIssue(toolClarify, "fact_evidence_missing", "目前无法核实这项菜单信息，请确认具体对象。"), nil
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return phaseBFactReceipt{}, err
	}
	evidence := phaseBEvidence{ID: rand.Text(), Input: args, Data: raw}
	if b.facts == nil {
		b.facts = map[string]phaseBEvidence{}
	}
	b.facts[evidence.ID] = evidence
	return phaseBFactReceipt{phaseBReceipt: phaseBEmptyReceipt(toolSuccess), Evidence: &evidence}, nil
}

func (b *phaseBTurn) factIssue(status, code, message string) phaseBFactReceipt {
	return phaseBFactReceipt{phaseBReceipt: b.reject(status, code, message)}
}

func (b *phaseBTurn) dishFacts(ctx context.Context, args phaseBFactArgs) ([]phaseBMenuFact, error) {
	var items []menu.Detail
	if args.FoodID == "" {
		results, err := menu.LookupDish(ctx, b.db, args.Name, args.Name, true, 36)
		if err != nil {
			return nil, err
		}
		items = results
	} else {
		item, err := menu.ReadDetail(ctx, b.db, args.FoodID)
		if err != nil {
			return nil, err
		}
		items = []menu.Detail{item}
	}
	items = slices.DeleteFunc(items, func(d menu.Detail) bool {
		return !d.Active || !d.RestaurantActive || d.ReviewHold ||
			args.RestaurantID != "" && d.RestaurantID != args.RestaurantID
	})
	for i := range items {
		items[i].Variants = slices.DeleteFunc(items[i].Variants, func(v menu.Variant) bool {
			return !v.Active || args.VariantID != "" && v.ID != args.VariantID
		})
	}
	items = slices.DeleteFunc(items, func(d menu.Detail) bool { return len(d.Variants) == 0 })
	return phaseBMenuFacts(items), nil
}

type phaseBMenuFact struct {
	FoodID         string            `json:"food_id"`
	Name           string            `json:"food_name"`
	RestaurantID   string            `json:"restaurant_id"`
	RestaurantName string            `json:"restaurant_name"`
	Location       *string           `json:"location"`
	Variants       []menu.Variant    `json:"variants"`
	Sources        []json.RawMessage `json:"sources"`
}

func phaseBMenuFacts(items []menu.Detail) []phaseBMenuFact {
	facts := make([]phaseBMenuFact, 0, len(items))
	for _, d := range items {
		facts = append(facts, phaseBMenuFact{d.ID, d.Name, d.RestaurantID, d.RestaurantName, d.Location,
			d.Variants, append(slices.Clone(d.FoodSources), d.RestaurantSources...)})
	}
	return facts
}

func (b *phaseBTurn) referencedCards(ctx context.Context, args phaseBFactArgs) ([]card, error) {
	raw := b.display
	if b.in.CardRef != nil && args.MessageID != "" && args.MessageID != b.in.CardRef.MessageID {
		return nil, nil
	}
	if b.in.CardRef != nil || args.MessageID != "" {
		id := args.MessageID
		if b.in.CardRef != nil {
			id = b.in.CardRef.MessageID
		}
		ref := conversation.CardRef{MessageID: id}
		source, err := ref.Source(ctx, b.db, b.in.UserID, b.in.ConversationID)
		if err != nil {
			return nil, err
		}
		raw = source
	}
	if raw == nil {
		return nil, nil
	}
	var display struct {
		Cards        []card `json:"cards"`
		Alternatives []card `json:"alternatives"`
	}
	if err := json.Unmarshal(raw, &display); err != nil {
		return nil, err
	}
	if b.in.CardRef != nil {
		ref := b.in.CardRef
		for _, c := range append(display.Cards, display.Alternatives...) {
			if c.RestaurantID == ref.RestaurantID && c.FoodID == ref.FoodID && (ref.VariantID == "" || c.VariantID == ref.VariantID) {
				return []card{c}, nil
			}
		}
		return nil, nil
	}
	ints := args.Positions
	if len(ints) == 0 || len(ints) > 3 {
		return nil, nil
	}
	out := make([]card, 0, len(ints))
	for _, i := range ints {
		if i < 1 || i > len(display.Cards) {
			return nil, nil
		}
		out = append(out, display.Cards[i-1])
	}
	return out, nil
}

func (b *phaseBTurn) addonFact(ctx context.Context, c card, addon string) (any, error) {
	d, err := menu.ReadDetail(ctx, b.db, c.FoodID)
	if err != nil {
		return nil, err
	}
	if !d.Active || d.RestaurantID != c.RestaurantID {
		return nil, nil
	}
	for _, v := range d.Variants {
		if v.ID == c.VariantID && v.Active {
			for _, a := range v.Addons {
				if a.Name == addon {
					return struct {
						FoodID    string     `json:"food_id"`
						VariantID string     `json:"variant_id"`
						Price     *float64   `json:"price_yuan"`
						Addon     menu.Addon `json:"addon"`
					}{d.ID, v.ID, v.PriceYuan, a}, nil
				}
			}
		}
	}
	return nil, nil
}

type phaseBChoiceArgs struct {
	Position int          `json:"position"`
	Source   phaseBSource `json:"source"`
}

type phaseBChoiceReceipt struct {
	phaseBReceipt
	ChoiceRef *string `json:"choice_ref"`
}

func (b *phaseBTurn) choose(ctx context.Context, args phaseBChoiceArgs) (phaseBChoiceReceipt, error) {
	b.choice, b.choiceID = nil, ""
	if args.Position < 1 || !args.Source.matches(b.in) || b.in.CardRef != nil {
		return phaseBChoiceReceipt{phaseBReceipt: b.reject(toolConflict, "invalid_choice", "请明确选哪张推荐卡。")}, nil
	}
	var snapshot struct{ Kind string }
	if b.display == nil {
		return phaseBChoiceReceipt{phaseBReceipt: b.reject(toolClarify, "missing_choice", "没有可引用的推荐卡。")}, nil
	}
	if err := json.Unmarshal(b.display, &snapshot); err != nil {
		return phaseBChoiceReceipt{}, err
	}
	cards, err := b.referencedCards(ctx, phaseBFactArgs{Positions: []int{args.Position}})
	if err != nil {
		return phaseBChoiceReceipt{}, err
	}
	if snapshot.Kind != "recommendation" || len(cards) != 1 || cards[0].FoodID == "" || cards[0].VariantID == "" {
		return phaseBChoiceReceipt{phaseBReceipt: b.reject(toolClarify, "missing_choice", "没有可引用的推荐卡。")}, nil
	}
	id := rand.Text()
	b.choiceID, b.choice = id, &cards[0]
	return phaseBChoiceReceipt{phaseBReceipt: phaseBEmptyReceipt(toolSuccess), ChoiceRef: &id}, nil
}
