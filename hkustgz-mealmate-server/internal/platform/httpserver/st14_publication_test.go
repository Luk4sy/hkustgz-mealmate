package httpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/conversation"
	"trpc.group/trpc-go/trpc-agent-go/model"
)

func TestST14CommittedMealKeepsBudgetOnRequeryAndNextBatch(t *testing.T) {
	d := st14Dialogue(t)
	d.sql("UPDATE food SET active=1 WHERE id='expensive'")
	var firstID string
	o := st14Send(t, d, st14MealRequest, st14Search(),
		afterPhase1BTool("search_menu", "query", func(raw json.RawMessage) (model.Message, error) {
			got, err := st14SearchResult(raw, "success", "n1-v", "n2-v")
			if err != nil {
				return model.Message{}, err
			}
			firstID = got.Data.ID
			return phase1BCall("search_menu", "repeat", `{}`), nil
		}),
		afterPhase1BTool("search_menu", "repeat", func(raw json.RawMessage) (model.Message, error) {
			got, err := st14SearchResult(raw, "success", "n1-v", "n2-v")
			if err != nil {
				return model.Message{}, err
			}
			if got.Data.ID == firstID || got.Data.Criteria.Budget == nil || *got.Data.Criteria.Budget != "15" {
				return model.Message{}, fmt.Errorf("requery lost the budget or kept the invalidated ID: %s", raw)
			}
			return st14Proposal("finish", "recommend", got.Data.ID, "n1-v"), nil
		}))
	o.want(t, "completed", "recommendation", 3)
	checkST14Card(t, o.result, "n1-v", 15)
	for range o.calls {
		<-d.model.prompts
	}

	turn, err := d.turn("batch", "换一批", "completed", 2, phase1BDateSearch("batch", "next_batch", true),
		afterPhase1BTool("search_menu", "batch", func(raw json.RawMessage) (model.Message, error) {
			got, err := st14SearchResult(raw, "success", "n2-v")
			if err != nil {
				return model.Message{}, err
			}
			if got.Data.Criteria.Budget == nil || *got.Data.Criteria.Budget != "15" {
				return model.Message{}, fmt.Errorf("next batch lost the committed budget: %s", raw)
			}
			return st14Proposal("finish", "recommend", got.Data.ID, "n2-v"), nil
		}))
	var result dialogueResult
	if err != nil || json.Unmarshal(turn.Result, &result) != nil {
		t.Fatalf("next batch did not commit: %s %v", turn.Result, err)
	}
	checkST14Card(t, result, "n2-v", 13)
	state := d.searchState()
	if state == nil || state.Phase1B == nil || state.Phase1B.BudgetYuan == nil || *state.Phase1B.BudgetYuan != 15 ||
		!reflect.DeepEqual(state.Phase1B.Seen, map[string]bool{"n1": true, "n2": true}) {
		t.Fatalf("committed batch state does not match displayed cards: %+v", state)
	}

	// The newest card is n2. Clicking the older n1 card authorizes its
	// original snapshot as well as a separate lookup of its current price.
	d.sql("UPDATE food SET variants_json=json_set(variants_json,'$[0].price_yuan',17.25) WHERE id='n1'")
	d.model.scripts <- modelCalls("lookup_fact", `{"kind":"snapshot"}`)
	var historicalID string
	d.model.scripts <- afterPhase1BTool("lookup_fact", "lookup", func(raw json.RawMessage) (model.Message, error) {
		id, err := st14FactID(raw)
		if err != nil {
			return model.Message{}, err
		}
		historicalID = id
		return phase1BCall("lookup_fact", "current", `{"kind":"dish"}`), nil
	})
	d.model.scripts <- afterPhase1BTool("lookup_fact", "current", func(raw json.RawMessage) (model.Message, error) {
		id, err := st14FactID(raw)
		if err != nil {
			return model.Message{}, err
		}
		return st14FactProposal("finish", historicalID, id), nil
	})
	path := "conversations/" + d.conv
	body := fmt.Sprintf(`{"client_message_id":"prices","text":"这张卡当时和现在各多少钱？","card_ref":{"message_id":%q,"restaurant_id":"n","food_id":"n1","variant_id":"n1-v"}}`, o.turn.AssistantMessage)
	stream := d.request("POST", path+"/messages", d.token, body)
	err = <-d.runnerErrors
	locate := d.request("GET", path+"/requests/prices", d.token, "")
	var prices conversation.Turn
	var reply dialogueResult
	if err != nil || stream.Code != http.StatusOK || locate.Code != http.StatusOK ||
		json.Unmarshal(locate.Body.Bytes(), &prices) != nil || prices.Status != "completed" ||
		json.Unmarshal(prices.Result, &reply) != nil || reply.Kind != "answer" || len(reply.Cards) != 0 ||
		!strings.Contains(reply.Text, "当时标价 15.00 元") || !strings.Contains(reply.Text, "17.25 元") ||
		strings.Contains(reply.Text, "海带面") || !strings.Contains(stream.Body.String(), "event: result\ndata: "+string(prices.Result)) ||
		!reflect.DeepEqual(d.searchState(), state) {
		t.Fatalf("historical and current facts diverged: %s SSE=%s error=%v", locate.Body, stream.Body, err)
	}
}

func checkST14Card(t *testing.T, reply dialogueResult, id string, price float64) {
	t.Helper()
	if reply.Kind != "recommendation" || len(reply.Cards) != 1 || reply.Cards[0].ID != id ||
		reply.Cards[0].Price == nil || *reply.Cards[0].Price != price || reply.Text == "" {
		t.Fatalf("expected committed %s at %.2f: %+v", id, price, reply)
	}
}

func st14FactID(raw json.RawMessage) (string, error) {
	var got struct {
		Status string
		Data   *struct {
			ID string `json:"fact_id"`
		}
	}
	if json.Unmarshal(raw, &got) != nil || got.Status != "success" || got.Data == nil || got.Data.ID == "" {
		return "", fmt.Errorf("expected authorized facts: %s", raw)
	}
	return got.Data.ID, nil
}

func st14FactProposal(id string, factIDs ...string) model.Message {
	args := `{"action":"answer","query_id":null,"variant_ids":[],"fact_ids":`
	ids, _ := json.Marshal(factIDs)
	return phase1BCall("finalize_turn", id, args+string(ids)+`,"issue_id":null,"template_id":null,"meal_update":null,"choice_ref":null,"phrase_ids":[]}`)
}

func st14ClarifyIssue(id string, raw json.RawMessage, status, code string) (model.Message, error) {
	var got struct {
		Status string
		Data   json.RawMessage
		Issues []struct {
			Code string
			ID   string `json:"issue_id"`
		}
	}
	if json.Unmarshal(raw, &got) != nil || got.Status != status || string(got.Data) != "null" ||
		len(got.Issues) != 1 || got.Issues[0].Code != code || got.Issues[0].ID == "" {
		return model.Message{}, fmt.Errorf("expected %s/%s correction: %s", status, code, raw)
	}
	args := fmt.Sprintf(`{"action":"clarify","query_id":null,"variant_ids":[],"fact_ids":[],"issue_id":%q,"template_id":null,"meal_update":null,"choice_ref":null,"phrase_ids":[]}`, got.Issues[0].ID)
	return phase1BCall("finalize_turn", id, args), nil
}

func TestST14RejectsConditionVersionUpdatedAfterQuery(t *testing.T) {
	d := st14Dialogue(t)
	const state = `{"at":"2026-11-26T04:17:00Z","seen_food_ids":{},"phase_1b":{"meal_ref":"this-lunch","version":"v1","date":"2026-11-26","meal":"lunch","max_budget_yuan":15,"target_count":1}}`
	d.sql("INSERT INTO meal_search(conversation_id,state_json) VALUES (?,?)", d.conv, state)
	// This test starts with a saved meal. Unlike a failed result, its
	// successful clarification must preserve the independently updated state.
	o := st14Send(t, d, "继续按本餐条件找",
		phase1BDateSearch("query", "current_meal", false),
		afterPhase1BTool("search_menu", "query", func(raw json.RawMessage) (model.Message, error) {
			got, err := st14SearchResult(raw, "success", "n1-v", "n2-v")
			if err != nil {
				return model.Message{}, err
			}
			_, err = d.db.Exec("UPDATE meal_search SET state_json=json_set(state_json,'$.phase_1b.version','v2','$.phase_1b.max_budget_yuan',12) WHERE conversation_id=?", d.conv)
			return st14Proposal("stale", "recommend", got.Data.ID, "n1-v"), err
		}),
		afterPhase1BTool("finalize_turn", "stale", func(raw json.RawMessage) (model.Message, error) {
			return st14ClarifyIssue("finish", raw, "constraint_conflict", "meal_version_conflict")
		}))
	o.want(t, "completed", "clarification", 3)
	saved := d.searchState()
	if saved == nil || saved.Phase1B == nil || saved.Phase1B.Version != "v2" || saved.Phase1B.BudgetYuan == nil ||
		*saved.Phase1B.BudgetYuan != 12 || len(saved.Phase1B.Seen) != 0 || len(o.result.Cards) != 0 {
		t.Fatalf("stale proposal altered newer state or published its card: %+v %+v", saved, o.result)
	}
}

func TestST14InvalidatesFactWhenItsSubjectIsDelisted(t *testing.T) {
	d := st14Dialogue(t)
	var staleID string
	o := st14Send(t, d, "北面馆的番茄面现在多少钱",
		modelCalls("lookup_fact", `{"kind":"dish","food_id":"n1","variant_id":"n1-v"}`),
		afterPhase1BTool("lookup_fact", "lookup", func(raw json.RawMessage) (model.Message, error) {
			var err error
			staleID, err = st14FactID(raw)
			if err != nil {
				return model.Message{}, err
			}
			_, err = d.db.Exec("UPDATE food SET active=0 WHERE id='n1'")
			return st14FactProposal("stale", staleID), err
		}),
		afterPhase1BTool("finalize_turn", "stale", func(raw json.RawMessage) (model.Message, error) {
			if _, err := st14ClarifyIssue("unused", raw, "needs_clarification", "fact_evidence_missing"); err != nil {
				return model.Message{}, err
			}
			return st14FactProposal("retired-ID", staleID), nil
		}),
		afterPhase1BTool("finalize_turn", "retired-ID", func(raw json.RawMessage) (model.Message, error) {
			return st14ClarifyIssue("finish", raw, "constraint_conflict", "invalid_proposal")
		}))
	o.want(t, "completed", "clarification", 4)
	if strings.Contains(o.result.Text, "15.00") || len(o.result.Cards) != 0 || d.searchState() != nil {
		t.Fatalf("invalid live fact escaped: %+v", o.result)
	}
}

func TestST14RechecksOrdinaryExclusionOnChangedMenu(t *testing.T) {
	d := st14Dialogue(t)
	var firstQuery string
	o := st14Send(t, d, st14MealRequest+"，别吃辣",
		func(ctx context.Context, req *model.Request) (model.Message, error) {
			call, err := st14Search()(ctx, req)
			if err != nil {
				return model.Message{}, err
			}
			var args struct {
				Scope   string            `json:"scope"`
				Patches []json.RawMessage `json:"patches"`
			}
			if err := json.Unmarshal(call.ToolCalls[0].Function.Arguments, &args); err != nil {
				return model.Message{}, err
			}
			in, err := phase1BInput(req)
			if err != nil {
				return model.Message{}, err
			}
			patch := fmt.Sprintf(`{"field":"exclusions","op":"add","value":[{"term":"辣","evidence_status":"specified"}],"source":{"user_message_id":%q,"quote":"别吃辣"}}`, in.MessageID)
			args.Patches = append(args.Patches, json.RawMessage(patch))
			encoded, err := json.Marshal(args)
			return phase1BCall("search_menu", "query", string(encoded)), err
		},
		afterPhase1BTool("search_menu", "query", func(raw json.RawMessage) (model.Message, error) {
			got, err := st14SearchResult(raw, "success", "n1-v", "n2-v")
			if err != nil {
				return model.Message{}, err
			}
			firstQuery = got.Data.ID
			_, err = d.db.Exec(`UPDATE food SET tags_json='["微辣"]' WHERE id='n1'`)
			return st14Proposal("stale", "recommend", firstQuery, "n1-v"), err
		}),
		afterPhase1BTool("finalize_turn", "stale", func(raw json.RawMessage) (model.Message, error) {
			got, err := st14ChangedQuery(raw, firstQuery, "n2-v")
			if err != nil {
				return model.Message{}, err
			}
			return st14Proposal("finish", "recommend", got.Data.ID, "n2-v"), nil
		}))
	o.want(t, "completed", "recommendation", 3)
	checkST14Card(t, o.result, "n2-v", 13)
	meals := d.searchState()
	if meals == nil || meals.Phase1B == nil || len(meals.Phase1B.Exclusions) != 1 || meals.Phase1B.Exclusions[0].Term != "辣" {
		t.Fatalf("ordinary exclusion was lost after reselecting: %+v", meals)
	}
}

func TestST14CancellationAfterCommitKeepsPublishedResult(t *testing.T) {
	d := st14Dialogue(t)
	probe := &st14Probe{commit: func() error {
		d.handler.turns.stop()
		return nil
	}}
	st14UseProbe(t, d, probe)
	o := st14Send(t, d, st14MealRequest, st14Search(), st14FinalScript(probe))
	o.want(t, "completed", "recommendation", 2)
	checkST14Card(t, o.result, "n1-v", 15)
	if probe.attempts.Load() != 1 || probe.commits.Load() != 1 {
		t.Fatalf("expected a single commit, got %d attempts and %d commits", probe.attempts.Load(), probe.commits.Load())
	}
}
