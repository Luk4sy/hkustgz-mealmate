package agent

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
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

	restaurantVersion [sha256.Size]byte
}

type phaseBEvidence struct {
	ID   string          `json:"fact_id"`
	Data json.RawMessage `json:"facts"`
}

type phaseBFactReceipt struct {
	phaseBReceipt
	Evidence *phaseBEvidence `json:"data"`
}

// These values carry the verified data needed for rendering. The early
// lookup receipt still exposes the original facts shape to the model.
type phaseBRestaurantMenu struct {
	restaurant menu.Restaurant
	items      []menu.Detail
}

type phaseBHours struct {
	Date  string                 `json:"date"`
	Hours []menu.RestaurantHours `json:"hours"`
}

type phaseBCardFacts struct {
	Kind    string            `json:"kind"`
	Cards   []card            `json:"cards"`
	Sources []json.RawMessage `json:"sources"`
}

type phaseBAddonFact struct {
	FoodID    string     `json:"food_id"`
	VariantID string     `json:"variant_id"`
	Price     *float64   `json:"price_yuan"`
	Addon     menu.Addon `json:"addon"`
	food      menu.Detail
	variant   menu.Variant
}

func (b *phaseBTurn) lookup(ctx context.Context, args phaseBFactArgs) (phaseBFactReceipt, error) {
	for _, term := range []string{args.Name, args.RestaurantID, args.FoodID, args.VariantID, args.MessageID, args.Addon} {
		if len([]rune(term)) > 120 || term != strings.TrimSpace(term) {
			return b.factIssue(toolNotExecuted, "invalid_fact_argument", "请核对菜单查询对象。"), nil
		}
	}
	value, problem, err := b.readFact(ctx, b.db, b.now, &args)
	if err != nil {
		return phaseBFactReceipt{}, err
	}
	if problem.Status != "" {
		b.issue = &problem.Issues[0]
		return phaseBFactReceipt{phaseBReceipt: problem}, nil
	}
	switch data := value.(type) {
	case phaseBRestaurantMenu:
		value = phaseBMenuFacts(data.items)
	case phaseBCardFacts:
		value = data.Cards
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return phaseBFactReceipt{}, err
	}
	evidence := phaseBEvidence{ID: rand.Text(), Data: raw}
	if b.facts == nil {
		b.facts = map[string]phaseBFactArgs{}
	}
	b.facts[evidence.ID] = args
	return phaseBFactReceipt{phaseBReceipt: phaseBEmptyReceipt(toolSuccess), Evidence: &evidence}, nil
}

func (b *phaseBTurn) readFact(ctx context.Context, db conversation.VerificationReader, now time.Time, input *phaseBFactArgs) (any, phaseBReceipt, error) {
	var data any
	var err error
	var missing bool
	at := now.In(campusTime)
	args := *input
	switch args.Kind {
	case "dish":
		ref := b.in.CardRef
		if ref != nil && ref.FoodID != "" {
			if args.FoodID != "" && args.FoodID != ref.FoodID ||
				args.RestaurantID != "" && args.RestaurantID != ref.RestaurantID ||
				args.MessageID != "" && args.MessageID != ref.MessageID ||
				ref.VariantID != "" && args.VariantID != "" && args.VariantID != ref.VariantID {
				return nil, phaseBRejection(toolConflict, "card_reference_conflict", "查询对象与点开的菜品卡片不一致，请按原卡片查询。"), nil
			}
			args.FoodID, args.RestaurantID, args.MessageID = ref.FoodID, ref.RestaurantID, ref.MessageID
			args.Name = ""
			if ref.VariantID != "" {
				args.VariantID = ref.VariantID
			}
			if _, err := ref.Source(ctx, db, b.in.UserID, b.in.ConversationID); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					return nil, phaseBRejection(toolClarify, "fact_evidence_missing", "找不到这张菜品卡的历史出处，请重新选择。"), nil
				}
				return nil, phaseBReceipt{}, err
			}
		}
		if args.Name == "" && args.FoodID == "" {
			return nil, phaseBRejection(toolNotExecuted, "missing_object", "你想查哪道菜？"), nil
		}
		var items []phaseBMenuFact
		items, err = phaseBDishFacts(ctx, db, args)
		data = items
		missing = args.FoodID != "" && len(items) == 0
		if err == nil && len(items) == 1 {
			args.FoodID, args.RestaurantID = items[0].FoodID, items[0].RestaurantID
		}
	case "restaurants":
		if args.Scope != "" && args.Scope != "open_now" {
			return nil, phaseBRejection(toolNotExecuted, "invalid_fact_scope", "请选择查询所有餐厅或目前营业的餐厅。"), nil
		}
		if problem, err := b.bindRestaurantCard(ctx, db, &args); err != nil || problem.Status != "" {
			return nil, problem, err
		}
		if args.RestaurantID != "" {
			var restaurant menu.Restaurant
			restaurant, err = menu.ReadActiveRestaurant(ctx, db, args.RestaurantID, at)
			if err != nil {
				break
			}
			raw, err := json.Marshal(restaurant)
			if err != nil {
				return nil, phaseBReceipt{}, err
			}
			version := sha256.Sum256(raw)
			if args.restaurantVersion != ([sha256.Size]byte{}) && args.restaurantVersion != version {
				return nil, phaseBRejection(toolConflict, "fact_version_conflict", "这家餐厅的营业记录已变化，请重新查询。"), nil
			}
			args.restaurantVersion = version
			data = []menu.Restaurant{restaurant}
			break
		}
		var restaurants []menu.Restaurant
		restaurants, err = menu.Restaurants(ctx, db, at)
		if args.Scope == "open_now" {
			restaurants = slices.DeleteFunc(restaurants, func(r menu.Restaurant) bool { return !r.Open() })
		}
		data = restaurants
	case "restaurant_menu":
		if problem, err := b.bindRestaurantCard(ctx, db, &args); err != nil || problem.Status != "" {
			return nil, problem, err
		}
		var restaurants []menu.Restaurant
		restaurants, err = menu.Restaurants(ctx, db, at)
		if args.RestaurantID != "" {
			restaurants = slices.DeleteFunc(restaurants, func(r menu.Restaurant) bool { return r.ID != args.RestaurantID })
		} else if args.Name != "" {
			restaurants = menu.MatchRestaurants(restaurants, args.Name)
		} else {
			restaurants = nil
		}
		missing = len(restaurants) != 1
		if err == nil && !missing {
			args.RestaurantID = restaurants[0].ID
			var items []menu.Detail
			items, err = menu.ReadRestaurantMenu(ctx, db, args.RestaurantID)
			data = phaseBRestaurantMenu{restaurants[0], items}
		}
	case "hours":
		if args.Date != "" {
			at, err = time.ParseInLocation(time.DateOnly, args.Date, campusTime)
			if err != nil {
				return nil, phaseBRejection(toolNotExecuted, "invalid_fact_date", "请核对要查询的日期。"), nil
			}
		}
		if problem, err := b.bindRestaurantCard(ctx, db, &args); err != nil || problem.Status != "" {
			return nil, problem, err
		}
		var out []menu.RestaurantHours
		out, err = menu.HoursForDate(ctx, db, args.RestaurantID, args.Name, at)
		missing = len(out) != 1
		if err == nil && !missing {
			args.RestaurantID = out[0].ID
		}
		data = phaseBHours{at.Format(time.DateOnly), out}
	case "snapshot", "compare", "addon_price":
		if args.MessageID == "" && b.in.CardRef == nil {
			args.MessageID = b.displayID
		}
		var facts phaseBCardFacts
		facts, err = b.referencedCards(ctx, db, args)
		missing = len(facts.Cards) == 0 || args.Kind == "compare" && len(facts.Cards) < 2
		data = facts
		if !missing && err == nil && args.Kind == "addon_price" {
			if len(facts.Cards) != 1 || args.Addon == "" {
				missing = true
			} else {
				var addon *phaseBAddonFact
				addon, err = phaseBReadAddon(ctx, db, facts.Cards[0], args.Addon)
				missing = addon == nil
				data = addon
			}
		}
	default:
		return nil, phaseBRejection(toolNotExecuted, "unsupported_fact_kind", "请选用已支持的菜单查询。"), nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, phaseBReceipt{}, err
	}
	if missing || errors.Is(err, sql.ErrNoRows) {
		return nil, phaseBRejection(toolClarify, "fact_evidence_missing", "目前无法核实这项菜单信息，请确认具体对象。"), nil
	}
	*input = args
	return data, phaseBReceipt{}, nil
}

// readFact binds the exact origin both when issuing a fact and when
// re-reading it inside the final verification transaction.
func (b *phaseBTurn) bindRestaurantCard(ctx context.Context, db conversation.VerificationReader, args *phaseBFactArgs) (phaseBReceipt, error) {
	ref := b.in.CardRef
	if ref == nil {
		return phaseBReceipt{}, nil
	}
	if args.RestaurantID != "" && args.RestaurantID != ref.RestaurantID ||
		args.MessageID != "" && args.MessageID != ref.MessageID {
		return phaseBRejection(toolConflict, "card_reference_conflict", "查询对象与点开的卡片不一致，请按原卡片查询。"), nil
	}
	if _, err := ref.Source(ctx, db, b.in.UserID, b.in.ConversationID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return phaseBRejection(toolClarify, "fact_evidence_missing", "找不到这张卡的历史出处，请重新选择。"), nil
		}
		return phaseBReceipt{}, err
	}
	args.RestaurantID, args.MessageID, args.Name = ref.RestaurantID, ref.MessageID, ""
	return phaseBReceipt{}, nil
}

func (b *phaseBTurn) factIssue(status, code, message string) phaseBFactReceipt {
	return phaseBFactReceipt{phaseBReceipt: b.reject(status, code, message)}
}

func phaseBDishFacts(ctx context.Context, db conversation.VerificationReader, args phaseBFactArgs) ([]phaseBMenuFact, error) {
	var items []menu.Detail
	if args.FoodID == "" {
		results, err := menu.LookupDish(ctx, db, args.Name, args.Name, true, 36)
		if err != nil {
			return nil, err
		}
		items = results
	} else {
		item, err := menu.ReadDetail(ctx, db, args.FoodID)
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

func (b *phaseBTurn) referencedCards(ctx context.Context, db conversation.VerificationReader, args phaseBFactArgs) (phaseBCardFacts, error) {
	if ref := b.in.CardRef; ref != nil {
		if args.MessageID != "" && args.MessageID != ref.MessageID {
			return phaseBCardFacts{}, nil
		}
		args.MessageID = ref.MessageID
	}
	if args.MessageID == "" {
		return phaseBCardFacts{}, nil
	}
	ref := conversation.CardRef{MessageID: args.MessageID}
	raw, err := ref.Source(ctx, db, b.in.UserID, b.in.ConversationID)
	if err != nil {
		return phaseBCardFacts{}, err
	}
	var display struct {
		Kind         string            `json:"kind"`
		Cards        []card            `json:"cards"`
		Alternatives []card            `json:"alternatives"`
		Sources      []json.RawMessage `json:"sources"`
	}
	if err := json.Unmarshal(raw, &display); err != nil {
		return phaseBCardFacts{}, err
	}
	facts := phaseBCardFacts{Kind: display.Kind, Sources: display.Sources}
	if ref := b.in.CardRef; ref != nil {
		for _, c := range append(display.Cards, display.Alternatives...) {
			if c.RestaurantID == ref.RestaurantID && c.FoodID == ref.FoodID && (ref.VariantID == "" || c.VariantID == ref.VariantID) {
				facts.Cards = []card{c}
				break
			}
		}
		return facts, nil
	}
	ints := args.Positions
	if len(ints) == 0 || len(ints) > 3 {
		return phaseBCardFacts{}, nil
	}
	for _, i := range ints {
		if i < 1 || i > len(display.Cards) {
			return phaseBCardFacts{}, nil
		}
		facts.Cards = append(facts.Cards, display.Cards[i-1])
	}
	return facts, nil
}

func phaseBReadAddon(ctx context.Context, db conversation.VerificationReader, c card, addon string) (*phaseBAddonFact, error) {
	d, err := menu.ReadDetail(ctx, db, c.FoodID)
	if err != nil {
		return nil, err
	}
	if !d.Active || !d.RestaurantActive || d.ReviewHold || d.RestaurantID != c.RestaurantID {
		return nil, nil
	}
	var fact *phaseBAddonFact
	for _, v := range d.Variants {
		if v.ID != c.VariantID || !v.Active {
			continue
		}
		for _, a := range v.Addons {
			if a.Name != addon {
				continue
			}
			if fact != nil {
				return nil, nil
			}
			fact = &phaseBAddonFact{d.ID, v.ID, v.PriceYuan, a, d, v}
		}
	}
	return fact, nil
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
	b.choiceID = ""
	if args.Position < 1 || !args.Source.matches(b.in) || b.in.CardRef != nil {
		return phaseBChoiceReceipt{phaseBReceipt: b.reject(toolConflict, "invalid_choice", "请明确选哪张推荐卡。")}, nil
	}
	if b.displayID == "" {
		return phaseBChoiceReceipt{phaseBReceipt: b.reject(toolClarify, "missing_choice", "没有可引用的推荐卡。")}, nil
	}
	facts, err := b.referencedCards(ctx, b.db, phaseBFactArgs{MessageID: b.displayID, Positions: []int{args.Position}})
	if err != nil {
		return phaseBChoiceReceipt{}, err
	}
	cards := facts.Cards
	if facts.Kind != "recommendation" || len(cards) != 1 || cards[0].FoodID == "" || cards[0].VariantID == "" {
		return phaseBChoiceReceipt{phaseBReceipt: b.reject(toolClarify, "missing_choice", "没有可引用的推荐卡。")}, nil
	}
	id := rand.Text()
	b.choiceID = id
	return phaseBChoiceReceipt{phaseBReceipt: phaseBEmptyReceipt(toolSuccess), ChoiceRef: &id}, nil
}
