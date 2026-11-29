package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/conversation"
)

const currentCardPrice = "get_current_price_by_card_ref"

// One executor is owned by a single authenticated dialogue turn. Only the
// SDK callback can set model and supply its tool-call ID.
type priceCall struct {
	model bool
	id    string
	part  int
}

type priceObservation struct {
	id      string
	receipt priceReceipt
	err     error
}

type cachedPrice struct {
	ref         conversation.CardRef
	args        string
	mode        cardPriceMode
	observation priceObservation
}

type cardPriceExecutor struct {
	db   *sql.DB
	in   Request
	read func(context.Context, *sql.DB, Request, conversation.CardRef) (priceReceipt, error)

	mu    sync.Mutex
	seq   uint64
	calls map[priceCall]cachedPrice
}

func newCardPriceExecutor(db *sql.DB, in Request) *cardPriceExecutor {
	// The reader receives host-owned identifiers and the admitted reference;
	// it has no access to the user's utterance, meal mutations or SSE emitter.
	trusted := Request{UserID: in.UserID, ConversationID: in.ConversationID, RequestID: in.RequestID, PriceObservation: in.PriceObservation}
	if in.CardRef != nil {
		ref := *in.CardRef
		trusted.CardRef = &ref
	}
	return &cardPriceExecutor{db: db, in: trusted, read: readCardPrice, calls: make(map[priceCall]cachedPrice)}
}

func (e *cardPriceExecutor) execute(ctx context.Context, ref conversation.CardRef, args factArgs, call priceCall) priceObservation {
	// A normally executes tools serially. Holding the per-turn lock through this
	// one read also coalesces concurrently redelivered calls on the same key.
	e.mu.Lock()
	defer e.mu.Unlock()
	e.seq++
	seq := strconv.FormatUint(e.seq, 10)
	origin, toolName := "go_fallback", ""
	if call.model {
		origin, toolName = "model", "lookup_fact"
	}
	obs := priceObservation{id: e.in.RequestID + "/price/" + seq}
	// The wire fields of factArgs are simple JSON scalars and positions. Store
	// their canonical encoding only in this turn, never in diagnostic output.
	payload, _ := json.Marshal(args)
	normalized := string(payload)
	cached, found := e.calls[call]
	duplicate := call.id != "" && found
	reused := duplicate && cached.ref == ref && cached.args == normalized && cached.mode == args.priceMode
	if reused {
		obs = cached.observation
	}
	logger := slog.Default().With("request_id", e.in.RequestID, "observation_id", obs.id,
		"source_message_id", ref.MessageID, "source_restaurant_id", ref.RestaurantID,
		"source_food_id", ref.FoodID, "source_variant_id", ref.VariantID, "price_scope", args.priceMode)
	if call.id != "" {
		logger = logger.With("tool_call_id", call.id)
	}
	logger.Info("model_decision", "decision_seq", e.seq, "model_tool", toolName, "origin", origin, "action", currentCardPrice, "kind", args.Kind, "has_name", args.Name != "", "has_date", args.Date != "", "has_scope", args.Scope != "", "positions_count", len(args.Positions))
	start := time.Now()
	switch {
	case reused:
		// Reuse the original result and observation ID, including failures.
	case duplicate:
		obs.receipt = priceReceipt{Status: "invalid_reference", Reason: "call_id_conflict"}
	default:
		in := e.in
		in.priceMode = args.priceMode
		obs.receipt, obs.err = e.read(ctx, e.db, in, ref)
		if call.id != "" {
			e.calls[call] = cachedPrice{ref, normalized, args.priceMode, obs}
		}
	}

	r := obs.receipt
	logger.Info("tool_validation", "reference_ok", r.ReferenceOK, "ownership_ok", r.OwnershipOK, "entity_ok", r.EntityOK, "via_restaurant_menu", r.MenuNavigation, "reason", r.Reason, "reused", reused)
	attrs := []any{"status", r.Status, "reason", r.Reason, "reference_sql", r.ReferenceSQL && !reused, "menu_sql", r.MenuSQL && !reused, "reused", reused, "duration", time.Since(start)}
	if !r.ReadAt.IsZero() {
		attrs = append(attrs, "read_at", r.ReadAt)
	}
	if r.EntityOK {
		attrs = append(attrs, "restaurant_id", r.RestaurantID, "food_id", r.FoodID, "variant_id", r.VariantID)
		if r.PriceFen != nil {
			attrs = append(attrs, "price_fen", *r.PriceFen)
		}
		if r.AddonFen != nil {
			attrs = append(attrs, "addon_price_fen", *r.AddonFen)
		}
		if len(r.Variants) > 0 {
			attrs = append(attrs, "variant_count", len(r.Variants))
		}
		attrs = append(attrs, "source_ids", r.SourceIDs)
	}
	logger.Info("tool_execution", attrs...)
	if e.in.PriceObservation != nil {
		e.in.PriceObservation(obs.id, false)
	}
	return obs
}

func cardPriceRef(messageID string, c card) conversation.CardRef {
	return conversation.CardRef{MessageID: messageID, RestaurantID: c.RestaurantID, FoodID: c.FoodID, VariantID: c.VariantID}
}

func observeCardPrice(ctx context.Context, db *sql.DB, in Request, ref conversation.CardRef, args factArgs) priceObservation {
	executor := in.prices
	if executor == nil {
		executor = newCardPriceExecutor(db, in)
	}
	return executor.execute(ctx, ref, args, args.call)
}

func (a *answer) usePrice(obs priceObservation) {
	a.awaitCommit = true
	a.priceObservations = append(a.priceObservations, obs.id)
}

func renderCardPrice(r priceReceipt) (answer, error) {
	label := r.RestaurantName + "的「" + r.FoodName + "」"
	var text string
	switch r.Status {
	case "priced_variants":
		var variants []string
		for _, entry := range r.Variants {
			amount := formatCardPrice(entry.PriceFen)
			if entry.Name != nil && *entry.Name != "份" {
				amount = *entry.Name + " " + amount
			}
			variants = append(variants, amount)
		}
		text = label + "的菜单记录为" + strings.Join(variants, "、") + "。"
	case "priced", "price_unknown":
		if r.Status == "priced" && (r.PriceFen == nil || *r.PriceFen < 0) {
			return answer{}, errors.New("missing verified card price")
		}
		amount := formatCardPrice(r.PriceFen)
		if r.VariantName != nil {
			amount = *r.VariantName + " " + amount
		}
		text = label + "的菜单记录为" + amount + "。"
	case "unavailable":
		switch r.Reason {
		case "food_missing":
			return factReply("no_results", "当前菜单已找不到这张卡片对应的菜品。"), nil
		case "variant_unavailable":
			text = label + "中，上次推荐的规格已下架。"
		case "variants_unavailable":
			text = label + "目前没有可核实的在售规格。"
		case "review_hold":
			text = label + "正在核对，目前无法确认在售规格。"
		case "restaurant_inactive", "food_inactive":
			text = label + "已下架。"
		default:
			return answer{}, errors.New("unknown card availability")
		}
	case "reference_mismatch":
		return factReply("clarification", "当前菜单中的菜品与原餐厅不匹配，无法确认这张卡片的现价。"), nil
	case "invalid_reference":
		return factReply("clarification", "无法核实这张卡片所指的菜品和规格，请重新选择卡片。"), nil
	case "variant_selection_required":
		return factReply("clarification", "这道菜有多个在售规格，请选择一个规格，或询问全部规格。"), nil
	default:
		return answer{}, errors.New("card price lookup failed")
	}
	a := factReply("answer", text)
	a.Sources = append(a.Sources, r.Sources...)
	return a, nil
}

func formatCardPrice(fen *int64) string {
	if fen == nil {
		return "价格未记录"
	}
	return fmt.Sprintf("%d.%02d 元", *fen/100, *fen%100)
}
