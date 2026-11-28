package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/conversation"
)

func seedCardPriceRequest(t *testing.T, db *sql.DB, snapshot string) (Request, conversation.Turn) {
	t.Helper()
	runPriceSQL(t, db, "INSERT INTO conversation VALUES ('price-chat','a','now','now'), ('other-chat','a','now','now')")
	source, _, err := conversation.Accept(t.Context(), db, "a", "price-chat", "source", "推荐")
	if err != nil {
		t.Fatal(err)
	}
	if err = conversation.Complete(t.Context(), db, source.RequestID, json.RawMessage(snapshot)); err != nil {
		t.Fatal(err)
	}
	ref := conversation.CardRef{MessageID: source.AssistantMessage, RestaurantID: "r", FoodID: "f", VariantID: "cheap"}
	pending, _, err := conversation.AcceptWithCard(t.Context(), db, "a", "price-chat", "price", "现在多少钱？", &ref)
	if err != nil {
		t.Fatal(err)
	}
	return Request{UserID: "a", ConversationID: "price-chat", RequestID: pending.RequestID, CardRef: &ref}, source
}

func runPriceSQL(t *testing.T, db *sql.DB, statement string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), statement, args...); err != nil {
		t.Fatal(err)
	}
}

const cardPriceSnapshot = `{"kind":"recommendation","text":"推荐","cards":[{"restaurant_id":"r","food_id":"f","variant_id":"cheap","price_yuan":14}]}`

func TestReadCardPriceOutcomes(t *testing.T) {
	for _, test := range []struct {
		name, sql, status, reason string
		fen                       int64
		wantsError                bool
	}{
		{name: "current amount differs from card", status: "priced", fen: 2000},
		{name: "zero is a known price", sql: "UPDATE food SET variants_json=json_set(variants_json,'$[0].price_yuan',0)", status: "priced", fen: 0},
		{name: "cent exact at float rounding boundary", sql: `UPDATE food SET variants_json='[{"variant_id":"cheap","name":"小碗","price_yuan":90071992547409.91,"active":true,"sources":[{"source_id":"v-source"}]}]'`, status: "priced", fen: 9007199254740991},
		{name: "null is unknown", sql: "UPDATE food SET variants_json=json_set(variants_json,'$[0].price_yuan',NULL)", status: "price_unknown"},
		{name: "absent price is unknown", sql: "UPDATE food SET variants_json=json_remove(variants_json,'$[0].price_yuan')", status: "price_unknown"},
		{name: "inactive referenced variant", sql: "UPDATE food SET variants_json=json_set(variants_json,'$[0].active',json('false'))", status: "unavailable", reason: "variant_unavailable"},
		{name: "deleted referenced variant", sql: "UPDATE food SET variants_json=json_remove(variants_json,'$[0]')", status: "unavailable", reason: "variant_unavailable"},
		{name: "duplicate referenced variant", sql: "UPDATE food SET variants_json=json_set(variants_json,'$[1].variant_id','cheap')", status: "unavailable", reason: "variant_unavailable"},
		{name: "restaurant inactive", sql: "UPDATE restaurant SET active=0", status: "unavailable", reason: "restaurant_inactive"},
		{name: "food inactive", sql: "UPDATE food SET active=0", status: "unavailable", reason: "food_inactive"},
		{name: "food missing", sql: "DELETE FROM food", status: "unavailable", reason: "food_missing"},
		{name: "review hold", sql: "UPDATE food SET review_hold=1", status: "unavailable", reason: "review_hold"},
		{name: "food moved with unreadable foreign price", sql: `INSERT INTO restaurant(id,code,name) VALUES('other','other','新餐厅');
 UPDATE food SET restaurant_id='other',variants_json=json_set(variants_json,'$[0].price_yuan','foreign price')`, status: "reference_mismatch", reason: "restaurant_changed"},
		{name: "invalid decimal is technical", sql: "UPDATE food SET variants_json=json_set(variants_json,'$[0].price_yuan',12.341)", status: "execution_error", reason: "invalid_menu_price", wantsError: true},
		{name: "database read fails", sql: "DROP TABLE food", status: "execution_error", reason: "database_read_failed", wantsError: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			db := foodDB(t)
			in, _ := seedCardPriceRequest(t, db, cardPriceSnapshot)
			runPriceSQL(t, db, `UPDATE restaurant SET sources_json='[{"source_id":"r-source"}]';
 UPDATE food SET variants_json='[{"variant_id":"cheap","name":"小碗","price_yuan":20,"active":true,"sources":[{"source_id":"v-source"}]},{"variant_id":"expensive","price_yuan":88,"active":true,"sources":[{"source_id":"wrong-variant"}]}]'`)
			if test.sql != "" {
				runPriceSQL(t, db, test.sql)
			}
			ref := *in.CardRef
			got, err := readCardPrice(t.Context(), db, in, ref)
			if got.Status != test.status || got.Reason != test.reason || (err != nil) != test.wantsError {
				t.Fatalf("status=%q reason=%q error=%v; want %q %q error=%t", got.Status, got.Reason, err, test.status, test.reason, test.wantsError)
			}
			if !got.ReferenceSQL || !got.ReferenceOK || !got.OwnershipOK || !got.MenuSQL || got.ReadAt.IsZero() || got.MenuNavigation {
				t.Fatalf("incorrect admitted-reference/read evidence: %+v", got)
			}
			if test.status == "priced" {
				if got.PriceFen == nil || *got.PriceFen != test.fen {
					t.Fatalf("price=%v, want %d fen", got.PriceFen, test.fen)
				}
			} else if got.PriceFen != nil {
				t.Fatalf("unexpected price for %s: %d", test.status, *got.PriceFen)
			}
			if test.status == "priced" || test.status == "price_unknown" {
				if !got.EntityOK || got.Currency != "CNY" || got.RestaurantID != "r" || got.FoodID != "f" || got.VariantID != "cheap" ||
					got.RestaurantName != "食堂" || got.FoodName != "粥" || got.VariantName == nil || *got.VariantName != "小碗" {
					t.Fatalf("incorrect resolved subject: %+v", got)
				}
				var ids []string
				for _, raw := range got.Sources {
					var source struct {
						ID string `json:"source_id"`
					}
					if err := json.Unmarshal(raw, &source); err != nil {
						t.Fatal(err)
					}
					ids = append(ids, source.ID)
				}
				if !slices.Equal(ids, []string{"r-source", "e", "v-source"}) || !slices.Equal(ids, got.SourceIDs) {
					t.Fatalf("incorrect evidence sources: %v (receipt IDs %v)", ids, got.SourceIDs)
				}
			}
			if test.status == "reference_mismatch" && (got.EntityOK || got.RestaurantName != "" || got.FoodName != "" || len(got.Sources) != 0 || got.RestaurantID != "r") {
				t.Fatalf("mismatch leaked current foreign subject or sources: %+v", got)
			}
		})
	}
}

func TestReadCardPriceRejectsUnverifiedReferences(t *testing.T) {
	for _, test := range []struct {
		name, reason string
		edit         func(*testing.T, *sql.DB, *Request, *conversation.CardRef, conversation.Turn)
	}{
		{"all four fields required", "reference_fields_required", func(_ *testing.T, _ *sql.DB, in *Request, ref *conversation.CardRef, _ conversation.Turn) {
			ref.VariantID = ""
			in.CardRef = ref
		}},
		{"unbound argument substitution", "unbound_reference", func(_ *testing.T, _ *sql.DB, _ *Request, ref *conversation.CardRef, _ conversation.Turn) {
			ref.VariantID = "expensive"
		}},
		{"cross account", "admitted_reference_not_visible", func(_ *testing.T, _ *sql.DB, in *Request, _ *conversation.CardRef, _ conversation.Turn) {
			in.UserID = "b"
		}},
		{"cross conversation", "admitted_reference_not_visible", func(_ *testing.T, _ *sql.DB, in *Request, _ *conversation.CardRef, _ conversation.Turn) {
			in.ConversationID = "other-chat"
		}},
		{"unadmitted request", "admitted_reference_not_visible", func(_ *testing.T, _ *sql.DB, in *Request, _ *conversation.CardRef, _ conversation.Turn) {
			in.RequestID = "not-admitted"
		}},
		{"stored reference differs", "admitted_reference_mismatch", func(t *testing.T, db *sql.DB, in *Request, _ *conversation.CardRef, _ conversation.Turn) {
			runPriceSQL(t, db, "UPDATE turn_card_reference SET reference_json=json_set(reference_json,'$.variant_id','expensive') WHERE request_id=?", in.RequestID)
		}},
		{"only an assistant message can be a source", "source_not_visible", func(t *testing.T, db *sql.DB, in *Request, ref *conversation.CardRef, source conversation.Turn) {
			ref.MessageID = source.UserMessage
			in.CardRef = ref
			runPriceSQL(t, db, "UPDATE turn_card_reference SET reference_json=json_set(reference_json,'$.message_id',?) WHERE request_id=?", ref.MessageID, in.RequestID)
		}},
		{"source turn must still be completed", "source_not_visible", func(t *testing.T, db *sql.DB, _ *Request, _ *conversation.CardRef, source conversation.Turn) {
			runPriceSQL(t, db, "UPDATE conversation_turn SET status='failed',result_json=NULL,error_json='{}' WHERE request_id=?", source.RequestID)
		}},
		{"foreign source inside otherwise matching admitted row", "source_not_visible", func(t *testing.T, db *sql.DB, in *Request, ref *conversation.CardRef, _ conversation.Turn) {
			runPriceSQL(t, db, "INSERT INTO conversation VALUES ('foreign-chat','b','now','now')")
			source, _, err := conversation.Accept(t.Context(), db, "b", "foreign-chat", "source", "推荐")
			if err != nil {
				t.Fatal(err)
			}
			if err := conversation.Complete(t.Context(), db, source.RequestID, json.RawMessage(cardPriceSnapshot)); err != nil {
				t.Fatal(err)
			}
			ref.MessageID = source.AssistantMessage
			in.CardRef = ref
			runPriceSQL(t, db, "UPDATE turn_card_reference SET reference_json=json_set(reference_json,'$.message_id',?) WHERE request_id=?", ref.MessageID, in.RequestID)
		}},
		{"source card mismatch", "card_not_displayed", func(t *testing.T, db *sql.DB, _ *Request, _ *conversation.CardRef, source conversation.Turn) {
			runPriceSQL(t, db, "UPDATE conversation_turn SET result_json=json_set(result_json,'$.cards[0].variant_id','expensive') WHERE request_id=?", source.RequestID)
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			db := foodDB(t)
			in, source := seedCardPriceRequest(t, db, cardPriceSnapshot)
			ref := *in.CardRef
			test.edit(t, db, &in, &ref, source)
			got, err := readCardPrice(t.Context(), db, in, ref)
			if err != nil || got.Status != "invalid_reference" || got.Reason != test.reason {
				t.Fatalf("unexpected outcome %+v, %v", got, err)
			}
			if got.MenuSQL || !got.ReadAt.IsZero() || got.PriceFen != nil || len(got.Sources) != 0 ||
				got.RestaurantID != "" || got.FoodID != "" || got.VariantID != "" || got.RestaurantName != "" || got.FoodName != "" {
				t.Fatalf("invalid reference queried menu or exposed facts: %+v", got)
			}
			expectReferenceSQL := test.reason != "reference_fields_required" && test.reason != "unbound_reference"
			if got.ReferenceSQL != expectReferenceSQL {
				t.Fatalf("reference SQL executed = %v, want %v", got.ReferenceSQL, expectReferenceSQL)
			}
		})
	}
}

func TestReadCardPriceVenueNavigation(t *testing.T) {
	for _, test := range []struct {
		name, snapshot, status string
		navigation             bool
	}{
		{"displayed preview", `{"kind":"answer","text":"菜单","restaurant_cards":[{"restaurant_id":"r","preview":[{"restaurant_id":"r","food_id":"f","variant_id":"cheap"}]}]}`, "priced", false},
		{"displayed alternative", `{"kind":"recommendation","text":"推荐","alternatives":[{"restaurant_id":"r","food_id":"f","variant_id":"cheap"}]}`, "priced", false},
		{"admitted full menu navigation", `{"kind":"answer","text":"菜单","restaurant_cards":[{"restaurant_id":"r","preview":[]}]}`, "priced", true},
		{"full menu can select another variant of preview food", `{"kind":"answer","text":"菜单","restaurant_cards":[{"restaurant_id":"r","preview":[{"restaurant_id":"r","food_id":"f","variant_id":"expensive"}]}]}`, "priced", true},
		{"venue cannot authorize contradictory standalone card", `{"kind":"answer","text":"菜单","cards":[{"restaurant_id":"r","food_id":"f","variant_id":"expensive"}],"restaurant_cards":[{"restaurant_id":"r","preview":[]}]}`, "invalid_reference", false},
		{"wrong parent does not authorize preview", `{"kind":"answer","text":"菜单","restaurant_cards":[{"restaurant_id":"r","preview":[]},{"restaurant_id":"other","preview":[{"restaurant_id":"r","food_id":"f","variant_id":"cheap"}]}]}`, "invalid_reference", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			db := foodDB(t)
			in, _ := seedCardPriceRequest(t, db, test.snapshot)
			got, err := readCardPrice(t.Context(), db, in, *in.CardRef)
			if err != nil || got.Status != test.status || got.MenuNavigation != test.navigation ||
				(got.MenuSQL != (test.status == "priced")) {
				t.Fatalf("unexpected outcome %+v, %v", got, err)
			}
			if test.status == "priced" && (got.PriceFen == nil || *got.PriceFen != 1500) {
				t.Fatalf("wrong venue or specification: %+v", got)
			}
			if test.navigation {
				runPriceSQL(t, db, "INSERT INTO restaurant(id,code,name) VALUES('other','other','外店'); UPDATE food SET restaurant_id='other',variants_json=json_set(variants_json,'$[0].price_yuan','foreign price')")
				moved, err := readCardPrice(t.Context(), db, in, *in.CardRef)
				if err != nil || moved.Status != "reference_mismatch" || moved.PriceFen != nil || moved.RestaurantName != "" || !moved.MenuNavigation {
					t.Fatalf("venue-navigation fallback leaked another venue: %+v, %v", moved, err)
				}
			}
		})
	}
}

func TestReadCardPriceCancellationAndDeadline(t *testing.T) {
	db := foodDB(t)
	in, _ := seedCardPriceRequest(t, db, cardPriceSnapshot)
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	expired, stop := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer stop()
	for _, test := range []struct {
		ctx    context.Context
		err    error
		reason string
	}{
		{canceled, context.Canceled, "context_canceled"},
		{expired, context.DeadlineExceeded, "deadline_exceeded"},
	} {
		t.Run(test.reason, func(t *testing.T) {
			got, err := readCardPrice(test.ctx, db, in, *in.CardRef)
			if !errors.Is(err, test.err) || got.Status != "execution_error" || got.Reason != test.reason ||
				got.ReferenceSQL || got.MenuSQL || !got.ReadAt.IsZero() || got.PriceFen != nil {
				t.Fatalf("unexpected outcome %+v, %v", got, err)
			}
		})
	}
}

func TestReadCardPriceDeadlineWhileWaitingForConnection(t *testing.T) {
	db := foodDB(t)
	in, _ := seedCardPriceRequest(t, db, cardPriceSnapshot)
	db.SetMaxOpenConns(1)
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	waitCount := db.Stats().WaitCount
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Millisecond)
	defer cancel()
	got, err := readCardPrice(ctx, db, in, *in.CardRef)
	if !errors.Is(err, context.DeadlineExceeded) || got.Status != "execution_error" || got.Reason != "deadline_exceeded" ||
		got.ReferenceSQL || got.MenuSQL || db.Stats().WaitCount <= waitCount {
		t.Fatalf("expected deadline while waiting for connection: %+v, %v", got, err)
	}
}
