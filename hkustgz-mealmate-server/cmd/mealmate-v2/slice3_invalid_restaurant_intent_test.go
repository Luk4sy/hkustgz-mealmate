package main

import (
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"trpc.group/trpc-go/trpc-agent-go/model"
)

const invalidRestaurantInput = "推荐沙县小吃，但不要猪肉。"

func invalidRestaurantIntent() remediationIntent {
	return remediationIntent{
		Kind: "recommend", Seq: 1, Clauses: []remediationClause{
			{"exclude_ingredient", "猪肉", "hard", "不要猪肉"},
			{"restaurant", "bad-id", "hard", "沙县小吃"},
		},
	}
}

func TestSlice3InvalidDeclaredRestaurantRetainsHardClause(t *testing.T) {
	for _, name := range []string{"restaurant_last", "restaurant_first"} {
		t.Run(name, func(t *testing.T) {
			f := newPreferenceFixture(t)
			run := f.start(t, f.conversation(t), "invalid-restaurant", invalidRestaurantInput)
			run.rawCatalog = true

			intent := invalidRestaurantIntent()
			if name == "restaurant_first" {
				slices.Reverse(intent.Clauses)
			}
			args := slice3Encode(t, remediationSearch(intent, nil))
			callID := run.send("search_dishes", args)
			run.next = nextCatalogRequest(t, f.provider)
			firstWire := run.next.toolReceipt(t, callID)
			first := slice3Decode[slice3Receipt](t, []byte(slice3Encode(t, firstWire)))
			requireSlice3Receipt(t, "unknown restaurant", first, "not_executed", "invalid_restaurant_id")
			remediationRequireNoEvidence(t, run)
			checkpoint := invalidRestaurantCheckpoint(t, run)

			run.next.answer(t, callID, "search_dishes", args)
			run.calls++
			run.next = nextCatalogRequest(t, f.provider)
			var receipts []map[string]any
			for _, message := range run.next.Request.Messages {
				if message.Role == model.RoleTool && message.ToolID == callID {
					receipts = append(receipts, slice3Decode[map[string]any](t, []byte(message.Content)))
				}
			}
			if len(receipts) != 2 || !reflect.DeepEqual(firstWire, receipts[1]) || invalidRestaurantCheckpoint(t, run) != checkpoint {
				t.Fatalf("exact Call replay changed the rejection receipt or checkpoint: %v", receipts)
			}

			correction := remediationIntent{Kind: "recommend", Seq: 1, Clauses: []remediationClause{
				{"restaurant", "r1", "hard", "沙县小吃"},
			}}
			corrected := run.tool("search_dishes", slice3Encode(t, remediationSearch(correction, nil)))
			if corrected.Status == "ok" {
				ref := slice3Dish("r1", "f2")
				result := run.finish("recommend", "zh-CN", slice3Select(corrected, ref))
				requireSlice3DishResult(t, result, "recommend", ref, 1000)
				t.Fatalf("restaurant correction dropped the hard clause: initial receipt=%s, journal=%d, published through SSE, Snapshot, Locate and History: %+v",
					first.Code, checkpoint, result)
			}

			requireSlice3Receipt(t, "restaurant correction leaves the hard clause in force", corrected, "not_executed", "ingredients_unverified")
			if checkpoint != 1 {
				t.Fatalf("the original rejection must checkpoint the exact source clause once, found %d", checkpoint)
			}
			remediationRequireNoEvidence(t, run)
			publishPreferenceQuestion(t, run, "ingredients_unverified", "zh-CN", "食材")
		})
	}
}

func invalidRestaurantCheckpoint(t *testing.T, run *slice3Run) int {
	t.Helper()
	var count int
	if err := run.fixture.service.runtimeDB.QueryRowContext(t.Context(), `
SELECT COUNT(*) FROM v2_catalog_pending_addition WHERE run_id=? AND input_seq=1
AND kind='exclude_ingredient' AND value='猪肉' AND code='ingredients_unverified'`, run.id).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func TestSlice3InvalidDeclaredRestaurantRejectsUnverifiedEnvelopes(t *testing.T) {
	for _, tc := range []struct {
		name string
		rev  int
		last remediationClause
		code string
	}{
		{"incorrect_quote", 1, remediationClause{"exclude_taste", "辣", "hard", "不要辣"}, "invalid_intent_source"},
		{"duplicate_clause", 1, remediationClause{"exclude_ingredient", "猪肉", "hard", "不要猪肉"}, "invalid_arguments"},
		{"wrong_source_revision", 2, remediationClause{"restaurant", "bad-id", "hard", "沙县小吃"}, "invalid_intent_source"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPreferenceFixture(t)
			run := f.start(t, f.conversation(t), "invalid-envelope", invalidRestaurantInput)
			run.rawCatalog = true

			intent := invalidRestaurantIntent()
			intent.Seq = tc.rev
			intent.Clauses = append(intent.Clauses, tc.last)
			got := run.tool("search_dishes", slice3Encode(t, remediationSearch(intent, nil)))
			if invalidRestaurantCheckpoint(t, run) != 0 {
				t.Fatal("invalid declaration checkpointed a clause")
			}
			requireSlice3Receipt(t, "whole declaration requires valid provenance and shape", got, "not_executed", tc.code)
			remediationRequireNoEvidence(t, run)
		})
	}
}

func TestSlice3InvalidDeclaredRestaurantRetainsHardClauseAcrossAppend(t *testing.T) {
	f := newPreferenceFixture(t)
	run := f.start(t, f.conversation(t), "invalid-restaurant-append", invalidRestaurantInput)
	run.rawCatalog = true
	first := run.tool("search_dishes", slice3Encode(t, remediationSearch(invalidRestaurantIntent(), nil)))
	requireSlice3Receipt(t, "unknown restaurant", first, "not_executed", "invalid_restaurant_id")

	for i, next := range []struct{ clientID, text string }{
		{"append-2", "沙县小吃，继续推荐。"},
		{"append-3", "还是优先沙县小吃吧。"},
	} {
		rev := i + 2
		queued := catalogIntegrationJSON(t, f.server, "POST", run.path()+"/inputs",
			slice3Encode(t, map[string]string{"client_input_id": next.clientID, "text": next.text}), 202)
		if queued["seq"] != float64(rev) {
			t.Fatalf("want input revision %d, got %v", rev, queued)
		}
		stale := run.tool("finish", `{"kind":"chat","locale":"zh-CN"}`)
		requireSlice3Receipt(t, "earlier revision cannot publish after append", stale, "not_executed", "input_changed")
		intent := remediationIntent{Kind: "recommend", Seq: rev, Clauses: []remediationClause{
			{"restaurant", "r1", "hard", "沙县小吃"},
		}}
		got := run.tool("search_dishes", slice3Encode(t, remediationSearch(intent, nil)))
		requireSlice3Receipt(t, "new input preserves the earlier hard clause", got, "not_executed", "ingredients_unverified")
		if got.InputRev != rev {
			t.Fatalf("receipt ran against input %d, want %d", got.InputRev, rev)
		}
		remediationRequireNoEvidence(t, run)
	}
	result := run.publish(slice3Encode(t, preferenceDialogue("ingredients_unverified", "zh-CN", 3)))
	if result.Kind != "clarify" || len(result.Items) != 0 || len(result.Alternatives) != 0 {
		t.Fatalf("the latest input must receive a clarification without cards: %+v", result)
	}
}

func TestSlice3InvalidDeclaredRestaurantRetainsHardClauseAfterSettlementAndRestart(t *testing.T) {
	for _, status := range []string{"cancelled", "failed"} {
		t.Run(status, func(t *testing.T) {
			dir := t.TempDir()
			runtimePath := filepath.Join(dir, "runtime.sqlite")
			before := filepath.Join(dir, "menu-before.sqlite")
			var conversation, sourceRun string
			if !t.Run("settle", func(t *testing.T) {
				f := openSlice3HistoryFixture(t, runtimePath, before, preferenceMenuSetup)
				conversation = f.conversation(t)
				run := f.start(t, conversation, "invalid-restaurant-settle", invalidRestaurantInput)
				sourceRun = run.id
				run.rawCatalog = true

				got := run.tool("search_dishes", slice3Encode(t, remediationSearch(invalidRestaurantIntent(), nil)))
				requireSlice3Receipt(t, "unknown restaurant", got, "not_executed", "invalid_restaurant_id")
				if status == "cancelled" {
					catalogIntegrationJSON(t, f.server, "POST", run.path()+"/cancel", "{}", 200)
				} else {
					select {
					case run.next.Reply <- &model.Response{Done: true, Error: &model.ResponseError{
						Type: "server_error", Message: "controlled provider failure",
					}}:
					case <-time.After(4 * time.Second):
						t.Fatal("SDK did not receive controlled failure")
					}
					close(run.next.Reply)
					run.next = catalogModelRequest{}
				}
				catalogIntegrationRequest(t, f.server, "GET", run.path()+"/events", "", 200)
				snapshot := catalogIntegrationJSON(t, f.server, "GET", run.path(), "", 200)
				if snapshot["status"] != status {
					t.Fatalf("want Run status %q, got %v", status, snapshot)
				}
				run.assertNoPublication()
			}) {
				return
			}

			after := filepath.Join(dir, "menu-after.sqlite")
			f := openSlice3HistoryFixture(t, runtimePath, after, preferenceMenuSetup)
			if bootstrapSHA(t, before) != bootstrapSHA(t, after) {
				t.Fatal("restart fixture changed the Catalog digest")
			}
			var pending int
			if err := f.service.runtimeDB.QueryRowContext(t.Context(), `
SELECT COUNT(*) FROM v2_constraint_state s, json_each(s.state_json, '$.pending_intent') p
WHERE s.run_id=? AND json_extract(p.value,'$.run_id')=?
  AND json_extract(p.value,'$.source_input_seq')=1
  AND json_extract(p.value,'$.kind')='exclude_ingredient'
  AND json_extract(p.value,'$.value')='猪肉'`, sourceRun, sourceRun).Scan(&pending); err != nil || pending != 1 {
				t.Fatalf("settlement lost the original hard clause provenance, count=%d err=%v", pending, err)
			}
			run := f.start(t, conversation, "after-invalid-restaurant", "按原条件继续推荐。")
			run.rawCatalog = true
			intent := remediationIntent{Kind: "recommend", Seq: 1}
			got := run.tool("search_dishes", slice3Encode(t, remediationSearch(intent, nil)))
			requireSlice3Receipt(t, "a new Run after restart inherits the restriction", got, "not_executed", "ingredients_unverified")
			remediationRequireNoEvidence(t, run)
			publishPreferenceQuestion(t, run, "ingredients_unverified", "zh-CN", "食材")
		})
	}
}

func TestSlice3DeclaredEntityConflictRetainsHardClause(t *testing.T) {
	for _, tc := range []struct {
		name, input, kind string
		entities          []remediationClause
	}{
		{"restaurants", "推荐沙县小吃或兰州拉面，不要猪肉。", "recommend", []remediationClause{
			{"restaurant", "r1", "hard", "沙县小吃"},
			{"restaurant", "r2", "hard", "兰州拉面"},
		}},
		{"dishes", "沙县小吃的土豆盖饭和鸡肉盖饭，不要猪肉。", "fact", []remediationClause{
			{"food", "f2", "hard", "土豆盖饭"},
			{"food", "f4", "hard", "鸡肉盖饭"},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPreferenceFixture(t)
			run := f.start(t, f.conversation(t), "entity-conflict", tc.input)
			run.rawCatalog = true
			intent := remediationIntent{Kind: tc.kind, Seq: 1, Clauses: append(tc.entities,
				remediationClause{"exclude_ingredient", "猪肉", "hard", "不要猪肉"})}
			got := run.tool("search_dishes", slice3Encode(t, remediationSearch(intent, nil)))
			requireSlice3Receipt(t, "conflicting entity selections", got, "not_executed", "entity_conflict")
			remediationRequireNoEvidence(t, run)

			correction := remediationIntent{Kind: "recommend", Seq: 1, Clauses: []remediationClause{
				{"restaurant", "r1", "hard", "沙县小吃"},
			}}
			got = run.tool("search_dishes", slice3Encode(t, remediationSearch(correction, nil)))
			requireSlice3Receipt(t, "entity correction leaves the hard clause in force", got, "not_executed", "ingredients_unverified")
			publishPreferenceQuestion(t, run, "ingredients_unverified", "zh-CN", "食材")
		})
	}
}
