package httpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/conversation"
	"trpc.group/trpc-go/trpc-agent-go/model"
)

var phase1BDateFriday = time.Date(2026, 11, 27, 4, 17, 0, 0, time.UTC)

func phase1BDateDialogue(t *testing.T, now time.Time) *phaseDialogue {
	t.Helper()
	d := &phaseDialogue{newDialogueRunWithClock(t, func() time.Time { return now }), make(chan error, 1)}
	d.seedMenu()
	d.sql(`UPDATE restaurant SET hours_json='[{"weekdays":[5],"start_minute":660,"end_minute":780,"parse_status":"parsed"}]', closed_weekdays_json='[6]' WHERE id='n'`)
	d.sql(`UPDATE restaurant SET hours_json='[{"weekdays":[6],"start_minute":720,"end_minute":730,"parse_status":"parsed"}]', closed_weekdays_json='[5]' WHERE id='r'`)
	d.sql(`UPDATE food SET name=name || '饭' WHERE restaurant_id='n'`)
	for _, item := range []struct {
		id    string
		price float64
	}{{"r1", 15}, {"r3", 15.01}, {"r4", 16}} {
		d.sql("UPDATE food SET variants_json=json_set(variants_json,'$[0].price_yuan',?) WHERE id=?", item.price, item.id)
	}
	attachPhase1BProposalOnly(d)

	// Exercise the same HTTP handlers over an ephemeral loopback port. The
	// adapter lets the shared route/replay assertions consume the wire response.
	server := httptest.NewServer(d.handler)
	t.Cleanup(server.Close)
	client := server.Client()
	client.Timeout = 10 * time.Second
	d.request = func(method, path, token, body string) *httptest.ResponseRecorder {
		req, err := http.NewRequestWithContext(t.Context(), method, server.URL+"/api/v1/"+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		record := httptest.NewRecorder()
		record.WriteHeader(res.StatusCode)
		if _, err := io.Copy(record, res.Body); err != nil {
			t.Fatal(err)
		}
		return record
	}
	return d
}

type phase1BDatePatch struct {
	field, value, quote string
}

func phase1BDateSearch(id, scope string, base bool, patches ...phase1BDatePatch) dialogueScript {
	return func(_ context.Context, req *model.Request) (model.Message, error) {
		args := map[string]any{"scope": scope}
		if base || len(patches) > 0 {
			in, err := phase1BInput(req)
			if err != nil {
				return model.Message{}, err
			}
			if base {
				if in.Meal == nil {
					return model.Message{}, fmt.Errorf("no saved meal in model context")
				}
				args["base"] = map[string]string{"meal_ref": in.Meal.Ref, "version": in.Meal.Version}
			}
			items := make([]map[string]any, 0, len(patches))
			for _, p := range patches {
				items = append(items, map[string]any{"field": p.field, "op": "set", "value": p.value,
					"source": map[string]string{"user_message_id": in.MessageID, "quote": p.quote}})
			}
			if len(items) > 0 {
				args["patches"] = items
			}
		}
		raw, err := json.Marshal(args)
		return phase1BCall("search_menu", id, string(raw)), err
	}
}

type phase1BDateReceipt struct {
	phaseMenuResult
	At string
}

func phase1BCheckDateReceipt(t *testing.T, raw json.RawMessage, at, budget string, want map[string]*float64, future bool) (phase1BDateReceipt, error) {
	t.Helper()
	var got phase1BDateReceipt
	if err := json.Unmarshal(raw, &got.phaseMenuResult); err != nil {
		return got, err
	}
	if got.Data == nil {
		return got, fmt.Errorf("no actual menu query result: %s", raw)
	}
	var query struct {
		Data struct {
			Criteria struct{ At string }
		}
	}
	if err := json.Unmarshal(raw, &query); err != nil {
		return got, err
	}
	got.At = query.Data.Criteria.At
	if got.At != at || got.Data.ID == "" ||
		(budget == "") != (got.Data.Criteria.Budget == nil) ||
		budget != "" && *got.Data.Criteria.Budget != budget {
		return got, fmt.Errorf("query expected time %s and budget %q: %s", at, budget, raw)
	}
	prices := map[string]float64{}
	unknown := []string{}
	for _, c := range got.Data.Candidates {
		price, ok := want[c.ID]
		if !ok || (c.Price == nil) != (price == nil) || price != nil && *c.Price != *price {
			return got, fmt.Errorf("unexpected candidate %s and price in %s", c.ID, raw)
		}
		if c.Price == nil {
			unknown = append(unknown, c.ID)
		} else {
			prices[c.ID] = *c.Price
		}
	}
	if len(got.Data.Candidates) != len(want) || len(prices)+len(unknown) != len(want) {
		return got, fmt.Errorf("expected %d candidates, got %s", len(want), raw)
	}
	if future && !slices.ContainsFunc(got.Warnings, func(s string) bool {
		return strings.Contains(s, "营业安排") && strings.Contains(s, "库存") && strings.Contains(s, "供餐")
	}) {
		return got, fmt.Errorf("missing warning on scheduled recommendations: %s", raw)
	}
	t.Logf("query_at=%s known_candidate_prices=%v unknown_prices=%v", got.At, prices, unknown)
	return got, nil
}

func phase1BDateFinalize(got phase1BDateReceipt, update bool) model.Message {
	ids := make([]string, 0, 3)
	for _, c := range got.Data.Candidates[:min(3, len(got.Data.Candidates))] {
		ids = append(ids, c.ID)
	}
	var updates []string
	if update {
		updates = []string{got.Data.ID}
	}
	return phase1BCall("finalize_turn", "done", phase1BFinalize("recommend", &got.Data.ID, ids, nil, nil, updates...))
}

func phase1BCheckDateGate(t *testing.T, d *phaseDialogue, turn conversation.Turn, err error) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), "final verification") || string(turn.Result) != "null" {
		t.Fatalf("recommendation did not stop at S-T14: result=%s, err=%v", turn.Result, err)
	}
	response := d.request("GET", "conversations/"+d.conv+"/messages", d.token, "")
	var history conversation.HistoryPage
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &history) != nil {
		t.Fatalf("history HTTP %d: %s", response.Code, response.Body)
	}
	for _, message := range history.Items {
		if message.ID == turn.AssistantMessage {
			if message.Status != "failed" || message.Text != "" || string(message.Result) != "null" {
				t.Fatalf("history contains unpublished answer: %+v", message)
			}
			return
		}
	}
	t.Fatal("failed assistant turn missing from history")
}

// AF-AT33/34/44/48. Candidates gated by the weekly openings at the bound
// campus date. The Saturday window also distinguishes noon from Friday's clock.
func TestPhase1BTargetDateMenu(t *testing.T) {
	friday := map[string]*float64{"n1-v": new(15.0), "n2-v": new(13.0), "expensive-v": new(15.01), "unknown-v": nil}
	saturday := map[string]*float64{"r1-v": new(15.0), "r2-v": new(12.0)}
	t.Run("new meal defaults to campus Friday", func(t *testing.T) {
		d := phase1BDateDialogue(t, phase1BDateFriday)
		turn, err := d.turn("default", "帮我选一餐", "failed", 2,
			phase1BDateSearch("default-search", "new_meal", false),
			afterPhase1BTool("search_menu", "default-search", func(raw json.RawMessage) (model.Message, error) {
				got, err := phase1BCheckDateReceipt(t, raw, "2026-11-27T12:17:00+08:00", "", friday, false)
				if err != nil {
					return model.Message{}, err
				}
				return phase1BDateFinalize(got, true), nil
			}),
		)
		phase1BCheckDateGate(t, d, turn, err)
	})
	t.Run("Saturday lunch and empty requery", func(t *testing.T) {
		d := phase1BDateDialogue(t, phase1BDateFriday)
		var firstID string
		turn, err := d.turn("saturday", "明天午饭最多15元", "failed", 3,
			phase1BDateSearch("saturday-search", "new_meal", false,
				phase1BDatePatch{"date", "2026-11-28", "明天"}, phase1BDatePatch{"meal", "lunch", "午饭"}, phase1BDatePatch{"max_budget_yuan", "15", "最多15元"}),
			afterPhase1BTool("search_menu", "saturday-search", func(raw json.RawMessage) (model.Message, error) {
				got, err := phase1BCheckDateReceipt(t, raw, "2026-11-28T12:00:00+08:00", "15", saturday, true)
				if err != nil {
					return model.Message{}, err
				}
				firstID = got.Data.ID
				return phase1BCall("search_menu", "requery", `{}`), nil
			}),
			afterPhase1BTool("search_menu", "requery", func(raw json.RawMessage) (model.Message, error) {
				got, err := phase1BCheckDateReceipt(t, raw, "2026-11-28T12:00:00+08:00", "15", saturday, true)
				if err != nil {
					return model.Message{}, err
				}
				if got.Data.ID == firstID {
					return model.Message{}, fmt.Errorf("requery reused its old query ID")
				}
				return phase1BDateFinalize(got, true), nil
			}),
		)
		phase1BCheckDateGate(t, d, turn, err)
	})
	withoutSeen := maps.Clone(saturday)
	delete(withoutSeen, "r1-v")
	seed := func(d *phaseDialogue) {
		// S-T14 is gated. Seed the state that a completed Friday round
		// would have saved when planning for Saturday.
		d.sql(`INSERT INTO meal_search(conversation_id,state_json) VALUES (?,?)`, d.conv,
			`{"at":"2026-11-27T04:17:00Z","seen_food_ids":{},"phase_1b":{"meal_ref":"planned","version":"v1","date":"2026-11-28","meal":"lunch","keyword":"饭","max_budget_yuan":15,"target_count":2,"seen_food_ids":{"r1":true}}}`)
	}
	for _, tc := range []struct {
		name string
		now  time.Time
	}{{"next batch from planned meal", phase1BDateFriday}, {"next batch on the target day", phase1BDateFriday.AddDate(0, 0, 1)}} {
		t.Run(tc.name, func(t *testing.T) {
			d := phase1BDateDialogue(t, tc.now)
			seed(d)
			turn, err := d.turn("batch", "换一批", "failed", 2,
				phase1BDateSearch("batch-search", "next_batch", true),
				afterPhase1BTool("search_menu", "batch-search", func(raw json.RawMessage) (model.Message, error) {
					got, err := phase1BCheckDateReceipt(t, raw, "2026-11-28T12:00:00+08:00", "15", withoutSeen, tc.now.Equal(phase1BDateFriday))
					if err != nil {
						return model.Message{}, err
					}
					if got.Status != "partial" {
						return model.Message{}, fmt.Errorf("expected partial after skipping the shown food: %s", raw)
					}
					return phase1BDateFinalize(got, false), nil
				}),
			)
			phase1BCheckDateGate(t, d, turn, err)
		})
	}
	t.Run("only a sourced date amendment returns to Friday", func(t *testing.T) {
		d := phase1BDateDialogue(t, phase1BDateFriday)
		seed(d)
		var amended model.Message
		turn, err := d.turn("amend-date", "改成今天", "failed", 4,
			func(ctx context.Context, req *model.Request) (model.Message, error) {
				var err error
				amended, err = phase1BDateSearch("amended", "current_meal", true,
					phase1BDatePatch{"date", "2026-11-27", "改成今天"})(ctx, req)
				if err != nil {
					return model.Message{}, err
				}
				return phase1BDateSearch("bad-source", "current_meal", true,
					phase1BDatePatch{"date", "2026-11-27", "用户明确指定周五"})(ctx, req)
			},
			afterPhase1BTool("search_menu", "bad-source", func(raw json.RawMessage) (model.Message, error) {
				var got phaseMenuResult
				if json.Unmarshal(raw, &got) != nil || got.Status != "constraint_conflict" || got.Data != nil {
					return model.Message{}, fmt.Errorf("unauthorized date did not fail: %s", raw)
				}
				return phase1BCall("search_menu", "still-saturday", `{}`), nil
			}),
			afterPhase1BTool("search_menu", "still-saturday", func(raw json.RawMessage) (model.Message, error) {
				if _, err := phase1BCheckDateReceipt(t, raw, "2026-11-28T12:00:00+08:00", "15", withoutSeen, true); err != nil {
					return model.Message{}, err
				}
				return amended, nil
			}),
			afterPhase1BTool("search_menu", "amended", func(raw json.RawMessage) (model.Message, error) {
				got, err := phase1BCheckDateReceipt(t, raw, "2026-11-27T12:00:00+08:00", "15", map[string]*float64{"n1-v": new(15.0), "n2-v": new(13.0)}, false)
				if err != nil {
					return model.Message{}, err
				}
				if got.Data.Criteria.Meal == nil || *got.Data.Criteria.Meal != "lunch" ||
					got.Data.Criteria.Keyword == nil || *got.Data.Criteria.Keyword != "饭" {
					return model.Message{}, fmt.Errorf("date amendment replaced other conditions: %s", raw)
				}
				return phase1BDateFinalize(got, true), nil
			}),
		)
		phase1BCheckDateGate(t, d, turn, err)
		if saved := d.searchState(); saved == nil || saved.Phase1B.Date != "2026-11-28" || saved.Phase1B.Version != "v1" {
			t.Fatalf("unpublished amendment changed persisted state: %+v", saved)
		}
	})
}

func TestPhase1BMissingPriceDateWarning(t *testing.T) {
	const futureWarning = "按目标日期的已收录菜单和营业安排推荐，无法确认当天实际供餐或库存。"
	for _, tc := range []struct {
		day, date    string
		wantWarnings []string
	}{
		{"今天", "2026-11-27", []string{}},
		{"明天", "2026-11-28", []string{futureWarning}},
	} {
		t.Run(tc.day, func(t *testing.T) {
			d := phase1BDateDialogue(t, phase1BDateFriday)
			d.sql(`UPDATE restaurant SET hours_json='[{"weekdays":[5,6],"start_minute":660,"end_minute":780,"parse_status":"parsed"}]', closed_weekdays_json='[]' WHERE id='n'`)
			d.sql(`UPDATE restaurant SET active=0 WHERE id='r'`)
			d.sql(`UPDATE food SET variants_json=json_set(variants_json,'$[0].price_yuan',null) WHERE restaurant_id='n'`)

			var got struct {
				Status string
				Data   json.RawMessage
				Issues []struct {
					ID   string `json:"issue_id"`
					Code string
				}
				Warnings []string
			}
			turn, err := d.turn("missing-price", tc.day+"午饭最多15元", "failed", 2,
				phase1BDateSearch("search", "new_meal", false,
					phase1BDatePatch{"date", tc.date, tc.day}, phase1BDatePatch{"meal", "lunch", "午饭"},
					phase1BDatePatch{"max_budget_yuan", "15", "最多15元"}),
				afterPhase1BTool("search_menu", "search", func(raw json.RawMessage) (model.Message, error) {
					if err := json.Unmarshal(raw, &got); err != nil {
						return model.Message{}, err
					}
					if got.Status != "needs_clarification" || string(got.Data) != "null" ||
						len(got.Issues) != 1 || got.Issues[0].Code != "menu_evidence_missing" || got.Issues[0].ID == "" {
						return model.Message{}, fmt.Errorf("unexpected missing-price receipt: %s", raw)
					}
					args := fmt.Sprintf(`{"action":"clarify","issue_id":%q,"query_id":null,"variant_ids":[],"fact_ids":[],"template_id":null,"meal_update":null,"choice_ref":null,"phrase_ids":[]}`, got.Issues[0].ID)
					return phase1BCall("finalize_turn", "clarify", args), nil
				}),
			)
			phase1BCheckDateGate(t, d, turn, err)
			warnings, err := json.Marshal(got.Warnings)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("search_menu status=%s issue=%s data=%s warnings=%s", got.Status, got.Issues[0].Code, got.Data, warnings)
			if got.Warnings == nil || !slices.Equal(got.Warnings, tc.wantWarnings) {
				t.Fatalf("warnings=%s, want %q", warnings, tc.wantWarnings)
			}
		})
	}
}

// AF-AT44: starting a separate meal resets old conditions, including any
// conditions already bound earlier in the same SDK run.
func TestPhase1BNewMealFromFutureMeal(t *testing.T) {
	for _, tc := range []struct {
		name string
		bind bool
	}{{"direct", false}, {"after_current_meal_query", true}} {
		t.Run(tc.name, func(t *testing.T) {
			d := phase1BDateDialogue(t, phase1BDateFriday)
			const saved = `{"at":"2026-11-27T04:17:00Z","seen_food_ids":{},"phase_1b":{"meal_ref":"planned","version":"v1","date":"2026-11-28","meal":"lunch","keyword":"饭","restaurant_id":"r","preference":"清淡","max_budget_yuan":15,"target_count":2,"exclusions":[{"id":"avoid","term":"辣","evidence_status":"specified"}],"seen_food_ids":{"n1":true,"r1":true},"last_restaurant_ids":["r"],"excluded_restaurant_ids":["n"]}}`
			d.sql(`INSERT INTO meal_search(conversation_id,state_json) VALUES (?,?)`, d.conv, saved)
			const staleBase = `{"scope":"new_meal","base":{"meal_ref":"planned","version":"stale"}}`
			const userRequest = "帮我重新开一餐"
			authorizeNew := func(_ context.Context, req *model.Request) (model.Message, error) {
				in, err := phase1BInput(req)
				return phase1BCall("search_menu", "new", fmt.Sprintf(
					`{"scope":"new_meal","base":{"meal_ref":"planned","version":"v1"},"scope_source":{"user_message_id":%q,"quote":%q}}`,
					in.MessageID, userRequest)), err
			}
			var scripts []dialogueScript
			if tc.bind {
				scripts = append(scripts, phase1BDateSearch("old", "current_meal", false),
					afterPhase1BTool("search_menu", "old", func(raw json.RawMessage) (model.Message, error) {
						_, err := phase1BCheckDateReceipt(t, raw, "2026-11-28T12:00:00+08:00", "15", map[string]*float64{"r2-v": new(12.0)}, true)
						return phase1BCall("search_menu", "stale", staleBase), err
					}))
				scripts = append(scripts, func(ctx context.Context, req *model.Request) (model.Message, error) {
					check := afterPhase1BTool("search_menu", "stale", func(raw json.RawMessage) (model.Message, error) {
						var got phaseMenuResult
						if json.Unmarshal(raw, &got) != nil || got.Status != "constraint_conflict" || got.Data != nil ||
							len(got.Issues) != 1 || got.Issues[0].Code != "meal_version_conflict" {
							return model.Message{}, fmt.Errorf("stale meal version must be rejected: %s", raw)
						}
						return authorizeNew(ctx, req)
					})
					return check(ctx, req)
				})
			} else {
				scripts = append(scripts, authorizeNew)
			}
			scripts = append(scripts, afterPhase1BTool("search_menu", "new", func(raw json.RawMessage) (model.Message, error) {
				friday := map[string]*float64{"n1-v": new(15.0), "n2-v": new(13.0), "expensive-v": new(15.01), "unknown-v": nil}
				got, err := phase1BCheckDateReceipt(t, raw, "2026-11-27T12:17:00+08:00", "", friday, false)
				if err != nil {
					return model.Message{}, err
				}
				var receipt struct {
					Data struct{ Conditions conversation.Phase1BMeal }
				}
				if err := json.Unmarshal(raw, &receipt); err != nil {
					return model.Message{}, err
				}
				want := conversation.Phase1BMeal{Date: "2026-11-27", Target: 3}
				if !reflect.DeepEqual(receipt.Data.Conditions, want) {
					return model.Message{}, fmt.Errorf("new meal inherited old conditions: %+v", receipt.Data.Conditions)
				}
				return phase1BDateFinalize(got, true), nil
			}))
			turn, err := d.turn("new-meal", userRequest, "failed", len(scripts), scripts...)
			phase1BCheckDateGate(t, d, turn, err)
			if state := d.searchState(); state == nil || state.Phase1B.Date != "2026-11-28" || state.Phase1B.Version != "v1" {
				t.Fatalf("new meal changed state before S-T14: %+v", state)
			}
		})
	}
}
