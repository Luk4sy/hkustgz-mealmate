package menu

import (
	"context"
	"errors"
	"math"
	"testing"
)

func TestBudgetInFen(t *testing.T) {
	for yuan, want := range map[float64]int64{0: 0, 0.29: 29, 3.50: 350, 16.80: 1680, 3.20: 320, 20: 2000} {
		got, err := PriceFen(yuan)
		if err != nil || got != want {
			t.Fatalf("PriceFen(%v) = %d, %v", yuan, got, err)
		}
	}
	for _, invalid := range []float64{-1, 3.501, math.NaN(), math.Inf(1), 1e20} {
		if _, err := PriceFen(invalid); err == nil {
			t.Errorf("accepted %v", invalid)
		}
	}
}

func TestVariantsWithinBudget(t *testing.T) {
	small, large := 3.50, 4.0
	d := Detail{Active: true, RestaurantActive: true, Variants: []Variant{
		{ID: "small", PriceYuan: &small, Active: true}, {ID: "large", PriceYuan: &large, Active: true},
		{ID: "unknown", Active: true}, {ID: "disabled", PriceYuan: &small},
	}}
	got, err := d.VariantsWithinBudget(3.50)
	if err != nil || len(got) != 1 || got[0].ID != "small" {
		t.Fatalf("%v %v", got, err)
	}
	d.ReviewHold = true
	got, err = d.VariantsWithinBudget(4)
	if err != nil || len(got) != 0 {
		t.Fatalf("%v %v", got, err)
	}
}

func TestDetailCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := ReadDetail(ctx, nil, "F")
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
