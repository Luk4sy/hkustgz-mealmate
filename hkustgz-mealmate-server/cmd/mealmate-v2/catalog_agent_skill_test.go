package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runs"
	rt "github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runtime"
	"trpc.group/trpc-go/trpc-agent-go/model"
)

const (
	skillTestCredential = "offline-transport-test-placeholder"
	skillBaseSystemSHA  = "5b7aba4837987d74a5a2407b77851d57de8c572f1724563f024222aaa5b1bf97"
	skillTestMarker     = "mealmate-catalog-agent"
	skillToolsSHA       = "2d454509c20b84a35a9c26e52491a551138d7afe149b606aea3dd5bbce56527f"
	skillOptionsSHA     = "cc1d92194c6fa717412b9c180339ebea7eae62a4b2452fcabbf006e640473c20"
)

type skillWireMessage struct {
	Role       string          `json:"role"`
	Content    string          `json:"content"`
	ToolCallID string          `json:"tool_call_id"`
	ToolCalls  json.RawMessage `json:"tool_calls"`
}

type skillWireRequest struct {
	Messages []skillWireMessage
	Tools    []json.RawMessage
	Options  map[string]json.RawMessage
	Reply    chan []byte
}

type skillWireTransport struct {
	requests chan skillWireRequest
}

// RoundTrip handles the actual serialized request without forwarding it. The
// test supplies only the provider's response, leaving the SDK and Go in charge
// of constructing the request, executing tools and publishing the result.
func (tr skillWireTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	defer req.Body.Close()
	if req.Method != "POST" || req.URL.String() != rt.DeepSeekBaseURL+"/chat/completions" {
		return nil, fmt.Errorf("unexpected DeepSeek request route")
	}
	var exchange skillWireRequest
	if err := json.NewDecoder(req.Body).Decode(&exchange.Options); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(exchange.Options["messages"], &exchange.Messages); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(exchange.Options["tools"], &exchange.Tools); err != nil {
		return nil, err
	}
	delete(exchange.Options, "messages")
	delete(exchange.Options, "tools")
	exchange.Reply = make(chan []byte, 1)
	select {
	case tr.requests <- exchange:
	case <-req.Context().Done():
		return nil, req.Context().Err()
	}
	select {
	case reply := <-exchange.Reply:
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(bytes.NewReader(reply)),
			Request:    req,
		}, nil
	case <-req.Context().Done():
		return nil, req.Context().Err()
	}
}

func nextSkillWireRequest(t *testing.T, tr skillWireTransport) skillWireRequest {
	t.Helper()
	select {
	case request := <-tr.requests:
		return request
	case <-time.After(4 * time.Second):
		t.Fatal("timed out awaiting offline DeepSeek HTTP request")
		return skillWireRequest{}
	}
}

func (r skillWireRequest) propose(t *testing.T, id, name, args string) {
	t.Helper()
	r.Reply <- []byte(fmt.Sprintf(`{"id":%q,"object":"chat.completion","created":1,"model":"deepseek-flash","choices":[{"index":0,"finish_reason":"tool_calls","message":{"role":"assistant","content":null,"tool_calls":[{"id":%q,"type":"function","function":{"name":%q,"arguments":%q}}]}}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`, id, id, name, args))
}

func (r skillWireRequest) receipt(t *testing.T, id string) slice3Receipt {
	t.Helper()
	found := slices.IndexFunc(r.Messages, func(msg skillWireMessage) bool {
		return msg.Role == "tool" && msg.ToolCallID == id
	})
	if found == -1 {
		t.Fatalf("offline DeepSeek HTTP request is missing tool receipt %q", id)
	}
	return slice3Decode[slice3Receipt](t, []byte(r.Messages[found].Content))
}

func skillWireFingerprint(t *testing.T, request skillWireRequest) (tools, options string) {
	t.Helper()
	// The SDK does not promise a tool array order. Canonicalize each full
	// declaration, including nested parameters, then sort by function name.
	type function struct {
		Name string `json:"name"`
	}
	var names []string
	byName := make(map[string]any, len(request.Tools))
	for _, raw := range request.Tools {
		decl := slice3Decode[struct {
			Function function `json:"function"`
		}](t, raw)
		if _, exists := byName[decl.Function.Name]; exists {
			t.Fatalf("duplicate outbound tool declaration %q", decl.Function.Name)
		}
		names = append(names, decl.Function.Name)
		byName[decl.Function.Name] = slice3Decode[map[string]any](t, raw)
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"finish", "get_dish_details", "get_restaurant_menu", "search_dishes", "search_restaurants"}) {
		t.Fatalf("unexpected outbound Catalog tool set %v", names)
	}
	wireOptions := make(map[string]any, len(request.Options))
	for name, raw := range request.Options {
		wireOptions[name] = slice3Decode[any](t, raw)
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(slice3Encode(t, byName)))),
		fmt.Sprintf("%x", sha256.Sum256([]byte(slice3Encode(t, wireOptions))))
}

func requireEmbeddedCatalogSkill(t *testing.T, base rt.Config) string {
	t.Helper()
	raw, err := os.ReadFile("../../internal/v2/runs/skills/mealmate-catalog-agent/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	const wantVersion = "1.0.0"
	skill := string(raw)
	body, validHeader := strings.CutPrefix(skill, "---\nname: mealmate-catalog-agent\nversion: "+wantVersion+"\n---\n")
	if !validHeader || strings.TrimSpace(body) == "" {
		t.Fatal("Skill fixture must declare its name and version and include instructions")
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(raw))
	if runs.CatalogAgentSkillVersion != wantVersion || runs.CatalogAgentSkillSHA256() != digest {
		t.Fatalf("embedded Skill metadata mismatch: version=%s SHA-256=%s",
			runs.CatalogAgentSkillVersion, runs.CatalogAgentSkillSHA256())
	}
	config, err := runs.WithCatalogAgentSkill(base)
	if err != nil || config.Instruction != base.Instruction+"\n\n"+skill {
		t.Fatalf("Skill composition failed or changed base instruction: %v", err)
	}
	repeated, err := runs.WithCatalogAgentSkill(config)
	if err != nil || repeated.Instruction != config.Instruction {
		t.Fatalf("reapplying the Skill must be idempotent: %v", err)
	}
	if _, err := runs.WithCatalogAgentSkill(rt.Config{}); err == nil {
		t.Fatal("the embedded Skill can be appended outside the Catalog configuration")
	}
	t.Logf("embedded Skill version %s, document SHA-256 %s", wantVersion, digest)
	return skill
}

func requireSkillWireMessage(t *testing.T, request skillWireRequest, skill string) {
	t.Helper()
	if len(request.Messages) == 0 || request.Messages[0].Role != "system" {
		t.Fatal("the first DeepSeek message must be the catalog instructions")
	}
	instruction := request.Messages[0].Content
	if skill != "" {
		// The SDK adds its generic tool instructions after Config.Instruction.
		// Remove exactly the new block and verify every old byte on both sides.
		prefix, suffix, ok := strings.Cut(instruction, "\n\n"+skill)
		if !ok {
			t.Fatal("full embedded Skill text was not delivered in the first system message")
		}
		instruction = prefix + suffix
	}
	if got := fmt.Sprintf("%x", sha256.Sum256([]byte(instruction))); got != skillBaseSystemSHA {
		t.Fatalf("the static Phase 1B system message changed: SHA-256 %s", got)
	}
	for i, msg := range request.Messages {
		if strings.Contains(string(msg.ToolCalls), skillTestMarker) {
			t.Fatal("Skill leaked into tool call arguments")
		}
		if skill != "" && i == 0 {
			if strings.Count(msg.Content, skill) != 1 || strings.Count(msg.Content, skillTestMarker) != strings.Count(skill, skillTestMarker) {
				t.Fatal("the Skill was appended more than once")
			}
			continue
		}
		if strings.Contains(msg.Content, skillTestMarker) {
			t.Errorf("Skill leaked into outbound message role=%q index=%d", msg.Role, i)
		}
	}
}

func TestCatalogAgentSkillDeepSeekRequest(t *testing.T) {
	t.Setenv("MEALMATE_DEV_TOKEN", bootstrapToken)
	t.Setenv("MEALMATE_MODEL", "deepseek-flash")
	t.Setenv("DEEPSEEK_API_KEY", skillTestCredential)
	published := filepath.Join(t.TempDir(), "catalog.sqlite")
	createBootstrapCatalog(t, published, slice3Menu+phase1GuardLabelSetup)
	digest := bootstrapSHA(t, published)
	var baselineSchema string
	var baselineResult any

	for _, arm := range []struct {
		name string
		flag string
	}{
		{name: "default-off"},
		{name: "explicit-off", flag: "-catalog-agent-skill=false"},
		{name: "on", flag: "-catalog-agent-skill"},
	} {
		t.Run(arm.name, func(t *testing.T) {
			ctx := t.Context()
			args := appendCatalogArgs([]string{"-catalog-agent", "-deepseek", "-listen", "127.0.0.1:0",
				"-db", filepath.Join(t.TempDir(), "runtime.sqlite")}, published, digest)
			if arm.flag != "" {
				args = append(args, arm.flag)
			}
			tr := skillWireTransport{requests: make(chan skillWireRequest, 1)}
			service, err := openDevelopmentService(ctx, args, func(name, _ string) model.Model {
				return rt.NewDeepSeekProvider(name, skillTestCredential, &http.Client{Transport: tr})
			})
			if err != nil {
				t.Fatalf("start Catalog with requested Skill mode: %v", err)
			}
			t.Cleanup(func() {
				if err := service.close(); err != nil {
					t.Error(err)
				}
			})
			srv := httptest.NewServer(service.server.Handler)
			srv.Client().Timeout = 5 * time.Second
			t.Cleanup(srv.Close)
			var skill string
			if arm.name == "on" {
				skill = requireEmbeddedCatalogSkill(t, runs.WithCatalog(rt.Config{}, service.catalogDB, digest))
			}
			conversation := catalogIntegrationJSON(t, srv, "POST", "/api/v2/conversations", "{}", 201)["id"].(string)
			started := catalogIntegrationJSON(t, srv, "POST", "/api/v2/conversations/"+conversation+"/runs",
				`{"client_message_id":"skill-fact","text":"沙县小吃的土豆盖饭有哪些主要食材？"}`, 202)
			runID := started["run_id"].(string)
			run := &slice3Run{t: t, fixture: &slice3Fixture{service: service, server: srv},
				id: runID, conversation: conversation, clientID: "skill-fact", calls: 4}

			read := func() skillWireRequest {
				wire := nextSkillWireRequest(t, tr)
				requireSkillWireMessage(t, wire, skill)
				tools, options := skillWireFingerprint(t, wire)
				if tools != skillToolsSHA || options != skillOptionsSHA {
					t.Fatalf("DeepSeek HTTP wire changed: declaration SHA-256 %s, options SHA-256 %s", tools, options)
				}
				if len(wire.Messages) > 0 {
					t.Logf("DeepSeek wire: system SHA-256 %x, declarations SHA-256 %s, model options SHA-256 %s",
						sha256.Sum256([]byte(wire.Messages[0].Content)), tools, options)
				}
				return wire
			}

			first := read()
			first.propose(t, "skill-fact-query", "search_dishes",
				`{"purpose":"discover","filter":{"restaurant_id":"r1","q":"土豆盖饭"},"intent":{"kind":"fact","source_input_seq":1,"clauses":[{"kind":"restaurant","value":"r1","strength":"hard","quote":"沙县小吃"},{"kind":"dish_keyword","value":"土豆盖饭","strength":"hard","quote":"土豆盖饭"}]}}`)
			second := read()
			fact := second.receipt(t, "skill-fact-query")
			requireSlice3Receipt(t, "current Fact query", fact, "ok", "")
			want := slice3Dish("r1", "f2")
			page := slice3Decode[phase1SearchPage](t, fact.Data)
			if len(page.Items) != 1 || page.Items[0].Ref != want {
				t.Fatalf("unexpected Fact list: %s", fact.Data)
			}
			phase1CheckLabels(t, "Fact list", page.Items[0].Labels, phase1Labels{
				"cuisine":     {status: "recorded", value: "phase1-cuisine-canary"},
				"ingredients": phase1F2Labels["ingredients"],
				"spice_level": phase1Unknown,
			})

			catalogIntegrationJSON(t, srv, "POST", run.path()+"/inputs",
				`{"client_input_id":"skill-append","text":"那你再帮我推荐几道菜"}`, 202)
			staleProposal := slice3Encode(t, map[string]any{
				"kind": "search", "locale": "zh-CN", "fact_fields": []string{"ingredients"},
				"refs": []slice3FinishRef{slice3Select(fact, want)},
			})
			second.propose(t, "skill-stale-finish", "finish", staleProposal)
			third := read()
			if !reflect.DeepEqual(third.receipt(t, "skill-fact-query"), fact) {
				t.Fatal("the appended HTTP request lost the exact prior private Fact receipt")
			}
			stale := third.receipt(t, "skill-stale-finish")
			requireSlice3Receipt(t, "stale finish", stale, "not_executed", "input_changed")
			if !slices.ContainsFunc(third.Messages, func(msg skillWireMessage) bool {
				var input rt.Input
				return msg.Role == "user" && json.Unmarshal([]byte(msg.Content), &input) == nil &&
					input.Seq == 2 && input.Ticket != "" && input.Text == "那你再帮我推荐几道菜"
			}) {
				t.Fatal("the second accepted input was missing from the same SDK Run")
			}
			run.assertNoPublication()
			third.propose(t, "skill-recommend-query", "search_dishes",
				`{"purpose":"recommend","filter":{"restaurant_id":"r1"},"intent":{"kind":"recommend","source_input_seq":2,"clauses":[]}}`)
			fourth := read()
			current := fourth.receipt(t, "skill-recommend-query")
			if current.Status != "ok" || current.InputRev != 2 || current.ID == "" {
				t.Fatalf("appended recommendation has no current evidence: %+v", current)
			}
			rec := slice3Decode[preferenceSearchPage](t, current.Data)
			if rec.Conditions.RestaurantID != "r1" || len(rec.Items) == 0 {
				t.Fatalf("current query did not enforce the carried restaurant scope: %s", current.Data)
			}
			page = slice3Decode[phase1SearchPage](t, current.Data)
			var found bool
			for _, item := range page.Items {
				if item.Ref.RestaurantID != "r1" {
					t.Fatalf("out-of-scope recommendation candidate: %+v", item.Ref)
				}
				found = found || item.Ref == want
			}
			if !found {
				t.Fatalf("current query did not return the selected dish: %s", current.Data)
			}
			phase1GuardNoLabel(t, "recommendation tool receipt", current.Data)
			var storedRestaurant string
			var storedRevision int
			err = service.runtimeDB.QueryRowContext(ctx, `
SELECT json_extract(scope_json, '$.filter.restaurant_id'), input_rev
FROM v2_catalog_observation WHERE run_id=? AND id=? AND status='ok'`, runID, current.ID).
				Scan(&storedRestaurant, &storedRevision)
			if err != nil || storedRestaurant != "r1" || storedRevision != 2 {
				t.Fatalf("stored Observation lost the current scope: restaurant=%q, rev=%d, err=%v", storedRestaurant, storedRevision, err)
			}
			fourth.propose(t, "skill-final-finish", "finish", slice3Encode(t, map[string]any{
				"kind": "recommend", "locale": "zh-CN", "refs": []slice3FinishRef{slice3Select(current, want)},
			}))
			stream := catalogIntegrationRequest(t, srv, "GET", run.path()+"/events", "", 200)
			snapshot := catalogIntegrationJSON(t, srv, "GET", run.path(), "", 200)
			result := run.readCommitted(snapshot)
			requireSlice3DishResult(t, result, "recommend", want, 1000)
			for name, wire := range map[string]string{
				"SSE": string(stream), "snapshot": slice3Encode(t, snapshot),
			} {
				if strings.Contains(wire, skillTestMarker) || strings.Contains(wire, "土豆、米饭或藜麦") {
					t.Errorf("private Skill or Fact context leaked into %s", name)
				}
			}
			var schema string
			err = service.runtimeDB.QueryRowContext(ctx, `
SELECT json_group_array(json_array(type, name, tbl_name, sql))
FROM (SELECT type, name, tbl_name, sql FROM sqlite_schema ORDER BY name)`).Scan(&schema)
			if err != nil || schema == "[]" {
				t.Fatalf("could not inspect Runtime SQLite schema: %v", err)
			}
			var version int
			if err := service.runtimeDB.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil || version != 2 {
				t.Fatalf("Runtime schema version = %d, %v; want 2", version, err)
			}
			public := snapshot["recommendation_result"]
			if arm.name == "default-off" {
				baselineSchema, baselineResult = schema, public
			} else if schema != baselineSchema || !reflect.DeepEqual(public, baselineResult) {
				t.Fatal("changing the Skill flag altered Runtime SQLite schema or the public result for identical proposals")
			}
			t.Logf("Runtime SQLite schema SHA-256 %x", sha256.Sum256([]byte(schema)))
			select {
			case <-tr.requests:
				t.Fatal("SDK attempted a model request after terminal commit")
			default:
			}
		})
	}
}

func TestCatalogAgentSkillRejectedForCalculator(t *testing.T) {
	t.Setenv("MEALMATE_DEV_TOKEN", bootstrapToken)
	runtimePath := filepath.Join(t.TempDir(), "runtime.sqlite")
	factoryCalled := false
	service, err := openDevelopmentService(t.Context(),
		append(bootstrapArgs(runtimePath, "127.0.0.1:0", "http://127.0.0.1:1/v1"), "-catalog-agent-skill"),
		func(string, string) model.Model {
			factoryCalled = true
			return &catalogTestModel{requests: make(chan catalogModelRequest, 1)}
		})
	if service != nil {
		_ = service.close()
	}
	if err == nil || !strings.Contains(err.Error(), "-catalog-agent-skill requires -catalog-agent") {
		t.Fatalf("Calculator must reject the Catalog-only Skill: %v", err)
	}
	if factoryCalled {
		t.Fatal("invalid Calculator configuration started the provider")
	}
	assertBootstrapMissing(t, runtimePath)
}
