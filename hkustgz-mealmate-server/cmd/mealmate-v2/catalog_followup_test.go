package main

import (
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"trpc.group/trpc-go/trpc-agent-go/model"
)

func TestCatalogAgentFollowupBudgetAndRecovery(t *testing.T) {
	t.Setenv("MEALMATE_DEV_TOKEN", bootstrapToken)
	published := filepath.Join(t.TempDir(), "published.sqlite")
	createBootstrapCatalog(t, published, `
INSERT INTO food(id,code,restaurant_id,name,review_hold,meal_role,review_status) VALUES
 ('f2','f2','r1','牛肉饭',0,'main_meal','confirmed'),('f3','f3','r1','鸡肉饭',0,'main_meal','confirmed'),
 ('f4','f4','r1','猪肉饭',0,'main_meal','confirmed');
INSERT INTO food_variants(id,food_id,name,position,price_fen,price_basis) VALUES
 ('f2:base','f2','标准份',0,1200,'listed'),('f3:base','f3','标准份',0,1000,'listed'),('f4:base','f4','标准份',0,1150,'listed');
UPDATE seed_manifest SET target_counts_json='{"restaurants":1,"foods":4,"variants":4,"review_hold":0}' WHERE id=1;`)
	digest := bootstrapSHA(t, published)
	args := appendCatalogArgs([]string{"-catalog-agent", "-db", filepath.Join(t.TempDir(), "runtime.sqlite"),
		"-listen", "127.0.0.1:0", "-provider", "http://127.0.0.1:1/v1"}, published, digest)
	provider := &catalogTestModel{requests: make(chan catalogModelRequest, 8)}
	service, err := openDevelopmentService(t.Context(), args, func(string, string) model.Model { return provider })
	if err != nil {
		t.Fatal(err)
	}
	defer service.close()
	srv := httptest.NewServer(service.server.Handler)
	defer srv.Close()
	conversation := catalogIntegrationJSON(t, srv, "POST", "/api/v2/conversations", "{}", 201)["id"].(string)
	var latest map[string]any
	for _, turn := range []struct {
		user, args, selected string
		budget               int
	}{
		{"我想吃一顿 15 元以内的午餐，最好有肉，不要饮料。", `{"purpose":"recommend","limit":5,"changes":[{"field":"max_price_fen","op":"set","value":1500,"source_input_seq":1}]}`, "f1", 1500},
		{"预算再降低一点，控制在 12 元以内吧。", `{"purpose":"recommend","limit":5,"changes":[{"field":"max_price_fen","op":"set","value":1200,"source_input_seq":1}]}`, "f2", 1200},
		{"换一些其他的，不要刚才推荐过的。", `{"purpose":"recommend","limit":5,"changes":[{"field":"excluded_food_ids","op":"set","value":"previous_recommendations","source_input_seq":1}]}`, "f3", 1200},
	} {
		clientID := "request-" + turn.selected
		start := catalogIntegrationJSON(t, srv, "POST", "/api/v2/conversations/"+conversation+"/runs",
			fmt.Sprintf(`{"client_message_id":%q,"text":%q}`, clientID, turn.user), 202)
		runID := start["run_id"].(string)
		first := nextCatalogRequest(t, provider)
		if turn.selected == "f3" {
			var remembered bool
			for _, msg := range first.Request.Messages {
				if msg.Role == model.RoleSystem && strings.Contains(msg.Content, `"max_price_fen":1200`) {
					remembered = true
				}
			}
			if !remembered {
				t.Fatal("model did not receive the last authorized 1200-fen condition")
			}
		}
		intent := 0
		first.answer(t, "query", "search_dishes", catalogFixtureArgs(t, first.Request, "search_dishes", turn.args, &intent))
		second := nextCatalogRequest(t, provider)
		observed := second.toolReceipt(t, "query")
		if observed["status"] != "ok" {
			t.Fatalf("turn %s query: %+v", turn.selected, observed)
		}
		data := observed["data"].(map[string]any)
		budget := data["effective_filters"].(map[string]any)["max_price_fen"]
		if budget != float64(turn.budget) {
			t.Fatalf("turn %s budget=%v, want %d", turn.selected, budget, turn.budget)
		}
		var seen bool
		for _, row := range data["items"].([]any) {
			item := row.(map[string]any)
			foodID := item["ref"].(map[string]any)["food_id"]
			seen = seen || foodID == turn.selected
			if item["price_fen"].(float64) > float64(turn.budget) || turn.selected == "f3" && (foodID == "f1" || foodID == "f2") {
				t.Fatalf("candidate escaped constraints on turn %s: %+v", turn.selected, item)
			}
		}
		if !seen {
			t.Fatalf("expected fixture selection %s", turn.selected)
		}
		second.answer(t, "finish", "finish", fmt.Sprintf(`{"kind":"recommend","locale":"zh-CN","refs":[{"obs_id":%q,
 "entity_ref":{"restaurant_id":"r1","food_id":%q,"variant_id":%q}}]}`, observed["obs_id"], turn.selected, turn.selected+":base"))
		stream := string(catalogIntegrationRequest(t, srv, "GET", "/api/v2/runs/"+runID+"/events", "", 200))
		if strings.Count(stream, "event: result") != 1 || !strings.Contains(stream, `"food_id":"`+turn.selected+`"`) || !strings.Contains(stream, `"status":"completed"`) {
			t.Fatalf("missing authoritative SSE result for %s: %s", turn.selected, stream)
		}
		snapshot := catalogIntegrationJSON(t, srv, "GET", "/api/v2/runs/"+runID, "", 200)
		latest = snapshot["recommendation_result"].(map[string]any)
		if latest["catalog_sha256"] != digest || latest["kind"] != "recommend" {
			t.Fatalf("snapshot result was not from authenticated Catalog: %+v", snapshot)
		}
		locate := catalogIntegrationJSON(t, srv, "GET", "/api/v2/conversations/"+conversation+"/requests/"+clientID, "", 200)
		if !reflect.DeepEqual(locate, snapshot) {
			t.Fatal("locate did not return the same completed Run")
		}
	}
	messages := catalogIntegrationJSON(t, srv, "GET", "/api/v2/conversations/"+conversation+"/messages", "", 200)["messages"].([]any)
	if len(messages) != 6 || !reflect.DeepEqual(messages[5].(map[string]any)["recommendation_result"], latest) {
		t.Fatalf("reloaded conversation lost the latest recommendation: %+v", messages)
	}
}
