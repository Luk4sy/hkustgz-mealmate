package httpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/conversation"
	sdkagent "trpc.group/trpc-go/trpc-agent-go/agent"
	"trpc.group/trpc-go/trpc-agent-go/model"
)

func TestST14OpenNowUsesRestaurantCard(t *testing.T) {
	for _, tc := range []struct {
		name, inputID, expectedID, opening, text, setup string
		withCard, wrongID, changeBeforeFinalize         bool
	}{
		{name: "explicit_open", inputID: "n", expectedID: "n", opening: "open", text: "正在营业",
			setup: "UPDATE restaurant SET closed_weekdays_json='[4]' WHERE id='r'", withCard: true},
		{name: "explicit_closed", inputID: "n", expectedID: "n", opening: "closed", text: "当前未营业",
			setup: "UPDATE restaurant SET closed_weekdays_json='[4]' WHERE id='n'", withCard: true},
		{name: "inherit_card", expectedID: "n", opening: "closed", text: "当前未营业",
			setup: "UPDATE restaurant SET closed_weekdays_json='[4]' WHERE id='n'", withCard: true},
		{name: "reject_other_restaurant_and_correct", inputID: "n", expectedID: "n", opening: "closed", text: "当前未营业",
			setup: "UPDATE restaurant SET closed_weekdays_json='[4]' WHERE id='n'", withCard: true, wrongID: true},
		{name: "unknown_hours", expectedID: "n", opening: "unknown", text: "无法核实",
			setup: "UPDATE restaurant SET hours_json='[]' WHERE id='n'", withCard: true},
		{name: "changed_fact_version", expectedID: "n", opening: "closed", text: "当前未营业",
			withCard: true, changeBeforeFinalize: true},
		{name: "standalone_restaurant_id", inputID: "n", expectedID: "n", opening: "closed", text: "当前未营业",
			setup: "UPDATE restaurant SET closed_weekdays_json='[4]' WHERE id='n'"},
		{name: "campus_open_list", expectedID: "r", opening: "open", text: "正在营业的餐厅",
			setup: "UPDATE restaurant SET closed_weekdays_json='[4]' WHERE id='n'"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := st14Dialogue(t)
			var sourceID string
			if tc.withCard {
				list, err := d.turn("list", "校园里有哪些餐厅？", "completed", 2,
					modelCalls("lookup_fact", "{\"kind\":\"restaurants\"}"),
					afterPhase1BTool("lookup_fact", "lookup", func(raw json.RawMessage) (model.Message, error) {
						id, err := st14FactID(raw)
						return st14FactProposal("list", id), err
					}))
				if err != nil {
					t.Fatal(err)
				}
				sourceID = list.AssistantMessage
			}
			if tc.setup != "" {
				d.sql(tc.setup)
			}

			var invocation string
			var calls int
			add := func(script dialogueScript) {
				calls++
				d.model.scripts <- func(ctx context.Context, req *model.Request) (model.Message, error) {
					run, ok := sdkagent.InvocationFromContext(ctx)
					if !ok || run.InvocationID == "" || invocation != "" && run.InvocationID != invocation {
						return model.Message{}, fmt.Errorf("expected the same SDK invocation")
					}
					invocation = run.InvocationID
					return script(ctx, req)
				}
			}
			args := "{\"kind\":\"restaurants\",\"scope\":\"open_now\"}"
			if tc.inputID != "" {
				args = fmt.Sprintf("{\"kind\":\"restaurants\",\"scope\":\"open_now\",\"restaurant_id\":%q}", tc.inputID)
			}
			toolID := "lookup"
			if tc.wrongID {
				add(modelCalls("lookup_fact", "{\"kind\":\"restaurants\",\"scope\":\"open_now\",\"restaurant_id\":\"r\"}"))
				add(afterPhase1BTool("lookup_fact", "lookup", func(raw json.RawMessage) (model.Message, error) {
					if _, err := st14ClarifyIssue("unused", raw, "constraint_conflict", "card_reference_conflict"); err != nil {
						return model.Message{}, err
					}
					if strings.Contains(string(raw), "fact_id") {
						return model.Message{}, fmt.Errorf("wrong restaurant was issued a fact: %s", raw)
					}
					return st14FactProposal("forged", "wrong-restaurant-fact"), nil
				}))
				toolID = "corrected"
				add(afterPhase1BTool("finalize_turn", "forged", func(raw json.RawMessage) (model.Message, error) {
					_, err := st14ClarifyIssue("unused", raw, "constraint_conflict", "invalid_proposal")
					return phase1BCall("lookup_fact", "corrected", args), err
				}))
			} else {
				add(modelCalls("lookup_fact", args))
			}
			var staleFactID string
			if tc.changeBeforeFinalize {
				add(afterPhase1BTool("lookup_fact", toolID, func(raw json.RawMessage) (model.Message, error) {
					id, err := st14OpeningFact(raw, "n", "open")
					if err != nil {
						return model.Message{}, err
					}
					staleFactID = id
					d.sql("UPDATE restaurant SET closed_weekdays_json='[4]' WHERE id='n'")
					return st14FactProposal("stale", id), nil
				}))
				toolID = "refreshed"
				add(afterPhase1BTool("finalize_turn", "stale", func(raw json.RawMessage) (model.Message, error) {
					_, err := st14ClarifyIssue("unused", raw, "constraint_conflict", "fact_version_conflict")
					return phase1BCall("lookup_fact", "refreshed", args), err
				}))
			}
			add(afterPhase1BTool("lookup_fact", toolID, func(raw json.RawMessage) (model.Message, error) {
				id, err := st14OpeningFact(raw, tc.expectedID, tc.opening)
				if err == nil && id == staleFactID {
					return model.Message{}, fmt.Errorf("changed evidence reused its old credential")
				}
				return st14FactProposal("final", id), err
			}))

			path := "conversations/" + d.conv
			body := map[string]any{"client_message_id": "open-now", "text": "现在有哪些餐厅营业？"}
			if tc.withCard {
				body["text"] = "这家现在营业吗？"
				body["card_ref"] = map[string]string{"message_id": sourceID, "restaurant_id": "n"}
			} else if tc.inputID != "" {
				body["text"] = "北面馆现在营业吗？"
			}
			rawBody, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			sse := d.request("POST", path+"/messages", d.token, string(rawBody))
			runErr := <-d.runnerErrors
			locate := d.request("GET", path+"/requests/open-now", d.token, "")
			var saved, replayed conversation.Turn
			if runErr != nil || sse.Code != 200 || locate.Code != 200 || json.Unmarshal(locate.Body.Bytes(), &saved) != nil ||
				saved.Status != "completed" || !strings.Contains(sse.Body.String(), "event: result\ndata: "+string(saved.Result)) ||
				strings.Count(sse.Body.String(), "event: result\n") != 1 ||
				!strings.Contains(sse.Body.String(), "event: done\ndata: {\"status\":\"completed\"}") {
				t.Fatalf("opening answer did not publish: locate=%s SSE=%s error=%v", locate.Body, sse.Body, runErr)
			}
			var answer struct {
				Kind, Text  string
				Restaurants []st14OpeningRestaurant `json:"restaurant_cards"`
			}
			if json.Unmarshal(saved.Result, &answer) != nil || answer.Kind != "answer" || !strings.Contains(answer.Text, tc.text) ||
				len(answer.Restaurants) != 1 || answer.Restaurants[0] != (st14OpeningRestaurant{tc.expectedID, tc.opening}) {
				t.Fatalf("wrong opening answer: %s", saved.Result)
			}
			other, expectedName, oppositeName := "r", "北面馆", "禾香档"
			if tc.expectedID == "r" {
				other, expectedName, oppositeName = "n", "禾香档", "北面馆"
			}
			if !strings.Contains(answer.Text, expectedName) || strings.Contains(sse.Body.String(), oppositeName) ||
				strings.Contains(sse.Body.String(), "hours-"+other) || !strings.Contains(string(saved.Result), "hours-"+tc.expectedID) {
				t.Fatalf("unexpected restaurant in publication: %s", sse.Body)
			}
			replay := d.request("POST", path+"/messages", d.token, string(rawBody))
			history := d.request("GET", path+"/messages", d.token, "")
			var messages conversation.HistoryPage
			if replay.Code != 200 || json.Unmarshal(replay.Body.Bytes(), &replayed) != nil || !reflect.DeepEqual(saved, replayed) ||
				len(d.model.prompts) != calls || history.Code != 200 || json.Unmarshal(history.Body.Bytes(), &messages) != nil {
				t.Fatalf("unexpected history, replay or model calls: %s, %s, %d", history.Body, replay.Body, len(d.model.prompts))
			}
			for _, message := range messages.Items {
				if message.ID == saved.AssistantMessage && message.Text == answer.Text && string(message.Result) == string(saved.Result) {
					return
				}
			}
			t.Fatalf("history is missing the committed opening answer: %s", history.Body)
		})
	}
}

type st14OpeningRestaurant struct {
	ID     string `json:"restaurant_id"`
	Status string `json:"opening_status"`
}

func st14OpeningFact(raw json.RawMessage, id, status string) (string, error) {
	var receipt struct {
		Data struct {
			Facts []st14OpeningRestaurant
		}
	}
	factID, err := st14FactID(raw)
	if err != nil || json.Unmarshal(raw, &receipt) != nil || len(receipt.Data.Facts) != 1 ||
		receipt.Data.Facts[0] != (st14OpeningRestaurant{id, status}) {
		return "", fmt.Errorf("expected only restaurant %s with opening status %s: %s", id, status, raw)
	}
	return factID, nil
}
