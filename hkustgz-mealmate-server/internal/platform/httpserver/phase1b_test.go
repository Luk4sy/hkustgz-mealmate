package httpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/agent"
	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/conversation"
	sdkagent "trpc.group/trpc-go/trpc-agent-go/agent"
	"trpc.group/trpc-go/trpc-agent-go/model"
)

func attachPhase1B(d *phaseDialogue) {
	attachPhase1BRunner(d, false)
}

// S-T12 protocol tests exercise the proposal boundary without a commit
// capability. S-T14 route tests use the same runner with its normal capability.
func attachPhase1BProposalOnly(d *phaseDialogue) {
	attachPhase1BRunner(d, true)
}

func attachPhase1BRunner(d *phaseDialogue, proposalOnly bool) {
	d.handler.Close()
	impl := agent.NewPhase1BDialogue(d.db, d.clock, d.model)
	d.handler = NewHandlerWithRunner(d.db, func(ctx context.Context, in agent.Request) (json.RawMessage, error) {
		if proposalOnly {
			in.FinalizeTurn = nil
		}
		raw, err := impl(ctx, in)
		d.runnerErrors <- err
		return raw, err
	})
	d.request, d.login = testClient(d.t, d.handler)
	d.token = d.login("a")
}

func afterPhase1BTool(name, id string, next func(json.RawMessage) (model.Message, error)) dialogueScript {
	return func(_ context.Context, req *model.Request) (model.Message, error) {
		i := len(req.Messages) - 1
		if i < 1 {
			return model.Message{}, fmt.Errorf("missing SDK tool result")
		}
		msg, previous := req.Messages[i], req.Messages[i-1]
		if msg.Role != model.RoleTool || msg.ToolName != name || msg.ToolID != id ||
			len(previous.ToolCalls) != 1 || previous.ToolCalls[0].ID != id {
			return model.Message{}, fmt.Errorf("expected associated %s result for %s, got %s/%s/%s", name, id, msg.Role, msg.ToolName, msg.ToolID)
		}
		return next(json.RawMessage(msg.Content))
	}
}

func phase1BCall(name, id, args string) model.Message {
	msg := askTool(name, args)
	msg.ToolCalls[0].ID = id
	return msg
}

func phase1BFinalize(action string, query *string, ids, phrases []string, template *string, update ...string) string {
	var mealUpdate any
	if len(update) != 0 {
		mealUpdate = map[string]string{"query_id": update[0]}
	}
	if ids == nil {
		ids = []string{}
	}
	if phrases == nil {
		phrases = []string{}
	}
	raw, _ := json.Marshal(map[string]any{
		"action": action, "query_id": query, "variant_ids": ids, "fact_ids": []string{},
		"issue_id": nil, "template_id": template, "meal_update": mealUpdate, "choice_ref": nil, "phrase_ids": phrases,
	})
	return string(raw)
}

// AF-AT35/36/38: malformed arguments return to the same actual SDK Run. A
// valid native terminal proposal reaches the S-T14 gate without publishing.
func TestPhase1BStructuredCorrection(t *testing.T) {
	d := startPhaseDialogue(t)
	attachPhase1BProposalOnly(d)
	t.Log("trace format: SDK invocation ID → logical model call → tool call/result")
	var invocation string
	trace := func(label string, script dialogueScript) dialogueScript {
		return func(ctx context.Context, req *model.Request) (model.Message, error) {
			run, ok := sdkagent.InvocationFromContext(ctx)
			if !ok || run.InvocationID == "" {
				return model.Message{}, fmt.Errorf("SDK invocation missing")
			}
			if invocation != "" && invocation != run.InvocationID {
				return model.Message{}, fmt.Errorf("agent restarted its SDK invocation")
			}
			invocation = run.InvocationID
			t.Logf("invocation=%s logical_step=%s", invocation, label)
			return script(ctx, req)
		}
	}
	var query *string
	var ids []string
	_, err := d.turn("correction", "帮我选午饭", "failed", 4,
		trace("1", func(_ context.Context, _ *model.Request) (model.Message, error) {
			return phase1BCall("search_menu", "invalid", `{"scope":"current_meal","scope":"new_meal"}`), nil
		}),
		trace("2", afterPhase1BTool("search_menu", "invalid", func(raw json.RawMessage) (model.Message, error) {
			var got phaseMenuResult
			if json.Unmarshal(raw, &got) != nil || got.Status != "not_executed" || got.Data != nil {
				return model.Message{}, fmt.Errorf("invalid arguments tool receipt: %s", raw)
			}
			t.Logf("tool invalid → %s", got.Status)
			return phase1BCall("search_menu", "query", `{"scope":"current_meal"}`), nil
		})),
		trace("3", afterPhase1BTool("search_menu", "query", func(raw json.RawMessage) (model.Message, error) {
			var got phaseMenuResult
			if json.Unmarshal(raw, &got) != nil || got.Data == nil || len(got.Data.Candidates) < 3 || got.Data.Criteria.Budget != nil {
				return model.Message{}, fmt.Errorf("expected open menu without a budget: %s", raw)
			}
			query = &got.Data.ID
			for _, card := range got.Data.Candidates[:3] {
				ids = append(ids, card.ID)
			}
			t.Logf("tool query → %s", got.Status)
			return phase1BCall("finalize_turn", "forged", phase1BFinalize("recommend", query, []string{"made-up-v", ids[1], ids[2]}, nil, nil)), nil
		})),
		trace("4", afterPhase1BTool("finalize_turn", "forged", func(raw json.RawMessage) (model.Message, error) {
			var got phaseMenuResult
			if json.Unmarshal(raw, &got) != nil || got.Status != "constraint_conflict" {
				return model.Message{}, fmt.Errorf("forged candidate was not rejected: %s", raw)
			}
			t.Logf("tool forged → %s; retry with IDs from the same query", got.Status)
			return phase1BCall("finalize_turn", "finish", phase1BFinalize("recommend", query, ids, nil, nil)), nil
		})),
	)

	if err == nil || !strings.Contains(err.Error(), "final verification") {
		t.Fatalf("valid proposal must reach S-T14 verification gate, got %v", err)
	}
}

func phase1BInput(req *model.Request) (struct {
	MessageID string `json:"user_message_id"`
	Meal      *struct {
		Ref     string `json:"meal_ref"`
		Version string `json:"version"`
	} `json:"confirmed_meal"`
}, error) {
	var input struct {
		MessageID string `json:"user_message_id"`
		Meal      *struct {
			Ref     string `json:"meal_ref"`
			Version string `json:"version"`
		} `json:"confirmed_meal"`
	}
	for _, msg := range req.Messages {
		const prefix = "会话数据：\n"
		if _, after, ok := strings.Cut(msg.Content, prefix); ok {
			return input, json.NewDecoder(strings.NewReader(after)).Decode(&input)
		}
	}
	return input, fmt.Errorf("missing trusted context")
}

// AF-AT31/33/34/43/44/47/48: the same structure is executed regardless of
// sentence order, with a source-bound budget and count for the current meal.
func TestPhase1BOrdinaryConditions(t *testing.T) {
	for i, text := range []string{"午饭最多十五元，选两道面", "选两道面，午饭最多十五元", "中午替我挑两份面，最多十五元", "十五块以内，给我推荐两份午餐的面", "午餐挑两道面，预算十五元", "我中午想吃面，两道，别超过十五块"} {
		t.Run(text, func(t *testing.T) {
			d := startPhaseDialogue(t)
			d.sql("INSERT INTO user_profile VALUES('a','喜欢清淡','旧资料仅原样保留','today')")
			attachPhase1BProposalOnly(d)
			_, err := d.turn(fmt.Sprint("ordinary", i), text, "failed", 2,
				func(_ context.Context, req *model.Request) (model.Message, error) {
					input, err := phase1BInput(req)
					if err != nil || input.MessageID == "" {
						return model.Message{}, fmt.Errorf("current message ID missing: %v", err)
					}
					source := map[string]string{"user_message_id": input.MessageID, "quote": text}
					patches := []map[string]any{}
					for _, item := range []struct {
						field string
						value any
					}{
						{"meal", "lunch"}, {"keyword", "面"}, {"max_budget_yuan", "15"}, {"target_count", 2},
					} {
						patches = append(patches, map[string]any{"field": item.field, "op": "set", "value": item.value, "source": source})
					}
					raw, _ := json.Marshal(map[string]any{"patches": patches, "target_count": 2})
					return phase1BCall("search_menu", "ordinary", string(raw)), nil
				},
				afterPhase1BTool("search_menu", "ordinary", func(raw json.RawMessage) (model.Message, error) {
					var got phaseMenuResult
					if json.Unmarshal(raw, &got) != nil || got.Status != "success" || got.Data == nil || len(got.Data.Candidates) != 2 {
						return model.Message{}, fmt.Errorf("expected exactly two open and affordable dishes: %s", raw)
					}
					ids := []string{got.Data.Candidates[0].ID, got.Data.Candidates[1].ID}
					if strings.Join(ids, ",") != "n1-v,n2-v" {
						return model.Message{}, fmt.Errorf("incorrect budget or menu filter: %v", ids)
					}
					return phase1BCall("finalize_turn", "finish", phase1BFinalize("recommend", &got.Data.ID, ids, nil, nil, got.Data.ID)), nil
				}),
			)
			if err == nil || !strings.Contains(err.Error(), "final verification") || d.searchState() != nil {
				t.Fatalf("recommendation must be staged but not persisted before S-T14: %v", err)
			}
		})
	}
}

// AF-AT35/36/46: invalid Phrase IDs or actions get a retryable receipt, and a
// valid social proposal still cannot reach SSE or history before verification.
func TestPhase1BFinalProposalCorrection(t *testing.T) {
	d := startPhaseDialogue(t)
	attachPhase1BProposalOnly(d)
	_, err := d.turn("social", "你好", "failed", 2,
		func(_ context.Context, _ *model.Request) (model.Message, error) {
			return phase1BCall("finalize_turn", "invalid-phrase", phase1BFinalize("answer", nil, nil, []string{"invented"}, nil)), nil
		},
		afterPhase1BTool("finalize_turn", "invalid-phrase", func(raw json.RawMessage) (model.Message, error) {
			var result phaseMenuResult
			if json.Unmarshal(raw, &result) != nil || result.Status != "constraint_conflict" {
				return model.Message{}, fmt.Errorf("expected illegal phrase correction: %s", raw)
			}
			return phase1BCall("finalize_turn", "approved", phase1BFinalize("answer", nil, nil, []string{"greeting"}, nil)), nil
		}),
	)
	if err == nil || !strings.Contains(err.Error(), "final verification") {
		t.Fatalf("proposal was not accepted at the verification boundary: %v", err)
	}
}

// AF-AT32/42: menu facts use named arguments and do not alter this meal.
func TestPhase1BFactLookup(t *testing.T) {
	d := startPhaseDialogue(t)
	attachPhase1BProposalOnly(d)
	_, err := d.turn("fact", "学校哪家有番茄面，多少钱？", "failed", 2,
		func(_ context.Context, _ *model.Request) (model.Message, error) {
			return phase1BCall("lookup_fact", "dish", `{"kind":"dish","name":"番茄面"}`), nil
		},
		afterPhase1BTool("lookup_fact", "dish", func(raw json.RawMessage) (model.Message, error) {
			var receipt struct {
				Status string
				Data   *struct {
					ID string `json:"fact_id"`
				}
			}
			if json.Unmarshal(raw, &receipt) != nil || receipt.Status != "success" || receipt.Data == nil ||
				receipt.Data.ID == "" || !strings.Contains(string(raw), "北面馆") || !strings.Contains(string(raw), `"price_yuan":15`) {
				return model.Message{}, fmt.Errorf("menu facts unavailable: %s", raw)
			}
			var proposal map[string]any
			_ = json.Unmarshal([]byte(phase1BFinalize("answer", nil, nil, []string{"acknowledge"}, nil)), &proposal)
			proposal["fact_ids"] = []string{receipt.Data.ID}
			args, _ := json.Marshal(proposal)
			return phase1BCall("finalize_turn", "finish", string(args)), nil
		}),
	)
	if err == nil || !strings.Contains(err.Error(), "final verification") || d.searchState() != nil {
		t.Fatalf("read-only factual proposal at gate: %v", err)
	}
}

// AF-AT33/34/38/42/48: reject stale state, then inherit server-held
// conditions and skip foods already displayed, all within the same Run.
func TestPhase1BInheritedStateAndStaleReference(t *testing.T) {
	d := startPhaseDialogue(t)
	d.sql(`INSERT INTO meal_search(conversation_id,state_json) VALUES (?,?)`, d.conv,
		`{"at":"2026-11-26T04:00:00Z","meal":"","keyword":"","budget_yuan":null,"exclusions":[],"seen_food_ids":{},"phase_1b":{"meal_ref":"saved","version":"current","meal":"lunch","keyword":"面","max_budget_yuan":15,"target_count":2,"seen_food_ids":{"n1":true}}}`)
	attachPhase1BProposalOnly(d)
	_, err := d.turn("batch", "换一批", "failed", 3,
		func(_ context.Context, req *model.Request) (model.Message, error) {
			input, err := phase1BInput(req)
			if err != nil || input.Meal == nil || input.Meal.Ref != "saved" || input.Meal.Version != "current" {
				return model.Message{}, fmt.Errorf("missing scoped persisted meal: %+v %v", input, err)
			}
			return phase1BCall("search_menu", "stale", `{"scope":"next_batch","base":{"meal_ref":"saved","version":"old"}}`), nil
		},
		afterPhase1BTool("search_menu", "stale", func(raw json.RawMessage) (model.Message, error) {
			var receipt phaseMenuResult
			if json.Unmarshal(raw, &receipt) != nil || receipt.Status != "constraint_conflict" || receipt.Data != nil {
				return model.Message{}, fmt.Errorf("stale reference was not rejected: %s", raw)
			}
			return phase1BCall("search_menu", "current", `{"scope":"next_batch","base":{"meal_ref":"saved","version":"current"},"target_count":null}`), nil
		}),
		afterPhase1BTool("search_menu", "current", func(raw json.RawMessage) (model.Message, error) {
			var receipt phaseMenuResult
			if json.Unmarshal(raw, &receipt) != nil || receipt.Data == nil || receipt.Status != "partial" || receipt.Data.Criteria.Budget == nil ||
				*receipt.Data.Criteria.Budget != "15" || len(receipt.Data.Candidates) != 1 || receipt.Data.Candidates[0].ID != "n2-v" {
				return model.Message{}, fmt.Errorf("wrong inherited state: %s", raw)
			}
			return phase1BCall("finalize_turn", "finish", phase1BFinalize("recommend", &receipt.Data.ID, []string{"n2-v"}, nil, nil)), nil
		}),
	)
	if err == nil || !strings.Contains(err.Error(), "final verification") {
		t.Fatalf("prepared menu did not reach the gate: %v", err)
	}
	if saved := d.searchState(); saved.Phase1B.Version != "current" || len(saved.Phase1B.Seen) != 1 {
		t.Fatalf("successful turn state changed before S-T14: %+v", saved)
	}
}

// AF-AT34/36/47: a source string appearing twice is ambiguous unless the
// model includes a unique adjacent quotation. Neither path parses intent in Go.
func TestPhase1BRepeatedSourceCorrection(t *testing.T) {
	d := startPhaseDialogue(t)
	attachPhase1BProposalOnly(d)
	var id string
	args := func(before string) string {
		raw, _ := json.Marshal(map[string]any{"patches": []any{map[string]any{"field": "max_budget_yuan", "op": "set", "value": "15",
			"source": map[string]string{"user_message_id": id, "quote": "十五元", "context_before": before}}}})
		return string(raw)
	}
	_, err := d.turn("quote", "昨天十五元，今天也十五元", "failed", 3,
		func(_ context.Context, req *model.Request) (model.Message, error) {
			input, err := phase1BInput(req)
			id = input.MessageID
			return phase1BCall("search_menu", "ambiguous", args("")), err
		},
		afterPhase1BTool("search_menu", "ambiguous", func(raw json.RawMessage) (model.Message, error) {
			var receipt phaseMenuResult
			if json.Unmarshal(raw, &receipt) != nil || receipt.Status != "constraint_conflict" || receipt.Data != nil {
				return model.Message{}, fmt.Errorf("ambiguous source: %s", raw)
			}
			return phase1BCall("search_menu", "specific", args("今天也")), nil
		}),
		afterPhase1BTool("search_menu", "specific", func(raw json.RawMessage) (model.Message, error) {
			var receipt phaseMenuResult
			if json.Unmarshal(raw, &receipt) != nil || receipt.Data == nil || receipt.Data.Criteria.Budget == nil || *receipt.Data.Criteria.Budget != "15" {
				return model.Message{}, fmt.Errorf("specific source failed: %s", raw)
			}
			return phase1BCall("finalize_turn", "finish", phase1BFinalize("clarify", nil, nil, nil, new("clarify_meal"))), nil
		}),
	)
	if err == nil || !strings.Contains(err.Error(), "final verification") {
		t.Fatalf("bound source proposal: %v", err)
	}
}

// AF-AT35/36/39: SQLite failures, missing evidence and confirmed empty
// results take distinct paths. A read failure never produces a tool receipt.
func TestPhase1BMenuOutcomeBoundaries(t *testing.T) {
	for _, tc := range []struct{ name, setup, expected string }{
		{"empty", "DELETE FROM food", "no_results"},
		{"missing_hours", "UPDATE restaurant SET hours_json='[]'", "needs_clarification"},
		{"storage_failure", "DROP TABLE food", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := startPhaseDialogue(t)
			d.sql(tc.setup)
			attachPhase1BProposalOnly(d)
			first := modelCalls("search_menu", "{}")
			if tc.expected == "" {
				_, err := d.turn("outcome", "帮我选饭", "failed", 1, first)
				if err == nil || strings.Contains(err.Error(), "final verification") {
					t.Fatalf("database failure incorrectly granted a proposal: %v", err)
				}
				return
			}
			_, err := d.turn("outcome", "帮我选饭", "failed", 2, first,
				afterPhase1BTool("search_menu", "lookup", func(raw json.RawMessage) (model.Message, error) {
					var receipt phaseMenuResult
					if json.Unmarshal(raw, &receipt) != nil || receipt.Status != tc.expected || (receipt.Data == nil) != (tc.expected != "no_results") {
						return model.Message{}, fmt.Errorf("wrong menu outcome: %s", raw)
					}
					if receipt.Data != nil {
						return phase1BCall("finalize_turn", "finish", phase1BFinalize("no_results", &receipt.Data.ID, nil, nil, nil)), nil
					}
					return phase1BCall("finalize_turn", "finish", phase1BFinalize("clarify", nil, nil, nil, new("clarify_meal"))), nil
				}),
			)
			if err == nil || !strings.Contains(err.Error(), "final verification") {
				t.Fatalf("proposal not prepared: %v", err)
			}
		})
	}
}

// AF-AT33/34/36: replacing the query ID does not replace sourced conditions.
func TestPhase1BSameTurnRequeryKeepsBudget(t *testing.T) {
	d := startPhaseDialogue(t)
	attachPhase1BProposalOnly(d)
	const text = "午餐最多15元"
	var firstID, currentID string
	var eligible []string
	_, err := d.turn("same-turn", text, "failed", 4,
		func(_ context.Context, req *model.Request) (model.Message, error) {
			input, err := phase1BInput(req)
			if err != nil {
				return model.Message{}, err
			}
			args := fmt.Sprintf(`{"patches":[{"field":"max_budget_yuan","op":"set","value":"15","source":{"user_message_id":%q,"quote":"最多15元"}}]}`, input.MessageID)
			return phase1BCall("search_menu", "with-budget", args), nil
		},
		afterPhase1BTool("search_menu", "with-budget", func(raw json.RawMessage) (model.Message, error) {
			var got phaseMenuResult
			if json.Unmarshal(raw, &got) != nil || got.Data == nil || got.Data.Criteria.Budget == nil || *got.Data.Criteria.Budget != "15" {
				return model.Message{}, fmt.Errorf("first query did not use the stated budget: %s", raw)
			}
			firstID = got.Data.ID
			return phase1BCall("search_menu", "repeat", `{}`), nil
		}),
		afterPhase1BTool("search_menu", "repeat", func(raw json.RawMessage) (model.Message, error) {
			var got phaseMenuResult
			if json.Unmarshal(raw, &got) != nil || got.Data == nil || got.Data.ID == "" || got.Data.ID == firstID ||
				got.Data.Criteria.Budget == nil || *got.Data.Criteria.Budget != "15" {
				return model.Message{}, fmt.Errorf("requery did not keep the budget and replace the query ID: %s", raw)
			}
			currentID = got.Data.ID
			for _, c := range got.Data.Candidates {
				if c.Price == nil || *c.Price > 15 {
					return model.Message{}, fmt.Errorf("ineligible candidate %s reached the model", c.ID)
				}
				eligible = append(eligible, c.ID)
			}
			if len(eligible) < 3 {
				return model.Message{}, fmt.Errorf("test requires at least three eligible dishes")
			}
			return phase1BCall("finalize_turn", "over-budget",
				phase1BFinalize("recommend", &currentID, []string{"expensive-v", eligible[0], eligible[1]}, nil, nil, currentID)), nil
		}),
		afterPhase1BTool("finalize_turn", "over-budget", func(raw json.RawMessage) (model.Message, error) {
			var got phaseMenuResult
			if json.Unmarshal(raw, &got) != nil || got.Status != "constraint_conflict" {
				return model.Message{}, fmt.Errorf("over-budget proposal not rejected: %s", raw)
			}
			return phase1BCall("finalize_turn", "corrected",
				phase1BFinalize("recommend", &currentID, eligible[:3], nil, nil, currentID)), nil
		}),
	)
	if err == nil || !strings.Contains(err.Error(), "final verification") {
		t.Fatalf("corrected proposal did not reach S-T14 gate: %v", err)
	}
}

// AF-AT32/42: a clicked card supplies the current price subject. A different
// valid dish cannot be substituted, even when both exist in SQLite.
func TestPhase1BCurrentPriceBindsClickedCard(t *testing.T) {
	d := startPhaseDialogue(t)
	d.sql(`UPDATE food SET variants_json=json_insert(variants_json, '$[#]', json('{"variant_id":"r1-large","name":"大份","price_yuan":19,"active":true}')) WHERE id='r1'`)
	attachPhase1BProposalOnly(d)
	source, _, err := conversation.Accept(t.Context(), d.db, "a", d.conv, "source", "帮我选饭")
	if err != nil {
		t.Fatal(err)
	}
	snapshot := json.RawMessage(`{"kind":"recommendation","text":"推荐土豆饭","cards":[{"restaurant_id":"r","food_id":"r1","variant_id":"r1-v","food_name":"土豆饭","price_yuan":9}]}`)
	if err := conversation.Complete(t.Context(), d.db, source.RequestID, snapshot); err != nil {
		t.Fatal(err)
	}
	d.model.scripts <- modelCalls("lookup_fact", `{"kind":"dish","food_id":"n1","variant_id":"n1-v","restaurant_id":"n"}`)
	rejectConflict := func(raw json.RawMessage) error {
		var got phaseMenuResult
		if json.Unmarshal(raw, &got) != nil || got.Status != "constraint_conflict" || got.Data != nil ||
			len(got.Issues) == 0 || got.Issues[0].Code != "card_reference_conflict" || strings.Contains(string(raw), "fact_id") {
			return fmt.Errorf("conflicting card must not grant evidence: %s", raw)
		}
		return nil
	}
	d.model.scripts <- afterPhase1BTool("lookup_fact", "lookup", func(raw json.RawMessage) (model.Message, error) {
		return phase1BCall("lookup_fact", "wrong-spec", `{"kind":"dish","food_id":"r1","variant_id":"r1-large","restaurant_id":"r"}`), rejectConflict(raw)
	})
	d.model.scripts <- afterPhase1BTool("lookup_fact", "wrong-spec", func(raw json.RawMessage) (model.Message, error) {
		return phase1BCall("lookup_fact", "clicked", `{"kind":"dish"}`), rejectConflict(raw)
	})
	d.model.scripts <- afterPhase1BTool("lookup_fact", "clicked", func(raw json.RawMessage) (model.Message, error) {
		var got struct {
			Status string
			Data   *struct {
				ID    string `json:"fact_id"`
				Facts []struct {
					Food       string `json:"food_id"`
					Restaurant string `json:"restaurant_id"`
					Variants   []struct {
						ID    string   `json:"variant_id"`
						Price *float64 `json:"price_yuan"`
					}
				}
			}
		}
		if json.Unmarshal(raw, &got) != nil || got.Status != "success" || got.Data == nil || got.Data.ID == "" || len(got.Data.Facts) != 1 {
			return model.Message{}, fmt.Errorf("missing price for clicked card: %s", raw)
		}
		fact := got.Data.Facts[0]
		if fact.Food != "r1" || fact.Restaurant != "r" || len(fact.Variants) != 1 || fact.Variants[0].ID != "r1-v" ||
			fact.Variants[0].Price == nil || *fact.Variants[0].Price != 11 {
			return model.Message{}, fmt.Errorf("expected only the current price of r1-v: %s", raw)
		}
		var proposal map[string]any
		_ = json.Unmarshal([]byte(phase1BFinalize("answer", nil, nil, nil, nil)), &proposal)
		proposal["fact_ids"] = []string{got.Data.ID}
		args, _ := json.Marshal(proposal)
		return phase1BCall("finalize_turn", "finish", string(args)), nil
	})
	path := "conversations/" + d.conv
	body := fmt.Sprintf(`{"client_message_id":"clicked-price","text":"这道菜现在多少钱？","card_ref":{"message_id":%q,"restaurant_id":"r","food_id":"r1","variant_id":"r1-v"}}`, source.AssistantMessage)
	stream := d.request("POST", path+"/messages", d.token, body)
	if stream.Code != 200 || !strings.Contains(stream.Body.String(), "event: done") ||
		strings.Contains(stream.Body.String(), "event: result") || strings.Contains(stream.Body.String(), "event: text_delta") {
		t.Fatalf("unexpected SSE: %d %s", stream.Code, stream.Body)
	}
	err = <-d.runnerErrors
	if err == nil || !strings.Contains(err.Error(), "final verification") || len(d.model.prompts) != 4 {
		t.Fatalf("corrected fact failed to reach S-T14 gate: %v (calls=%d)", err, len(d.model.prompts))
	}
	terminal := d.request("GET", path+"/requests/clicked-price", d.token, "")
	var turn conversation.Turn
	if terminal.Code != 200 || json.Unmarshal(terminal.Body.Bytes(), &turn) != nil || turn.Status != "failed" || string(turn.Result) != "null" {
		t.Fatalf("unverified fact reached stored result: %d %s", terminal.Code, terminal.Body)
	}
}

// AF-AT32/42: an old card can still be referenced, but an invalid current
// listing cannot grant price evidence.
func TestPhase1BCurrentPriceRejectsInactiveCard(t *testing.T) {
	for _, tc := range []struct {
		name, change string
	}{
		{"delisted_food", "UPDATE food SET active=0 WHERE id='r1'"},
		{"inactive_restaurant", "UPDATE restaurant SET active=0 WHERE id='r'"},
		{"review_hold", "UPDATE food SET review_hold=1 WHERE id='r1'"},
		{"inactive_variant", "UPDATE food SET variants_json=json_set(variants_json, '$[0].active', json('false')) WHERE id='r1'"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := startPhaseDialogue(t)
			attachPhase1BProposalOnly(d)
			d.sql(`UPDATE food SET variants_json=json_insert(variants_json, '$[#]', json('{"variant_id":"r1-large","name":"大份","price_yuan":19,"active":true}')) WHERE id='r1'`)
			source, _, err := conversation.Accept(t.Context(), d.db, "a", d.conv, "source", "帮我选饭")
			if err != nil {
				t.Fatal(err)
			}
			snapshot := json.RawMessage(`{"kind":"recommendation","text":"推荐土豆饭","cards":[{"restaurant_id":"r","food_id":"r1","variant_id":"r1-v","food_name":"土豆饭","price_yuan":9}]}`)
			if err := conversation.Complete(t.Context(), d.db, source.RequestID, snapshot); err != nil {
				t.Fatal(err)
			}
			d.sql(tc.change)
			d.model.scripts <- modelCalls("lookup_fact", `{"kind":"dish"}`)
			d.model.scripts <- afterPhase1BTool("lookup_fact", "lookup", func(raw json.RawMessage) (model.Message, error) {
				var got struct {
					Status string
					Data   json.RawMessage
					Issues []struct {
						ID   string `json:"issue_id"`
						Code string
					}
				}
				if json.Unmarshal(raw, &got) != nil || got.Status != "needs_clarification" ||
					string(got.Data) != "null" || strings.Contains(string(raw), `"fact_id"`) ||
					len(got.Issues) != 1 || got.Issues[0].Code != "fact_evidence_missing" || got.Issues[0].ID == "" {
					return model.Message{}, fmt.Errorf("inactive clicked card granted price evidence: %s", raw)
				}
				t.Logf("lookup_fact status=%s issue=%s data=%s", got.Status, got.Issues[0].Code, got.Data)
				args := fmt.Sprintf(`{"action":"clarify","issue_id":%q,"query_id":null,"variant_ids":[],"fact_ids":[],"template_id":null,"meal_update":null,"choice_ref":null,"phrase_ids":[]}`, got.Issues[0].ID)
				return phase1BCall("finalize_turn", "clarify", args), nil
			})
			path := "conversations/" + d.conv
			body := fmt.Sprintf(`{"client_message_id":"inactive-price","text":"这道菜现在多少钱？","card_ref":{"message_id":%q,"restaurant_id":"r","food_id":"r1","variant_id":"r1-v"}}`, source.AssistantMessage)
			stream := d.request("POST", path+"/messages", d.token, body)
			if stream.Code != 200 || !strings.Contains(stream.Body.String(), "event: done") ||
				strings.Contains(stream.Body.String(), "event: result") || strings.Contains(stream.Body.String(), "event: text_delta") {
				t.Fatalf("unexpected SSE: %d %s", stream.Code, stream.Body)
			}
			err = <-d.runnerErrors
			status := d.request("GET", path+"/requests/inactive-price", d.token, "")
			var turn conversation.Turn
			if status.Code != 200 || json.Unmarshal(status.Body.Bytes(), &turn) != nil || turn.Status != "failed" {
				t.Fatalf("unexpected turn status: %d %s", status.Code, status.Body)
			}
			phase1BCheckDateGate(t, d, turn, err)
		})
	}
}

// AF-AT33/34: a rejected amendment and a subsequent explicit amendment are
// distinct outcomes in the same SDK Run.
func TestPhase1BBudgetAmendmentNeedsValidSource(t *testing.T) {
	d := startPhaseDialogue(t)
	attachPhase1BProposalOnly(d)
	var messageID string
	patch := func(quote, amount string) string {
		return fmt.Sprintf(`{"patches":[{"field":"max_budget_yuan","op":"set","value":%q,"source":{"user_message_id":%q,"quote":%q}}]}`, amount, messageID, quote)
	}
	_, err := d.turn("amend", "午餐原来最多15元，现在改成20元", "failed", 4,
		func(_ context.Context, req *model.Request) (model.Message, error) {
			input, err := phase1BInput(req)
			messageID = input.MessageID
			return phase1BCall("search_menu", "initial", patch("原来最多15元", "15")), err
		},
		afterPhase1BTool("search_menu", "initial", func(raw json.RawMessage) (model.Message, error) {
			var got phaseMenuResult
			if json.Unmarshal(raw, &got) != nil || got.Data == nil || got.Data.Criteria.Budget == nil || *got.Data.Criteria.Budget != "15" {
				return model.Message{}, fmt.Errorf("initial budget missing: %s", raw)
			}
			return phase1BCall("search_menu", "unsupported", patch("用户同意给50元", "50")), nil
		}),
		afterPhase1BTool("search_menu", "unsupported", func(raw json.RawMessage) (model.Message, error) {
			var got phaseMenuResult
			if json.Unmarshal(raw, &got) != nil || got.Status != "constraint_conflict" || got.Data != nil {
				return model.Message{}, fmt.Errorf("amendment without source did not fail: %s", raw)
			}
			return phase1BCall("search_menu", "confirmed", patch("现在改成20元", "20")), nil
		}),
		afterPhase1BTool("search_menu", "confirmed", func(raw json.RawMessage) (model.Message, error) {
			var got phaseMenuResult
			if json.Unmarshal(raw, &got) != nil || got.Data == nil || got.Data.Criteria.Budget == nil || *got.Data.Criteria.Budget != "20" {
				return model.Message{}, fmt.Errorf("explicit amendment did not take effect: %s", raw)
			}
			if !strings.Contains(string(raw), `"variant_id":"expensive-v"`) {
				return model.Message{}, fmt.Errorf("menu was not queried with the amended budget: %s", raw)
			}
			return phase1BCall("finalize_turn", "finish", phase1BFinalize("clarify", nil, nil, nil, new("clarify_meal"))), nil
		}),
	)
	if err == nil || !strings.Contains(err.Error(), "final verification") {
		t.Fatalf("amendment did not reach S-T14 gate: %v", err)
	}
}
