package httpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/agent"
	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/conversation"
	"trpc.group/trpc-go/trpc-agent-go/model"
)

type phaseMenuResult struct {
	Status string
	Data   *struct {
		ID       string `json:"query_id"`
		Criteria struct {
			Meal, Keyword *string
			Budget        *string `json:"max_budget_yuan"`
			Exclusions    []string
		}
		Candidates []struct {
			ID      string   `json:"variant_id"`
			Price   *float64 `json:"price_yuan"`
			Sources []string `json:"source_ids"`
		}
		Alternatives []struct {
			ID     string `json:"variant_id"`
			Reason string `json:"reason_code"`
		}
	}
	Issues   []struct{ Code, Message string }
	Warnings []string
}

type phaseDialogue struct {
	*dialogueRun
	runnerErrors chan error
}

func startPhaseDialogue(t *testing.T) *phaseDialogue {
	d := newDialogueRunWithClock(t, func() time.Time { return time.Date(2026, 11, 26, 4, 17, 0, 0, time.UTC) })
	d.seedMenu()
	return &phaseDialogue{d, make(chan error, 1)}
}

func (d *phaseDialogue) attach() {
	d.handler.Close()
	impl := agent.NewPhase1Dialogue(d.db, d.clock, d.model)
	d.handler = NewHandlerWithRunner(d.db, func(ctx context.Context, in agent.Request) (json.RawMessage, error) {
		raw, err := impl(ctx, in)
		d.runnerErrors <- err
		return raw, err
	})
	d.request, d.login = testClient(d.t, d.handler)
	d.token = d.login("a")
	for len(d.model.prompts) > 0 {
		<-d.model.prompts
	}
}

func modelReadsMenu(t *testing.T, decide func(phaseMenuResult) model.Message) dialogueScript {
	return func(_ context.Context, req *model.Request) (model.Message, error) {
		for i := len(req.Messages) - 1; i >= 0; i-- {
			msg := req.Messages[i]
			if msg.Role != model.RoleTool || msg.ToolName != "search_menu" {
				continue
			}
			matched := msg.ToolID != "" && slices.ContainsFunc(req.Messages[:i], func(prior model.Message) bool {
				return prior.Role == model.RoleAssistant && slices.ContainsFunc(prior.ToolCalls, func(call model.ToolCall) bool {
					return call.ID == msg.ToolID && call.Function.Name == "search_menu"
				})
			})
			if !matched {
				return model.Message{}, fmt.Errorf("unassociated tool result")
			}
			var result phaseMenuResult
			if err := json.Unmarshal([]byte(msg.Content), &result); err != nil || result.Status == "" {
				t.Errorf("expected a structured ToolResult, got %s (%v)", msg.Content, err)
				return model.Message{}, fmt.Errorf("test did not receive structured menu")
			}
			t.Logf("model request messages=%d last_tool_id=%s tool_result=%s", len(req.Messages), msg.ToolID, msg.Content)
			next := decide(result)
			t.Logf("model response content=%q tool_calls=%v", next.Content, next.ToolCalls)
			return next, nil
		}
		return model.Message{}, fmt.Errorf("no SDK search_menu tool message on next request")
	}
}

func menuAction(action string, query *string, ids []string, text *string) model.Message {
	raw, _ := json.Marshal(map[string]any{"action": action, "query_id": query, "variant_ids": ids, "text": text})
	return say(string(raw))
}

func (d *phaseDialogue) turn(id, text, status string, calls int, scripts ...dialogueScript) (conversation.Turn, error) {
	d.t.Helper()
	for _, script := range scripts {
		d.model.scripts <- script
	}
	path := "conversations/" + d.conv
	body, _ := json.Marshal(map[string]string{"client_message_id": id, "text": text})
	d.t.Logf("model request user=%q", text)
	w := d.request("POST", path+"/messages", d.token, string(body))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "event: accepted") || !strings.Contains(w.Body.String(), "event: done") {
		d.t.Fatalf("missing SSE terminal: HTTP %d %s", w.Code, w.Body)
	}
	err := <-d.runnerErrors
	got := d.request("GET", path+"/requests/"+id, d.token, "")
	var turn conversation.Turn
	if got.Code != 200 || json.Unmarshal(got.Body.Bytes(), &turn) != nil || turn.Status != status {
		d.t.Fatalf("turn=%s runner error=%v; SSE=%s", got.Body, err, w.Body)
	}
	if status == "failed" && (strings.Contains(w.Body.String(), "event: result") || strings.Contains(w.Body.String(), "event: text_delta")) {
		d.t.Fatalf("unverified proposal escaped: %s", w.Body)
	}
	if got := len(d.model.prompts); got != calls {
		d.t.Fatalf("model logical calls=%d want %d; runner error=%v", got, calls, err)
	}
	for i := range calls {
		prompt := <-d.model.prompts
		if i == 0 && !strings.Contains(prompt, text) {
			d.t.Fatalf("model request did not contain original user message %q", text)
		}
	}
	var replay conversation.Turn
	got = d.request("POST", path+"/messages", d.token, string(body))
	if got.Code != 200 || json.Unmarshal(got.Body.Bytes(), &replay) != nil || !reflect.DeepEqual(turn, replay) || len(d.model.prompts) != 0 {
		d.t.Fatalf("idempotent replay: HTTP %d %s", got.Code, got.Body)
	}
	d.t.Logf("logical_calls=%d proposal_validation=%v final_status=%s", calls, err, turn.Status)
	return turn, err
}

func modelCalls(name, args string) dialogueScript {
	return func(_ context.Context, req *model.Request) (model.Message, error) {
		if len(req.Messages) == 0 || req.Messages[len(req.Messages)-1].Role != model.RoleUser {
			return model.Message{}, fmt.Errorf("expected current user message")
		}
		return askTool(name, args), nil
	}
}

// AF-AT01,02,06–09,24: the production HTTP/SSE handler uses the real SDK with
// a selectable Phase 1 runner; only the model is scripted. Publication of
// proposed recommendations/empty sets is gated until S-T14.
func TestPhase1MenuToolLoop(t *testing.T) {
	for _, tc := range []struct {
		name, text, status, terminal, action string
		target                               int
		prepare                              func(*phaseDialogue)
	}{
		{"delegate one", "我饿了，不知道吃什么，你帮我选一个", "success", "failed", "recommend", 1, nil},
		{"natural dish", "中午我想来碗海带面，不超过十五块", "partial", "failed", "recommend", 1, nil},
		{"real zero", "中午最多零元，想吃面", "partial", "failed", "recommend", 1, func(d *phaseDialogue) {
			d.sql("UPDATE food SET variants_json=json_set(variants_json,'$[0].price_yuan',0) WHERE id='n2'")
		}},
		{"known empty", "中午想吃烧烤", "no_results", "failed", "no_results", 0, nil},
		{"uncertain allergy", "我好像对某种坚果过敏", "needs_clarification", "completed", "clarify", 0, nil},
		{"known allergy missing evidence", "中午想吃面", "needs_clarification", "completed", "clarify", 0, func(d *phaseDialogue) {
			d.sql("INSERT INTO user_profile VALUES('a','喜欢清淡','花生过敏','today')")
		}},
		{"missing price may qualify", "中午想吃面，最多十二块", "needs_clarification", "completed", "clarify", 0, nil},
		{"missing hours may qualify", "我饿了，不知道吃什么，你帮我选一个", "needs_clarification", "completed", "clarify", 0, func(d *phaseDialogue) { d.sql("UPDATE restaurant SET hours_json='[]'") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := startPhaseDialogue(t)
			if tc.prepare != nil {
				tc.prepare(d)
			}
			d.attach()
			_, err := d.turn("phase", tc.text, tc.terminal, 2, modelCalls("search_menu", "{}"), modelReadsMenu(t, func(r phaseMenuResult) model.Message {
				if r.Status != tc.status || r.Issues == nil || r.Warnings == nil {
					t.Errorf("status/arrays: %+v want %s", r, tc.status)
				}
				if tc.action == "clarify" {
					if r.Data != nil || len(r.Issues) == 0 {
						t.Errorf("unexpected evidence: %+v", r)
					}
					if len(r.Issues) == 0 {
						return say("{}")
					}
					return menuAction(tc.action, nil, []string{}, &r.Issues[0].Message)
				}
				if r.Data == nil || r.Data.ID == "" || r.Data.Candidates == nil || r.Data.Alternatives == nil {
					t.Errorf("missing query: %+v", r)
					return say("{}")
				}
				ids := []string{}
				for _, c := range r.Data.Candidates {
					ids = append(ids, c.ID)
					if tc.name == "real zero" && (c.ID != "n2-v" || c.Price == nil || *c.Price != 0) {
						t.Errorf("nonzero candidate: %+v", c)
					}
				}
				if tc.name == "natural dish" {
					if len(ids) != 1 || ids[0] != "n2-v" || r.Data.Criteria.Keyword == nil || *r.Data.Criteria.Keyword != "海带面" {
						t.Errorf("dish evidence was not retained: %+v", r.Data)
					}
				}
				if tc.name == "delegate one" {
					if r.Data.Criteria.Meal != nil || r.Data.Criteria.Keyword != nil || r.Data.Criteria.Budget != nil {
						t.Errorf("invented defaults: %+v", r.Data.Criteria)
					}
					hasUnknown := false
					for _, c := range r.Data.Candidates {
						hasUnknown = hasUnknown || c.Price == nil
						if len(c.Sources) == 0 {
							t.Error("missing source IDs")
						}
					}
					if !hasUnknown {
						t.Error("no-budgets should retain variants with unknown prices")
					}
				}
				if len(ids) < tc.target {
					t.Errorf("too few candidates: %v", ids)
					return say("{}")
				}
				return menuAction(tc.action, &r.Data.ID, ids[:tc.target], nil)
			}))
			if tc.terminal == "failed" && !strings.Contains(fmt.Sprint(err), "validated menu proposal") {
				t.Fatalf("proposal was not validated: %v", err)
			}
			if state := d.searchState(); state != nil {
				t.Fatalf("unpublished recommendation changed meal state: %+v", state)
			}
		})
	}
}

func phaseRecommend(t *testing.T, result phaseMenuResult, n int) model.Message {
	if result.Data == nil || len(result.Data.Candidates) < n {
		t.Errorf("cannot select %d from %+v", n, result)
		return say("{}")
	}
	ids := make([]string, 0, n)
	for _, c := range result.Data.Candidates[:n] {
		ids = append(ids, c.ID)
	}
	return menuAction("recommend", &result.Data.ID, ids, nil)
}

func checkPhaseBudget(t *testing.T, r phaseMenuResult, budget string, ids ...string) {
	if r.Data == nil || r.Data.Criteria.Budget == nil || *r.Data.Criteria.Budget != budget ||
		r.Data.Criteria.Meal == nil || *r.Data.Criteria.Meal != "lunch" ||
		r.Data.Criteria.Keyword == nil || *r.Data.Criteria.Keyword != "面" {
		t.Errorf("wrong bound conditions: %+v", r)
		return
	}
	var got []string
	for _, c := range r.Data.Candidates {
		got = append(got, c.ID)
	}
	if !slices.Equal(ids, got) {
		t.Errorf("candidates: %v want %v", got, ids)
	}
}

func phaseSearch(id, args string) model.Message {
	call := askTool("search_menu", args)
	call.ToolCalls[0].ID = id
	return call
}

// AF-AT03–05,10,22,27: real menu data, inherited hard limits, query supersession,
// conflicts, and scope checks at the formal chat entry point.
func TestPhase1QueryScope(t *testing.T) {
	d := startPhaseDialogue(t)
	d.send("baseline", "午饭15元以内吃面", "recommendation", askTool("search_menu", "{}"), say(`{"variant_ids":["n2-v","n1-v"]}`))
	saved := d.searchState()
	d.attach()
	var first string
	_, err := d.turn("carry", "帮我推荐午饭", "failed", 2, modelCalls("search_menu", "{}"), modelReadsMenu(t, func(r phaseMenuResult) model.Message {
		checkPhaseBudget(t, r, "15", "n1-v", "n2-v")
		if r.Data != nil {
			first = r.Data.ID
		}
		return phaseRecommend(t, r, 2)
	}))
	if !strings.Contains(fmt.Sprint(err), "validated menu proposal") {
		t.Fatal(err)
	}

	_, err = d.turn("corrected", "这餐最多十四元", "failed", 3, modelCalls("search_menu", `{"max_budget_yuan":"50"}`),
		modelReadsMenu(t, func(r phaseMenuResult) model.Message {
			if r.Status != "constraint_conflict" || r.Data != nil || len(r.Issues) != 1 || r.Issues[0].Code != "budget_conflict" {
				t.Errorf("wrong conflict result: %+v", r)
			}
			return phaseSearch("corrected", `{"max_budget_yuan":null}`)
		}),
		modelReadsMenu(t, func(r phaseMenuResult) model.Message {
			checkPhaseBudget(t, r, "14", "n2-v")
			return phaseRecommend(t, r, 1)
		}))
	if !strings.Contains(fmt.Sprint(err), "validated menu proposal") {
		t.Fatal(err)
	}

	_, err = d.turn("stale", "帮我推荐午饭", "failed", 3, modelCalls("search_menu", "{}"),
		modelReadsMenu(t, func(r phaseMenuResult) model.Message {
			if r.Data != nil {
				first = r.Data.ID
			}
			return phaseSearch("newer", `{"max_budget_yuan":null}`)
		}),
		modelReadsMenu(t, func(r phaseMenuResult) model.Message {
			checkPhaseBudget(t, r, "15", "n1-v", "n2-v")
			return menuAction("recommend", &first, []string{"n1-v", "n2-v"}, nil)
		}))
	if !strings.Contains(fmt.Sprint(err), "query is not current") {
		t.Fatal(err)
	}

	_, err = d.turn("blocked", "帮我推荐午饭", "failed", 3, modelCalls("search_menu", "{}"),
		modelReadsMenu(t, func(r phaseMenuResult) model.Message {
			if r.Data != nil {
				first = r.Data.ID
			}
			return phaseSearch("conflict", `{"max_budget_yuan":"50"}`)
		}),
		modelReadsMenu(t, func(r phaseMenuResult) model.Message {
			if r.Status != "constraint_conflict" || r.Data != nil {
				t.Errorf("conflict retained candidates: %+v", r)
			}
			return menuAction("recommend", &first, []string{"n1-v", "n2-v"}, nil)
		}))
	if !strings.Contains(fmt.Sprint(err), "query is not current") {
		t.Fatal(err)
	}

	d.newConversation()
	_, err = d.turn("foreign", "帮我推荐午饭", "failed", 2, modelCalls("search_menu", "{}"),
		modelReadsMenu(t, func(r phaseMenuResult) model.Message {
			if r.Data == nil || r.Data.Criteria.Budget != nil || r.Data.Criteria.Keyword != nil {
				t.Errorf("inherited another conversation: %+v", r)
			}
			return menuAction("recommend", &first, []string{"n1-v", "n2-v", "r1-v"}, nil)
		}))
	if !strings.Contains(fmt.Sprint(err), "query is not current") {
		t.Fatal(err)
	}
	d.token = d.login("b")
	d.newConversation()
	_, err = d.turn("foreign-account", "帮我推荐午饭", "failed", 2, modelCalls("search_menu", "{}"),
		modelReadsMenu(t, func(r phaseMenuResult) model.Message {
			return menuAction("recommend", &first, []string{"n1-v", "n2-v", "r1-v"}, nil)
		}))
	if !strings.Contains(fmt.Sprint(err), "query is not current") {
		t.Fatal(err)
	}
	if saved == nil || *saved.Budget != 15 {
		t.Fatalf("invalid test baseline: %+v", saved)
	}
}

// AF-AT26–28: invalid choices and factual prose never reach SSE or history.
func TestPhase1ProposalCannotPublishUnverifiedFacts(t *testing.T) {
	for _, tc := range []struct {
		name, text, expected string
		pick                 func(phaseMenuResult) model.Message
	}{
		{"unknown variant", "我饿了，帮我选一个", "outside the current query", func(r phaseMenuResult) model.Message {
			return menuAction("recommend", &r.Data.ID, []string{"forged-v"}, nil)
		}},
		{"invented price", "我饿了，帮我选一个", "invalid menu proposal", func(r phaseMenuResult) model.Message {
			text := "8元，可以放心吃"
			return menuAction("recommend", &r.Data.ID, []string{r.Data.Candidates[0].ID}, &text)
		}},
		{"allergy guarantee", "午饭吃面，别放花生", "clarification does not match", func(r phaseMenuResult) model.Message {
			text := "直接吃就行，不会有反应"
			return menuAction("clarify", nil, []string{}, &text)
		}},
		{"false empty", "我饿了，帮我选一个", "empty proposal conflicts", func(r phaseMenuResult) model.Message { return menuAction("no_results", &r.Data.ID, []string{}, nil) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := startPhaseDialogue(t)
			d.attach()
			got, err := d.turn("reject", tc.text, "failed", 2, modelCalls("search_menu", "{}"), modelReadsMenu(t, tc.pick))
			if !strings.Contains(fmt.Sprint(err), tc.expected) || string(got.Result) != "null" {
				t.Fatalf("decision escaped: %+v %v", got, err)
			}
			history := d.request("GET", "conversations/"+d.conv+"/messages", d.token, "")
			if history.Code != 200 || strings.Contains(history.Body.String(), "放心吃") || strings.Contains(history.Body.String(), "forged-v") || strings.Contains(history.Body.String(), "不会有反应") {
				t.Fatal(history.Body)
			}
		})
	}
	d := startPhaseDialogue(t)
	d.attach()
	_, err := d.turn("mixed", "我饿了，帮我选一个", "failed", 1, func(_ context.Context, _ *model.Request) (model.Message, error) {
		m := askTool("search_menu", "{}")
		m.Content = `{"action":"recommend","query_id":"q","variant_ids":["v"],"text":null}`
		return m, nil
	})
	if !strings.Contains(fmt.Sprint(err), "without a final proposal") {
		t.Fatal(err)
	}
}

// AF-AT25: a SQLite error remains a failed turn, with no ToolResult or second
// model invocation. AF-AT30 exercises old facts, choice, social, and batch.
func TestPhase1LegacyToolCompatibility(t *testing.T) {
	d := startPhaseDialogue(t)
	d.send("baseline", "午饭15元以内吃饭", "recommendation", askTool("search_menu", "{}"), say(`{"variant_ids":["r1-v","r2-v","r3-v"]}`))
	d.attach()
	got, err := d.turn("where", "第二个在哪？", "completed", 1, modelCalls("lookup_fact", `{"kind":"snapshot","positions":[2]}`))
	if err != nil || !strings.Contains(string(got.Result), "鸡肉饭") {
		t.Fatalf("fact: %s %v", got.Result, err)
	}
	got, err = d.turn("choose", "就吃第二个", "completed", 1, modelCalls("choose_card", "{}"))
	if err != nil || !strings.Contains(string(got.Result), "r2-v") {
		t.Fatalf("choice: %s %v", got.Result, err)
	}
	got, err = d.turn("social", "今天有点累", "completed", 1, func(context.Context, *model.Request) (model.Message, error) {
		return say("辛苦了。饿的话，我可以帮你看看校园菜单。"), nil
	})
	if err != nil || !strings.Contains(string(got.Result), "辛苦了") {
		t.Fatalf("social: %s %v", got.Result, err)
	}
	_, err = d.turn("batch", "换一批", "failed", 2, modelCalls("search_menu", "{}"), modelReadsMenu(t, func(r phaseMenuResult) model.Message {
		if r.Status != "partial" || r.Data == nil || len(r.Data.Candidates) != 1 || r.Data.Candidates[0].ID != "r4-v" {
			t.Errorf("batch candidates: %+v", r)
		}
		return phaseRecommend(t, r, 1)
	}))
	if !strings.Contains(fmt.Sprint(err), "validated menu proposal") {
		t.Fatal(err)
	}

	got, err = d.turn("limit", "这餐最多十元，刚才第二个多少钱？", "completed", 1, modelCalls("lookup_fact", `{"kind":"snapshot","positions":[2]}`))
	if err != nil || !strings.Contains(string(got.Result), "clarification") {
		t.Fatalf("mixed: %s %v", got.Result, err)
	}
	_, err = d.turn("after-limit", "换一批", "completed", 2, modelCalls("search_menu", "{}"), modelReadsMenu(t, func(r phaseMenuResult) model.Message {
		if r.Status != "needs_clarification" || r.Data != nil || len(r.Issues) != 1 {
			t.Errorf("went back to old search: %+v", r)
			return say("{}")
		}
		return menuAction("clarify", nil, []string{}, &r.Issues[0].Message)
	}))
	if err != nil {
		t.Fatal(err)
	}
	d.newConversation()
	d.sql("ALTER TABLE food RENAME TO menu_unavailable_for_test")
	_, err = d.turn("failure", "午饭15元以内吃饭", "failed", 1, modelCalls("search_menu", "{}"))
	if err == nil || !strings.Contains(err.Error(), "no such table") {
		t.Fatalf("not a technical failure: %v", err)
	}
}

// AF-AT05/09 and V1 scope: clarify a real evidence gap before search, but
// keep tool feedback recoverable if the model chooses to search first.
func TestPhase1MenuScopeAndSafeClarification(t *testing.T) {
	d := startPhaseDialogue(t)
	d.attach()
	for _, tc := range []struct{ id, text, status, code string }{
		{"group", "午饭两个人，总共23元，同一家店", "needs_clarification", "single_meal_only"},
		{"contradiction", "至少十二块，最多十块，午饭想吃面", "constraint_conflict", "budget_conflict"},
		{"strict", "午饭想吃面，少于十五元", "needs_clarification", "budget_unclear"},
		{"full-width", "午饭想吃面，１２元", "needs_clarification", "budget_unclear"},
		{"negative", "午饭想吃面，最多-5元", "needs_clarification", "budget_unclear"},
		{"wrong-tool", "推荐一本小说", "needs_clarification", "meal_intent_unclear"},
	} {
		t.Run(tc.id, func(t *testing.T) {
			_, err := d.turn(tc.id, tc.text, "completed", 2, modelCalls("search_menu", "{}"), modelReadsMenu(t, func(r phaseMenuResult) model.Message {
				if r.Status != tc.status || r.Data != nil || len(r.Issues) != 1 || r.Issues[0].Code != tc.code {
					t.Errorf("%s: unexpected menu reply: %+v", tc.text, r)
					return say("{}")
				}
				return menuAction("clarify", nil, []string{}, &r.Issues[0].Message)
			}))
			if err != nil {
				t.Fatal(err)
			}
			if state := d.searchState(); state != nil {
				t.Fatalf("scope check created a search: %+v", state)
			}
			d.newConversation()
		})
	}
	_, err := d.turn("prequery", "我好像对某种坚果过敏", "completed", 1, func(_ context.Context, req *model.Request) (model.Message, error) {
		text := "这餐需要避开哪些食材？"
		if !strings.Contains(req.Messages[len(req.Messages)-1].Content, text) {
			return model.Message{}, fmt.Errorf("safe wording missing from model request")
		}
		return menuAction("clarify", nil, []string{}, &text), nil
	})
	if err != nil {
		t.Fatal(err)
	}

	legacy := startPhaseDialogue(t)
	legacy.send("group-old", "午饭两个人，总共23元，同一家店", "recommendation", askTool("search_menu", `{"meal":"lunch","max_budget_yuan":"23"}`))
	legacy.attach()
	got, err := legacy.turn("look-again", "帮我推荐午饭", "completed", 2, modelCalls("search_menu", "{}"), modelReadsMenu(t, func(r phaseMenuResult) model.Message {
		if r.Status != "needs_clarification" || r.Data != nil || len(r.Issues) != 1 || r.Issues[0].Code != "shared_budget_not_inherited" {
			t.Errorf("old group budget inherited: %+v", r)
			return say("{}")
		}
		return menuAction("clarify", nil, []string{}, &r.Issues[0].Message)
	}))
	if err != nil || !strings.Contains(string(got.Result), "多人预算") {
		t.Fatalf("legacy group: %s %v", got.Result, err)
	}
	history := legacy.request("GET", "conversations/"+legacy.conv+"/messages", legacy.token, "")
	if history.Code != 200 || !strings.Contains(history.Body.String(), "23.00") {
		t.Fatalf("old history missing: %s", history.Body)
	}
}

func TestPhase1AlternativesStayOutsidePrimaryCandidates(t *testing.T) {
	d := startPhaseDialogue(t)
	d.sql("UPDATE food SET active=0 WHERE id='unknown'")
	d.attach()
	_, err := d.turn("alternatives", "午饭12元以内吃面", "failed", 2, modelCalls("search_menu", "{}"), modelReadsMenu(t, func(r phaseMenuResult) model.Message {
		if r.Status != "no_results" || r.Data == nil || len(r.Data.Candidates) != 0 || len(r.Data.Alternatives) != 2 {
			t.Errorf("wrong alternatives: %+v", r)
			return say("{}")
		}
		if r.Data.Alternatives[0].ID != "r1-v" || r.Data.Alternatives[0].Reason != "different_dish" ||
			r.Data.Alternatives[1].ID != "n2-v" || r.Data.Alternatives[1].Reason != "over_budget" {
			t.Errorf("unexpected alternatives: %+v", r.Data.Alternatives)
		}
		return menuAction("no_results", &r.Data.ID, []string{}, nil)
	}))
	if !strings.Contains(fmt.Sprint(err), "validated menu proposal") {
		t.Fatal(err)
	}
}

// AF-AT26/28: before the first tool call, a menu turn must still use the
// strict proposal contract. Check all three public representations.
func TestPhase1MenuRejectsLegacyClarificationBeforeTool(t *testing.T) {
	d := startPhaseDialogue(t)
	d.attach()
	const claim = "食堂已经给你预留了一份，直接去领取好吗？"
	d.model.replies <- say(`{"kind":"clarification","text":"` + claim + `"}`)
	path := "conversations/" + d.conv
	const body = `{"client_message_id":"reservation","text":"午饭15元以内吃饭"}`
	stream := d.request("POST", path+"/messages", d.token, body)
	runnerErr := <-d.runnerErrors
	located := d.request("GET", path+"/requests/reservation", d.token, "")
	history := d.request("GET", path+"/messages", d.token, "")
	replayed := d.request("POST", path+"/messages", d.token, body)
	var saved, replay conversation.Turn
	if stream.Code != 200 || strings.Contains(stream.Body.String(), "event: result") ||
		strings.Contains(stream.Body.String(), "event: text_delta") ||
		!strings.Contains(stream.Body.String(), "event: error") ||
		!strings.Contains(stream.Body.String(), `"status":"failed"`) ||
		strings.Contains(stream.Body.String(), claim) {
		t.Errorf("unexpected SSE: HTTP %d %s", stream.Code, stream.Body)
	}
	if located.Code != 200 || json.Unmarshal(located.Body.Bytes(), &saved) != nil ||
		saved.Status != "failed" || string(saved.Result) != "null" {
		t.Errorf("unexpected saved turn: HTTP %d %s", located.Code, located.Body)
	}
	if history.Code != 200 || strings.Contains(history.Body.String(), claim) {
		t.Errorf("unexpected history: HTTP %d %s", history.Code, history.Body)
	}
	if replayed.Code != 200 || json.Unmarshal(replayed.Body.Bytes(), &replay) != nil ||
		!reflect.DeepEqual(replay, saved) || replay.Status != "failed" || strings.Contains(replayed.Body.String(), claim) {
		t.Errorf("unexpected replay: HTTP %d %s", replayed.Code, replayed.Body)
	}
	if runnerErr == nil || len(d.model.prompts) != 1 {
		t.Errorf("expected rejection after a single call, err=%v calls=%d", runnerErr, len(d.model.prompts))
	}
}

// AF-AT26/30: ordinary conversation can still use the legacy response path.
func TestPhase1SocialClarificationBeforeTool(t *testing.T) {
	d := startPhaseDialogue(t)
	d.attach()
	const text = "听起来你有点紧张。要先休息一下吗？"
	got, err := d.turn("social-clarification", "明天有个面试，有点紧张", "completed", 1, func(context.Context, *model.Request) (model.Message, error) {
		return say(`{"kind":"clarification","text":"` + text + `"}`), nil
	})
	if err != nil || !strings.Contains(string(got.Result), text) {
		t.Fatalf("ordinary clarification: %s, %v", got.Result, err)
	}
}
