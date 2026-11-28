package agent

import (
	"context"
	"database/sql"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/conversation"
)

func TestPriceExecutorObservations(t *testing.T) {
	ref := conversation.CardRef{MessageID: "old", RestaurantID: "r", FoodID: "rice", VariantID: "small"}
	in := Request{UserID: "owner", ConversationID: "chat", RequestID: "request", CardRef: &ref}
	var reads atomic.Int64
	exe := newCardPriceExecutor(nil, in)
	exe.read = func(_ context.Context, _ *sql.DB, _ Request, _ conversation.CardRef) (priceReceipt, error) {
		n := reads.Add(1)
		price := n * 100
		return priceReceipt{Status: "priced", PriceFen: &price, MenuSQL: true, ReadAt: time.Unix(n, 0)}, nil
	}
	args := factArgs{Kind: "dish"}
	call := priceCall{model: true, id: "call-1"}
	var results [8]priceObservation
	var wg sync.WaitGroup
	for i := range results {
		wg.Go(func() { results[i] = exe.execute(t.Context(), ref, args, call) })
	}
	wg.Wait()
	for _, v := range results {
		if v.err != nil || v.id == "" || v.id != results[0].id || v.receipt.PriceFen == nil || *v.receipt.PriceFen != 100 {
			t.Fatalf("duplicate observation %+v", v)
		}
	}
	other := ref
	other.VariantID = "large"
	for _, tc := range []struct {
		ref  conversation.CardRef
		args factArgs
	}{{other, args}, {ref, factArgs{Kind: "snapshot"}}} {
		bad := exe.execute(t.Context(), tc.ref, tc.args, call)
		if bad.receipt.Status != "invalid_reference" || bad.receipt.Reason != "call_id_conflict" || bad.receipt.PriceFen != nil || bad.receipt.MenuSQL {
			t.Fatalf("conflict %+v", bad)
		}
	}
	if reads.Load() != 1 {
		t.Fatalf("duplicate/conflict performed %d reads", reads.Load())
	}
	newer := exe.execute(t.Context(), ref, args, priceCall{model: true, id: "call-2"})
	if reads.Load() != 2 || newer.id == results[0].id || !newer.receipt.ReadAt.After(results[0].receipt.ReadAt) || *newer.receipt.PriceFen != 200 {
		t.Fatalf("fresh call %+v", newer)
	}
	// Guessed SDK IDs cannot alias the fallback or another delivery with no provider ID.
	a := exe.execute(t.Context(), ref, args, priceCall{})
	b := exe.execute(t.Context(), ref, args, priceCall{model: true})
	if a.id == b.id || reads.Load() != 4 {
		t.Fatal("synthetic ID collision", a.id, b.id)
	}
}

func TestPriceReceiptRendering(t *testing.T) {
	for _, tc := range []struct{ status, reason, kind, contains string }{
		{"price_unknown", "", "answer", "价格未记录"},
		{"unavailable", "variant_unavailable", "answer", "规格已下架"},
		{"unavailable", "food_missing", "no_results", "找不到"},
		{"unavailable", "restaurant_inactive", "answer", "已下架"},
		{"unavailable", "food_inactive", "answer", "已下架"},
		{"unavailable", "review_hold", "answer", "正在核对"},
		{"reference_mismatch", "", "clarification", "原餐厅"},
		{"invalid_reference", "", "clarification", "卡片"},
	} {
		a, err := renderCardPrice(priceReceipt{Status: tc.status, Reason: tc.reason, RestaurantName: "禾香档", FoodName: "饭"})
		if err != nil || a.Kind != tc.kind || !strings.Contains(a.Text, tc.contains) || strings.Contains(a.Text, "0.00") {
			t.Fatalf("%+v: %+v %v", tc, a, err)
		}
	}
}
