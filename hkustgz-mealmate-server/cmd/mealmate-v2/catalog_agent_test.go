package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"trpc.group/trpc-go/trpc-agent-go/model"
)

type catalogModelRequest struct {
	Request *model.Request
	Reply   chan *model.Response
}

type catalogTestModel struct {
	requests chan catalogModelRequest
}

func (*catalogTestModel) Info() model.Info { return model.Info{Name: "catalog-contract"} }
func (m *catalogTestModel) GenerateContent(ctx context.Context, q *model.Request) (<-chan *model.Response, error) {
	reply := make(chan *model.Response)
	m.requests <- catalogModelRequest{Request: q, Reply: reply}
	return reply, nil
}

func nextCatalogRequest(t *testing.T, m *catalogTestModel) catalogModelRequest {
	t.Helper()
	select {
	case request := <-m.requests:
		return request
	case <-time.After(4 * time.Second):
		t.Fatal("timed out awaiting SDK model request")
		return catalogModelRequest{}
	}
}

func (p catalogModelRequest) answer(t *testing.T, id, name, args string) {
	t.Helper()
	message := model.NewAssistantMessage("")
	message.ToolCalls = []model.ToolCall{{ID: id, Type: "function", Function: model.FunctionDefinitionParam{Name: name, Arguments: []byte(args)}}}
	reason := "tool_calls"
	select {
	case p.Reply <- &model.Response{Object: model.ObjectTypeChatCompletion, Done: true, Choices: []model.Choice{{Message: message, FinishReason: &reason}}}:
	case <-time.After(4 * time.Second):
		t.Fatal("SDK did not receive controlled response")
	}
	close(p.Reply)
}

func (p catalogModelRequest) toolReceipt(t *testing.T, id string) map[string]any {
	t.Helper()
	for _, message := range p.Request.Messages {
		if message.Role == model.RoleTool && message.ToolID == id {
			var receipt map[string]any
			if err := json.Unmarshal([]byte(message.Content), &receipt); err != nil {
				t.Fatal(err)
			}
			return receipt
		}
	}
	t.Fatalf("SDK request is missing tool message %s", id)
	return nil
}

func catalogIntegrationRequest(t *testing.T, srv *httptest.Server, method, path, body string, expected int) []byte {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, srv.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+bootstrapToken)
	req.Header.Set("Content-Type", "application/json")
	response, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(response.Body)
	if err != nil || response.StatusCode != expected {
		t.Fatalf("%s %s: HTTP %d, %s: %v", method, path, response.StatusCode, raw, err)
	}
	return raw
}

func catalogIntegrationJSON(t *testing.T, srv *httptest.Server, method, path, body string, expected int) map[string]any {
	t.Helper()
	var result map[string]any
	if err := json.Unmarshal(catalogIntegrationRequest(t, srv, method, path, body, expected), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

// P3-AT08 and P3-AT09: native tool roles and corrections at the CLI/HTTP boundary.
func TestCatalogAgentNativeObservations(t *testing.T) {
	t.Setenv("MEALMATE_DEV_TOKEN", bootstrapToken)
	published := filepath.Join(t.TempDir(), "published.sqlite")
	createBootstrapCatalog(t, published, "")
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
	request := catalogIntegrationJSON(t, srv, "POST", "/api/v2/conversations/"+conversation+"/runs",
		`{"client_message_id":"catalog-client","text":"测试餐厅有什么菜？"}`, 202)
	runID := request["run_id"].(string)
	first := nextCatalogRequest(t, provider)
	for _, name := range []string{"search_dishes", "search_restaurants", "get_dish_details", "get_restaurant_menu", "finish"} {
		if _, ok := first.Request.Tools[name]; !ok {
			t.Fatalf("native declaration missing %s", name)
		}
	}
	if _, found := first.Request.Tools["calculator"]; found {
		t.Fatal("Calculator was registered in the dining Run")
	}
	first.answer(t, "restaurants-1", "search_restaurants", `{"purpose":"discover","restaurant_ids":["r1"]}`)
	second := nextCatalogRequest(t, provider)
	found := second.toolReceipt(t, "restaurants-1")
	if found["status"] != "ok" || found["input_rev"] != float64(1) || found["obs_id"] == "" {
		t.Fatalf("invalid restaurant receipt %+v", found)
	}
	second.answer(t, "menu-incorrect", "get_restaurant_menu", `{"ref":{"restaurant_id":"r1","obs_id":"foreign"}}`)
	third := nextCatalogRequest(t, provider)
	rejection := third.toolReceipt(t, "menu-incorrect")
	if rejection["status"] != "not_executed" || rejection["code"] != "invalid_observation" || rejection["obs_id"] != nil {
		t.Fatalf("invalid correction receipt %+v", rejection)
	}
	third.answer(t, "menu-verified", "get_restaurant_menu", fmt.Sprintf(`{"ref":{"restaurant_id":"r1","obs_id":%q}}`, found["obs_id"]))
	fourth := nextCatalogRequest(t, provider)
	menu := fourth.toolReceipt(t, "menu-verified")
	raw, err := json.Marshal(menu)
	if err != nil || menu["status"] != "ok" || !strings.Contains(string(raw), `"price_fen":1500`) || !strings.Contains(string(raw), `"variant_id":"f1:base"`) {
		t.Fatalf("model did not receive the verified menu: %s, %v", raw, err)
	}
	var runs, invocations, models, proposals, observations int
	err = service.runtimeDB.QueryRowContext(t.Context(), `
SELECT (SELECT count(*) FROM v2_run), (SELECT count(DISTINCT invocation_id) FROM v2_model WHERE run_id=r.id),
 r.models,r.proposals,(SELECT count(*) FROM v2_catalog_observation WHERE run_id=r.id)
FROM v2_run r WHERE id=?`, runID).Scan(&runs, &invocations, &models, &proposals, &observations)
	if err != nil || runs != 1 || invocations != 1 || models != 4 || proposals != 3 || observations != 2 {
		t.Fatalf("expected a single SDK Run: runs=%d invocations=%d models=%d calls=%d obs=%d err=%v",
			runs, invocations, models, proposals, observations, err)
	}
	// This slice verifies SDK handoff and correction before finalization.
	catalogIntegrationJSON(t, srv, "POST", "/api/v2/runs/"+runID+"/cancel", "{}", http.StatusOK)
	close(fourth.Reply)
}

// P3-AT13/15: a successful commit terminates the original SDK Run.
func TestCatalogAgentCommitsWithoutExtraModelRequest(t *testing.T) {
	t.Setenv("MEALMATE_DEV_TOKEN", bootstrapToken)
	published := filepath.Join(t.TempDir(), "published.sqlite")
	createBootstrapCatalog(t, published, "")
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
	started := catalogIntegrationJSON(t, srv, "POST", "/api/v2/conversations/"+conversation+"/runs",
		`{"client_message_id":"meal-note","text":"推荐一道15元以内的午餐"}`, 202)
	runID := started["run_id"].(string)
	first := nextCatalogRequest(t, provider)
	intent := 0
	first.answer(t, "lookup", "search_dishes", catalogFixtureArgs(t, first.Request, "search_dishes",
		`{"purpose":"recommend","changes":[{"field":"max_price_fen","op":"set","value":1500,"source_input_seq":1}]}`, &intent))
	second := nextCatalogRequest(t, provider)
	observation := second.toolReceipt(t, "lookup")
	if observation["status"] != "ok" {
		t.Fatalf("search receipt: %+v", observation)
	}
	var before int
	if err := service.runtimeDB.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM v2_recommendation_result").Scan(&before); err != nil || before != 0 {
		t.Fatalf("result appeared before finish: %d, %v", before, err)
	}
	second.answer(t, "publish", "finish", fmt.Sprintf(`{"kind":"recommend","refs":[{"obs_id":%q,"entity_ref":{"restaurant_id":"r1","food_id":"f1","variant_id":"f1:base"}}],"locale":"zh-CN"}`, observation["obs_id"]))
	stream := string(catalogIntegrationRequest(t, srv, "GET", "/api/v2/runs/"+runID+"/events", "", 200))
	if strings.Count(stream, "event: result") != 1 || !strings.Contains(stream, `"status":"completed"`) {
		t.Fatalf("expected one committed result: %s", stream)
	}
	var result string
	var count, models, invocations int
	err = service.runtimeDB.QueryRowContext(t.Context(), `
SELECT p.payload_json,r.models,(SELECT count(*) FROM v2_recommendation_result WHERE run_id=r.id),
 (SELECT count(DISTINCT invocation_id) FROM v2_model WHERE run_id=r.id)
FROM v2_run r JOIN v2_recommendation_result p ON p.run_id=r.id WHERE r.id=?`, runID).
		Scan(&result, &models, &count, &invocations)
	if err != nil || count != 1 || models != 2 || invocations != 1 || !strings.Contains(result, `"price_fen":1500`) {
		t.Fatalf("unexpected durable result: %q models=%d count=%d invocations=%d err=%v", result, models, count, invocations, err)
	}
	select {
	case <-provider.requests:
		t.Fatal("SDK attempted a post-commit model summary")
	default:
	}
}
