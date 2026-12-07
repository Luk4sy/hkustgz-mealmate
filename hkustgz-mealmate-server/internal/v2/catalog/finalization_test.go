package catalog_test

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/catalog"
	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/finalize"
	"github.com/mattn/go-sqlite3"
)

func execSQL(t *testing.T, db *sql.DB, query string) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), query); err != nil {
		t.Fatal(err)
	}
}

func TestCatalogRecommendationEligibility(t *testing.T) {
	db := openFixture(t, "")
	execSQL(t, db, `
UPDATE restaurant SET hours_json='[{"weekdays":[5],"start_minute":660,"end_minute":840,"parse_status":"parsed"}]' WHERE id='r1';
INSERT INTO restaurant (id,name,active) VALUES ('r2','另一家餐厅',1);
INSERT INTO food (id,restaurant_id,name,active,review_hold,meal_role,item_type,serving_scope,review_status) VALUES
 ('a','r1','同名菜',1,0,'main_meal',NULL,'unknown','confirmed'),
 ('b','r1','小吃',1,0,'snack',NULL,'unknown','confirmed'),
 ('c','r1','双人套餐',1,0,'main_meal','combo','multi_person','confirmed'),
 ('d','r1','加料',1,0,'main_meal','add_on','unknown','confirmed'),
 ('e','r1','挂审正餐',1,1,'main_meal',NULL,'unknown','confirmed'),
 ('f','r1','单点米饭',1,0,'staple',NULL,'unknown','confirmed'),
 ('g','r1','待确认',1,0,NULL,NULL,'unknown','pending'),
 ('h','r2','同名菜',1,0,'main_meal',NULL,'unknown','confirmed');
INSERT INTO food_variants VALUES
 ('a:free','a',NULL,0,0,'listed',1), ('a:more','a','大份',1,1501,'listed',1),
 ('a:starting','a','起价',2,900,'starting_at',1), ('a:reference','a','参考价',3,900,'reference',1),
 ('a:unknown','a','未标价',4,NULL,NULL,1), ('a:disabled','a','停用',5,100,'listed',0),
 ('b:base','b',NULL,0,800,'listed',1), ('c:base','c',NULL,0,1000,'listed',1),
 ('d:base','d',NULL,0,500,'listed',1), ('e:base','e',NULL,0,900,'listed',1),
 ('f:base','f',NULL,0,200,'listed',1), ('g:base','g',NULL,0,600,'listed',1),
 ('h:base','h',NULL,0,1000,'listed',1);
`)
	budget := int64(1500)
	fridayNoon := time.Date(2026, 11, 27, 4, 0, 0, 0, time.UTC) // 12:00 in Shanghai.
	for _, tc := range []struct {
		name   string
		filter catalog.Filter
		want   []string
	}{
		{"ordinary_with_unknown_and_same_name", catalog.Filter{Keyword: "同名菜"},
			[]string{"a:free", "a:more", "a:starting", "a:reference", "a:unknown", "h:base"}},
		{"confirmed_single_meal_and_exact_budget",
			catalog.Filter{RecommendationsOnly: true, MaxPriceFen: &budget, At: fridayNoon},
			[]string{"a:free", "f1:base"}},
		{"unbudgeted_meals_keep_known_price_basis", catalog.Filter{RecommendationsOnly: true, FoodID: "a"},
			[]string{"a:free", "a:more", "a:starting", "a:reference", "a:unknown"}},
		{"closed_next_day", catalog.Filter{RecommendationsOnly: true, At: fridayNoon.AddDate(0, 0, 1)}, []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			found, err := catalog.Search(t.Context(), db, tc.filter)
			if err != nil {
				t.Fatal(err)
			}
			got := make([]string, 0, len(found))
			for _, row := range found {
				got = append(got, row.VariantID)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("candidate specs = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestFinalizerRejectsChangesBetweenSearchAndCommit(t *testing.T) {
	for _, tc := range []struct {
		name, change string
		want         catalog.Exclusion
	}{
		{"within_budget_price_change", "UPDATE food_variants SET price_fen=1400", catalog.PriceChanged},
		{"over_budget", "UPDATE food_variants SET price_fen=1501", catalog.OverBudget},
		{"changed_to_reference_price", "UPDATE food_variants SET price_basis='reference'", catalog.PriceUnknown},
		{"spec_disabled", "UPDATE food_variants SET active=0", catalog.Unavailable},
		{"food_disabled", "UPDATE food SET active=0", catalog.Unavailable},
		{"restaurant_disabled", "UPDATE restaurant SET active=0", catalog.Unavailable},
		{"held", "UPDATE food SET review_hold=1", catalog.Unavailable},
		{"moved", "INSERT INTO restaurant(id,name,active) VALUES('r2','别家',1); UPDATE food SET restaurant_id='r2'", catalog.EntityMissing},
		{"spec_deleted", "DELETE FROM food_variants", catalog.EntityMissing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := openFixture(t, `[{"variant_id":"f1:base","name":"标准份","active":true,"price_yuan":15.00}]`)
			budget := int64(1500)
			filter := catalog.Filter{RecommendationsOnly: true, MaxPriceFen: &budget}
			observed, err := catalog.Search(t.Context(), db, filter)
			if err != nil || len(observed) != 1 || observed[0].PriceFen.Int64 != 1500 {
				t.Fatalf("observed = %+v, %v", observed, err)
			}
			execSQL(t, db, tc.change)
			result, err := finalize.Finish(t.Context(), db, filter, observed, []catalog.Reference{observed[0].Reference},
				func(context.Context, *sql.Tx, finalize.Result) error {
					t.Error("stale or invalid facts reached persistence")
					return nil
				})
			var correction *finalize.Correction
			if !errors.As(err, &correction) || len(correction.Rejected) != 1 ||
				correction.Rejected[0].Reason != tc.want || len(result.Matches) != 0 {
				t.Fatalf("result = %+v, error = %v, want correction %q", result, err, tc.want)
			}
		})
	}
}

func TestFinalizerResultOnlyAfterCommit(t *testing.T) {
	for _, tc := range []struct {
		name          string
		wal           bool
		forceDeferred bool
		cancel        bool
	}{
		{name: "delete_journal_success"},
		{name: "wal_success", wal: true},
		{name: "deferred_fk_fails_commit", forceDeferred: true},
		{name: "cancelled_before_commit", cancel: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := openFixture(t, `[{"variant_id":"f1:base","name":"标准份","active":true,"price_yuan":8.00}]`)
			db.SetMaxOpenConns(2) // Observe commit visibility independently of the writer.
			if tc.wal {
				var journal string
				if err := db.QueryRowContext(t.Context(), "PRAGMA journal_mode=WAL").Scan(&journal); err != nil || journal != "wal" {
					t.Fatalf("journal mode = %q, %v", journal, err)
				}
			}
			execSQL(t, db, `
CREATE TABLE published (
    variant_id TEXT NOT NULL REFERENCES food_variants(id) DEFERRABLE INITIALLY DEFERRED,
    price_fen INTEGER NOT NULL
);
`)
			filter := catalog.Filter{RecommendationsOnly: true}
			observed, err := catalog.Search(t.Context(), db, filter)
			if err != nil || len(observed) != 1 {
				t.Fatalf("observed = %+v, %v", observed, err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			ref := observed[0].Reference
			persistCalled := false
			result, err := finalize.Finish(ctx, db, filter, observed, []catalog.Reference{ref},
				func(ctx context.Context, tx *sql.Tx, verified finalize.Result) error {
					persistCalled = true
					if len(verified.Matches) != 1 || verified.Matches[0].Reference != ref ||
						verified.Matches[0].PriceFen != (sql.NullInt64{Int64: 1500, Valid: true}) {
						t.Fatalf("facts given to persistence = %+v", verified)
					}
					receiptRef := ref.VariantID
					if tc.forceDeferred {
						receiptRef = "missing"
					}
					if _, err := tx.ExecContext(ctx, "INSERT INTO published VALUES (?,?)", receiptRef, verified.Matches[0].PriceFen.Int64); err != nil {
						t.Fatalf("insert should succeed before the deferred commit check: %v", err)
					}
					var visible int
					if err := db.QueryRowContext(ctx, "SELECT count(*) FROM published").Scan(&visible); err != nil || visible != 0 {
						t.Fatalf("uncommitted observations visible on another connection: %d, %v", visible, err)
					}
					if !tc.forceDeferred && !tc.cancel {
						_, err := db.ExecContext(ctx, "UPDATE food_variants SET price_fen=1501 WHERE id=?", ref.VariantID)
						var sqliteErr sqlite3.Error
						if !errors.As(err, &sqliteErr) || sqliteErr.Code != sqlite3.ErrBusy {
							t.Fatalf("competing menu write was not held back during finalization: %v", err)
						}
					}
					if tc.cancel {
						cancel()
					}
					return nil
				})
			if !persistCalled {
				t.Fatal("persistence was never reached")
			}
			if tc.forceDeferred || tc.cancel {
				if err == nil || len(result.Matches) != 0 {
					t.Fatalf("uncommitted business facts exposed: %+v, %v", result, err)
				}
				var leaked int
				if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM published").Scan(&leaked); err != nil || leaked != 0 {
					t.Fatalf("failed transaction leaked %d result(s): %v", leaked, err)
				}
				return
			}
			if err != nil || len(result.Matches) != 1 {
				t.Fatalf("finish = %+v, %v", result, err)
			}
			var persisted int64
			if err := db.QueryRowContext(t.Context(), "SELECT price_fen FROM published WHERE variant_id=?", ref.VariantID).Scan(&persisted); err != nil ||
				persisted != result.Matches[0].PriceFen.Int64 || persisted != 1500 {
				t.Fatalf("persisted price = %d, returned = %+v, error = %v", persisted, result, err)
			}
		})
	}
}

func TestFinalizerUsesOnlyObservedAndStillEligibleSelections(t *testing.T) {
	db := openFixture(t, "")
	execSQL(t, db, `
INSERT INTO food(id,restaurant_id,name,active,review_hold,meal_role,review_status)
VALUES ('f2','r1','另一道菜',1,0,'main_meal','confirmed');
INSERT INTO food_variants VALUES ('f2:base','f2',NULL,0,1000,'listed',1);
CREATE TABLE published(variant_id TEXT NOT NULL, price_fen INTEGER NOT NULL);
`)
	filter := catalog.Filter{RecommendationsOnly: true}
	found, err := catalog.Search(t.Context(), db, filter)
	if err != nil || len(found) != 2 {
		t.Fatalf("observed = %+v, %v", found, err)
	}
	observed := make(map[string]catalog.Variant, len(found))
	for _, v := range found {
		observed[v.VariantID] = v
	}
	first, second := observed["f1:base"], observed["f2:base"]
	result, err := finalize.Finish(t.Context(), db, filter, []catalog.Variant{first}, []catalog.Reference{second.Reference},
		func(context.Context, *sql.Tx, finalize.Result) error {
			t.Error("unobserved selection reached persistence")
			return nil
		})
	if !errors.Is(err, finalize.ErrInvalidSelection) || len(result.Matches) != 0 {
		t.Fatalf("unobserved row accepted: %+v, %v", result, err)
	}

	execSQL(t, db, "UPDATE food_variants SET active=0 WHERE id='f2:base'")
	result, err = finalize.Finish(t.Context(), db, filter, found, []catalog.Reference{second.Reference, first.Reference},
		func(ctx context.Context, tx *sql.Tx, verified finalize.Result) error {
			if len(verified.Matches) != 1 || verified.Matches[0].Reference != first.Reference {
				t.Fatalf("unexpected rows sent to persistence: %+v", verified)
			}
			_, err := tx.ExecContext(ctx, "INSERT INTO published VALUES (?,?)",
				verified.Matches[0].VariantID, verified.Matches[0].PriceFen.Int64)
			return err
		})
	if err != nil || len(result.Matches) != 1 || result.Matches[0].Reference != first.Reference ||
		len(result.Rejected) != 1 || result.Rejected[0] != (finalize.Rejection{Reference: second.Reference, Reason: catalog.Unavailable}) {
		t.Fatalf("partially valid selection = %+v, %v", result, err)
	}
	var variantID string
	var price int
	if err := db.QueryRowContext(t.Context(),
		"SELECT variant_id, price_fen FROM published").Scan(&variantID, &price); err != nil || variantID != first.VariantID || price != 1500 {
		t.Fatalf("wrong persisted selection: %s %d, %v", variantID, price, err)
	}
}
