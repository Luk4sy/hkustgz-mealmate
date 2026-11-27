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

func TestST14RestaurantMenuUsesClickedCard(t *testing.T) {
	for _, tc := range []struct {
		name     string
		foodCard bool
	}{{"restaurant_card", false}, {"food_card", true}} {
		t.Run(tc.name, func(t *testing.T) {
			d := st14Dialogue(t)
			d.sql("UPDATE food SET active=1 WHERE id='r1'")
			var source conversation.Turn
			var err error
			ref := map[string]string{"restaurant_id": "n"}
			if tc.foodCard {
				source, err = d.turn("list", st14MealRequest, "completed", 2, st14Search(),
					afterPhase1BTool("search_menu", "query", func(raw json.RawMessage) (model.Message, error) {
						got, err := st14SearchResult(raw, "success", "n1-v", "n2-v", "r1-v")
						if err != nil {
							return model.Message{}, err
						}
						return st14Proposal("finish", "recommend", got.Data.ID, "n1-v"), nil
					}))
				ref["food_id"], ref["variant_id"] = "n1", "n1-v"
			} else {
				source, err = d.turn("list", "校园里有哪些餐厅？", "completed", 2,
					modelCalls("lookup_fact", "{\"kind\":\"restaurants\"}"),
					afterPhase1BTool("lookup_fact", "lookup", func(raw json.RawMessage) (model.Message, error) {
						id, err := st14FactID(raw)
						return st14FactProposal("finish", id), err
					}))
			}
			if err != nil {
				t.Fatal(err)
			}
			ref["message_id"] = source.AssistantMessage
			d.sql("UPDATE restaurant SET closed_weekdays_json='[4]' WHERE id='n'")

			var invocation string
			for _, script := range []dialogueScript{
				modelCalls("lookup_fact", "{\"kind\":\"restaurant_menu\",\"restaurant_id\":\"r\"}"),
				afterPhase1BTool("lookup_fact", "lookup", func(raw json.RawMessage) (model.Message, error) {
					if _, err := st14ClarifyIssue("unused", raw, "constraint_conflict", "card_reference_conflict"); err != nil {
						return model.Message{}, err
					}
					return phase1BCall("lookup_fact", "corrected", "{\"kind\":\"restaurant_menu\"}"), nil
				}),
				afterPhase1BTool("lookup_fact", "corrected", func(raw json.RawMessage) (model.Message, error) {
					id, err := st14FactID(raw)
					var result struct {
						Data struct {
							Facts []struct {
								RestaurantID string `json:"restaurant_id"`
							}
						}
					}
					if err != nil || json.Unmarshal(raw, &result) != nil || len(result.Data.Facts) != 2 {
						return model.Message{}, fmt.Errorf("expected the two dishes at the clicked restaurant: %s", raw)
					}
					for _, item := range result.Data.Facts {
						if item.RestaurantID != "n" {
							return model.Message{}, fmt.Errorf("incorrect venue issued in menu fact: %s", raw)
						}
					}
					return st14FactProposal("finish", id), nil
				}),
			} {
				d.model.scripts <- func(ctx context.Context, req *model.Request) (model.Message, error) {
					run, ok := sdkagent.InvocationFromContext(ctx)
					if !ok || run.InvocationID == "" || invocation != "" && invocation != run.InvocationID {
						return model.Message{}, fmt.Errorf("menu correction did not stay in the original SDK Run")
					}
					invocation = run.InvocationID
					return script(ctx, req)
				}
			}

			path := "conversations/" + d.conv
			body, err := json.Marshal(map[string]any{
				"client_message_id": "menu-card", "text": "这家现在营业吗？", "card_ref": ref,
			})
			if err != nil {
				t.Fatal(err)
			}
			stream := d.request("POST", path+"/messages", d.token, string(body))
			runnerErr := <-d.runnerErrors
			locate := d.request("GET", path+"/requests/menu-card", d.token, "")
			var saved, repeated conversation.Turn
			if runnerErr != nil || stream.Code != 200 || locate.Code != 200 || json.Unmarshal(locate.Body.Bytes(), &saved) != nil ||
				saved.Status != "completed" || strings.Count(stream.Body.String(), "event: result\n") != 1 ||
				!strings.Contains(stream.Body.String(), "event: result\ndata: "+string(saved.Result)) ||
				!strings.Contains(stream.Body.String(), "event: done\ndata: {\"status\":\"completed\"}") {
				t.Fatalf("menu did not publish: locate=%s, SSE=%s, runner=%v", locate.Body, stream.Body, runnerErr)
			}
			var reply struct {
				Kind, Text  string
				Restaurants []st14OpeningRestaurant `json:"restaurant_cards"`
			}
			if json.Unmarshal(saved.Result, &reply) != nil || reply.Kind != "answer" || !strings.Contains(reply.Text, "北面馆") ||
				len(reply.Restaurants) != 1 || reply.Restaurants[0] != (st14OpeningRestaurant{"n", "closed"}) ||
				strings.Contains(stream.Body.String(), "禾香档") || strings.Contains(stream.Body.String(), "hours-r") {
				t.Fatalf("wrong restaurant in finalized menu: %s", stream.Body)
			}
			history := d.request("GET", path+"/messages", d.token, "")
			var page conversation.HistoryPage
			replay := d.request("POST", path+"/messages", d.token, string(body))
			if replay.Code != 200 || json.Unmarshal(replay.Body.Bytes(), &repeated) != nil || !reflect.DeepEqual(saved, repeated) ||
				len(d.model.prompts) != 3 || history.Code != 200 || json.Unmarshal(history.Body.Bytes(), &page) != nil {
				t.Fatalf("unexpected history, replay or model call count: %s, %s, %d", history.Body, replay.Body, len(d.model.prompts))
			}
			for _, entry := range page.Items {
				if entry.ID == saved.AssistantMessage && entry.Text == reply.Text && string(entry.Result) == string(saved.Result) {
					return
				}
			}
			t.Fatalf("history is missing the finalized menu: %s", history.Body)
		})
	}
}
