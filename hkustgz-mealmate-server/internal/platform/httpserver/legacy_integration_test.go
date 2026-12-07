package httpserver

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"trpc.group/trpc-go/trpc-agent-go/model"
)

func legacyIntegrationRun(t *testing.T) *dialogueRun {
	t.Helper()
	d := newDialogueRunWithClock(t, func() time.Time {
		return time.Date(2026, 11, 26, 15, 47, 0, 0, time.UTC)
	})
	d.seedMenu()
	d.sql("UPDATE food SET name='手工牛肉面',sources_json='[{\"source_id\":\"menu-beef\"}]' WHERE id='n2'")
	d.sql("UPDATE food SET sources_json='[{\"source_id\":\"menu-tomato\"}]' WHERE id='n1'")
	return d
}

func legacyAssertText(t *testing.T, result dialogueResult, snippets ...string) {
	t.Helper()
	for _, want := range snippets {
		if !strings.Contains(result.Text, want) {
			t.Fatalf("reply %q does not contain %q", result.Text, want)
		}
	}
	for _, unwanted := range []string{"请确认用餐时段、预算上限", "你想查今天的哪一餐"} {
		if strings.Contains(result.stream, unwanted) {
			t.Fatalf("unexpected generic question: %s", result.stream)
		}
	}
}

func TestLegacyIntegrationRepairs(t *testing.T) {
	t.Run("D01_D10_wrong_tool_for_fact", func(t *testing.T) {
		d := legacyIntegrationRun(t)
		result := d.send("fact", "学校哪家有牛肉面？", "answer", askTool("search_menu", `{"meal":"dinner","keyword":"面"}`))
		legacyAssertText(t, result, "北面馆", "手工牛肉面", "13.00 元")
		if len(result.Cards) != 0 || len(result.Sources) == 0 || d.searchState() != nil {
			t.Fatalf("not a sourced fact result: %+v", result)
		}
	})
	t.Run("D02_normal_budget_recommendation", func(t *testing.T) {
		d := legacyIntegrationRun(t)
		result := d.send("meal", "午饭15元以内帮我选一份。", "recommendation",
			askTool("search_menu", `{"meal":"lunch","max_budget_yuan":"15"}`), say(`{"variant_ids":["r1-v"]}`))
		if len(result.Cards) != 1 || result.Cards[0].Price == nil || *result.Cards[0].Price != 11 {
			t.Fatalf("want one in-budget verified card: %+v", result.Cards)
		}
	})
	t.Run("D02_model_offers_three_for_one", func(t *testing.T) {
		d := legacyIntegrationRun(t)
		search := askTool("search_menu", `{"meal":"lunch","max_budget_yuan":"15"}`)
		result := d.send("extra-ids", "午饭15元以内帮我选一份。", "recommendation",
			search, say(`{"variant_ids":["r3-v","r1-v","r2-v"]}`))
		if len(result.Cards) != 1 || result.Cards[0].ID != "r3-v" {
			t.Fatalf("want the first verified choice only: %+v", result.Cards)
		}
		d.send("bad-id", "午饭15元以内帮我选一份。", "failed",
			search, say(`{"variant_ids":["r3-v","fabricated-v"]}`))
	})
	t.Run("D03_no_invented_empty_result", func(t *testing.T) {
		d := legacyIntegrationRun(t)
		result := d.send("unclear", "找一下。", "clarification", askTool("search_menu", `{}`))
		legacyAssertText(t, result, "想查")
		d.sql("DROP TABLE food")
		d.send("technical-error", "学校哪家有牛肉面？", "failed", askTool("search_menu", `{}`))
	})
	t.Run("D03_refused_tool_uses_verified_clarification", func(t *testing.T) {
		const safe = "你想查哪道菜的菜单记录，还是让我帮你选一餐？"
		for _, tc := range []struct {
			name, prose, reply string
		}{
			{"obvious_claim", "已经帮你查过了，没有合适的候选。", "已经帮你查过了，没有合适的候选。"},
			{"review_reproduction", "符合条件的菜是零道，要不要放宽条件？", `{"kind":"clarification","text":"符合条件的菜是零道，要不要放宽条件？"}`},
			{"unverified_question", "预算放宽到五十块好吗？", `{"kind":"clarification","text":"预算放宽到五十块好吗？"}`},
			{"malformed_model_output", "{invalid", "{invalid"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				d := legacyIntegrationRun(t)
				result := d.sendScript("unsupported", "今天有点累，不知道吃啥", "clarification",
					func(context.Context, *model.Request) (model.Message, error) {
						return askTool("search_menu", "{}"), nil
					},
					func(_ context.Context, req *model.Request) (model.Message, error) {
						last := req.Messages[len(req.Messages)-1]
						if last.Role != model.RoleTool || last.ToolName != "search_menu" || !strings.Contains(last.Content, "not_executed") {
							return model.Message{}, errors.New("a refused tool call must not look like an empty query")
						}
						return say(tc.reply), nil
					})
				if result.Text != safe || strings.Contains(result.stream, tc.prose) || len(result.Cards) != 0 || len(result.Sources) != 0 {
					t.Fatalf("want only the Go clarification, got %s", result.stream)
				}
				history := d.request("GET", "conversations/"+d.conv+"/messages", d.token, "")
				if history.Code != 200 || !strings.Contains(history.Body.String(), safe) || strings.Contains(history.Body.String(), tc.prose) {
					t.Fatalf("unexpected persisted history: %d %s", history.Code, history.Body)
				}
				if d.searchState() != nil {
					t.Fatal("refused query saved meal search state")
				}
			})
		}
	})
	t.Run("D04_resume_and_complete", func(t *testing.T) {
		d := legacyIntegrationRun(t)
		d.send("fact", "学校哪家有牛肉面还有货吗？", "clarification", askTool("lookup_fact", `{"kind":"dish","name":"牛肉面"}`))
		d.sql("UPDATE food SET variants_json=json_set(variants_json,'$[0].price_yuan',14) WHERE id='n2'")
		result := d.send("resume", "继续吧。", "answer", askTool("search_menu", `{}`))
		legacyAssertText(t, result, "牛肉面", "14.00 元")
		if len(result.Sources) == 0 {
			t.Fatal("missing fresh menu evidence")
		}
		result = d.send("closed", "继续吧。", "clarification", askTool("search_menu", `{}`))
		if strings.Contains(result.Text, "14.00") {
			t.Fatal("completed task was executed again")
		}
	})
	t.Run("D05_resume_after_side_topic", func(t *testing.T) {
		d := legacyIntegrationRun(t)
		d.send("fact", "学校哪家有牛肉面还有货吗？", "clarification", askTool("lookup_fact", `{"kind":"dish","name":"牛肉面"}`))
		d.send("side-topic", "现在几点了？", "answer", say("现在接近午夜。"))
		result := d.send("resume", "找一下。", "answer", askTool("lookup_fact", `{"kind":"dish","name":"牛肉面"}`))
		legacyAssertText(t, result, "牛肉面", "13.00 元")
	})
	t.Run("D06_ambiguous_tasks", func(t *testing.T) {
		d := legacyIntegrationRun(t)
		d.send("beef", "学校哪家有牛肉面还有货吗？", "clarification", askTool("lookup_fact", `{"kind":"dish","name":"牛肉面"}`))
		d.send("tomato", "学校哪家有番茄面还有货吗？", "clarification", askTool("lookup_fact", `{"kind":"dish","name":"番茄面"}`))
		result := d.send("ambiguous", "找一下。", "clarification", askTool("lookup_fact", `{"kind":"dish","name":"番茄面"}`))
		legacyAssertText(t, result, "牛肉面", "番茄面")
		if len(result.Sources) != 0 {
			t.Fatal("ambiguous continuation queried a candidate")
		}
	})
	t.Run("D07_conversation_and_account_isolation", func(t *testing.T) {
		d := legacyIntegrationRun(t)
		d.send("beef", "学校哪家有牛肉面还有货吗？", "clarification", askTool("lookup_fact", `{"kind":"dish","name":"牛肉面"}`))
		d.newConversation()
		for i := range 2 {
			if i == 1 {
				d.token = d.login("b")
				d.newConversation()
			}
			result := d.send("isolated", "找一下。", "clarification", askTool("search_menu", `{}`))
			if strings.Contains(result.Text, "牛肉面") || len(result.Sources) != 0 {
				t.Fatalf("cross-conversation task: %+v", result)
			}
		}
	})
	t.Run("D08_D09_preserve_resolution_and_explicit_change", func(t *testing.T) {
		d := legacyIntegrationRun(t)
		for _, turn := range []struct{ id, text string }{
			{"future", "我就想明天午饭吃。"}, {"date-only", "明天。"},
		} {
			result := d.send(turn.id, turn.text, "clarification", askTool("search_menu", `{"meal":"lunch"}`))
			legacyAssertText(t, result, "11月27日", "午饭", "实际供应")
			if len(result.Cards) != 0 || d.searchState() != nil {
				t.Fatal("future request was executed against today's menu")
			}
			// Set the accepted turn's historical clock to the same fixed
			// time used by the agent, independently of the test run date.
			d.sql("UPDATE message SET created_at=? WHERE request_id=(SELECT request_id FROM conversation_turn WHERE conversation_id=? AND client_message_id=?)",
				d.clock().Format(time.RFC3339Nano), d.conv, turn.id)
		}
		result := d.send("today", "改成今天。", "recommendation",
			askTool("search_menu", `{"meal":"lunch"}`), say(`{"variant_ids":["r1-v","r2-v","r3-v"]}`))
		state := d.searchState()
		if len(result.Cards) != 3 || state == nil || state.Meal != "lunch" || state.At.In(time.FixedZone("campus", 8*3600)).Format(time.DateOnly) != "2026-11-26" {
			t.Fatalf("explicit date correction did not query today's lunch: %+v, %+v", result.Cards, state)
		}
	})
}
