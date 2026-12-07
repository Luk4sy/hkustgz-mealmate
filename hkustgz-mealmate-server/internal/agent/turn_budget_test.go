package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/conversation"
	"trpc.group/trpc-go/trpc-agent-go/model"
	"trpc.group/trpc-go/trpc-agent-go/model/openai"
	"trpc.group/trpc-go/trpc-agent-go/tool"
	"trpc.group/trpc-go/trpc-agent-go/tool/function"
)

type budgetTestModel struct {
	message model.Message
	calls   atomic.Int32
}

func (m *budgetTestModel) Info() model.Info { return model.Info{Name: "budget-test"} }

func (m *budgetTestModel) GenerateContent(_ context.Context, _ *model.Request) (<-chan *model.Response, error) {
	m.calls.Add(1)
	reason := "stop"
	if len(m.message.ToolCalls) > 0 {
		reason = "tool_calls"
	}
	out := make(chan *model.Response, 1)
	out <- &model.Response{Object: model.ObjectTypeChatCompletion, Done: true, Choices: []model.Choice{{Message: m.message, FinishReason: &reason}}}
	close(out)
	return out, nil
}

func budgetToolMessage(name string, arguments ...string) model.Message {
	m := model.NewAssistantMessage("")
	for i, args := range arguments {
		m.ToolCalls = append(m.ToolCalls, model.ToolCall{ID: fmt.Sprint(i + 1), Type: "function",
			Function: model.FunctionDefinitionParam{Name: name, Arguments: []byte(args)}})
	}
	return m
}

// AF-AT23 exercises real SDK Runner boundaries with one budget across attempts.
func TestTurnBudgetAcrossRunners(t *testing.T) {
	t.Run("seventh model never reaches provider", func(t *testing.T) {
		ctx := withTurnBudget(t.Context(), NewTurnBudget())
		m := &budgetTestModel{message: model.NewAssistantMessage("ok")}
		for i := range 7 {
			out, err := runDialogModel(ctx, m, "test", nil, false, func() bool { return false })
			if i < 6 && (err != nil || out != "ok") || i == 6 && (!errors.Is(err, errTurnBudget) || out != "") {
				t.Fatalf("attempt %d returned %q, %v", i+1, out, err)
			}
		}
		if got := m.calls.Load(); got != 6 {
			t.Fatalf("provider called %d times, want 6", got)
		}
	})
	t.Run("fifth tool blocked after multiple calls and an invalid argument", func(t *testing.T) {
		ctx := withTurnBudget(t.Context(), NewTurnBudget())
		var seen []string
		type input struct {
			Kind string `json:"kind"`
		}
		search := function.NewFunctionTool(func(_ context.Context, args input) (string, error) {
			seen = append(seen, args.Kind)
			return args.Kind, nil
		}, function.WithName("lookup_fact"), function.WithDescription("Return test facts."))
		for _, tc := range []struct {
			name          string
			args          []string
			wantErr       bool
			wantBudgetErr bool
		}{
			{"multiple", []string{`{"kind":"dish"}`, `{"kind":"hours"}`}, false, false},
			{"third", []string{`{"kind":"snapshot"}`}, false, false},
			{"invalid fourth", []string{`{"kind":3}`}, true, false},
			{"blocked fifth", []string{`{"kind":"compare"}`}, true, true},
		} {
			m := &budgetTestModel{message: budgetToolMessage("lookup_fact", tc.args...)}
			_, err := runDialogModel(ctx, m, "test", []tool.Tool{search}, false, func() bool { return true })
			if (err != nil) != tc.wantErr || errors.Is(err, errTurnBudget) != tc.wantBudgetErr || m.calls.Load() != 1 {
				t.Fatalf("%s: error %v, model calls %d", tc.name, err, m.calls.Load())
			}
		}
		if !reflect.DeepEqual(seen, []string{"dish", "hours", "snapshot"}) {
			t.Fatalf("tool effects %v", seen)
		}
	})
}

// AF-AT23 covers atomic reservations, cancellation and the single reselection.
func TestTurnBudgetRejectsBeforeExecution(t *testing.T) {
	b := NewTurnBudget()
	for range 5 {
		if err := b.reserve(t.Context(), budgetModel); err != nil {
			t.Fatal(err)
		}
	}
	var allowed atomic.Int32
	var callers sync.WaitGroup
	for range 16 {
		callers.Go(func() {
			if err := b.reserve(t.Context(), budgetModel); err == nil {
				allowed.Add(1)
			} else if !errors.Is(err, errTurnBudget) {
				t.Error(err)
			}
		})
	}
	callers.Wait()
	if allowed.Load() != 1 {
		t.Fatalf("%d reservations succeeded for the last model slot", allowed.Load())
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := b.reserve(ctx, budgetReselect); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled reservation: %v", err)
	}
	if err := b.reserve(t.Context(), budgetReselect); err != nil {
		t.Fatal(err)
	}
	if err := b.reserve(t.Context(), budgetReselect); !errors.Is(err, errTurnBudget) {
		t.Fatalf("second reselection reservation: %v", err)
	}
}

// AF-AT18 verifies an SDK tool failure cannot trigger another provider call.
func TestTurnBudgetStopsOnTechnicalToolError(t *testing.T) {
	ctx := withTurnBudget(t.Context(), NewTurnBudget())
	m := &budgetTestModel{message: budgetToolMessage("lookup_fact", "{}")}
	toolFailure := errors.New("test tool failure")
	fact := function.NewFunctionTool(func(context.Context, struct{}) (string, error) {
		return "", toolFailure
	}, function.WithName("lookup_fact"), function.WithDescription("Read test facts."))
	_, err := runDialogModel(ctx, m, "test", []tool.Tool{fact}, false, func() bool { return false })
	if !errors.Is(err, toolFailure) || m.calls.Load() != 1 {
		t.Fatalf("tool error %v, model calls %d", err, m.calls.Load())
	}
}

// AF-AT23 uses the actual OpenAI compatible adapter with a local provider.
func TestTurnBudgetCountsHTTPRetryOnce(t *testing.T) {
	var physical atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if physical.Add(1) == 1 {
			w.Header().Set("Retry-After", "0.01")
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"reply","object":"chat.completion","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"ok"}}]}`)
	}))
	defer srv.Close()
	ctx := withTurnBudget(t.Context(), NewTurnBudget())
	b := turnBudgetFromContext(ctx)
	for range 5 {
		if err := b.reserve(ctx, budgetModel); err != nil {
			t.Fatal(err)
		}
	}
	m := openai.New("test", openai.WithBaseURL(srv.URL), openai.WithAPIKey("local-test"))
	out, err := runDialogModel(ctx, m, "test", nil, false, func() bool { return false })
	if err != nil || out != "ok" || physical.Load() != 2 {
		t.Fatalf("reply %q, error %v, HTTP attempts %d", out, err, physical.Load())
	}
	if err := b.reserve(ctx, budgetModel); !errors.Is(err, errTurnBudget) {
		t.Fatalf("expected logical model quota to be exhausted: %v", err)
	}
}

type stalledProvider struct {
	model.Model
	started chan struct{}
	stream  chan *model.Response
}

func (m stalledProvider) GenerateContent(context.Context, *model.Request) (<-chan *model.Response, error) {
	close(m.started)
	return m.stream, nil
}

// AF-AT21 cancellation must release the adapter even if the stream is silent.
func TestTurnCancelledWhileProviderStreamStalls(t *testing.T) {
	m := stalledProvider{started: make(chan struct{}), stream: make(chan *model.Response)}
	defer close(m.stream)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := (deepSeekChat{m}).GenerateContent(ctx, &model.Request{})
		done <- err
	}()
	select {
	case <-m.started:
		cancel()
	case <-time.After(time.Second):
		t.Fatal("provider did not start")
	}
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("stream returned %v after cancellation", err)
		}
	case <-time.After(time.Second):
		t.Fatal("adapter waited on a silent provider after cancellation")
	}
}

// AF-AT30 (S-T17 only). The legacy SDK tools and Go fallbacks each use
// one slot. A valid result can still be committed after the last slot.
func TestTurnBudgetLegacyTools(t *testing.T) {
	for _, tc := range []struct {
		name, text, want string
		reply            model.Message
		choice           bool
	}{
		{"lookup_fact", "第一个多少钱？", "15", budgetToolMessage("lookup_fact", `{"kind":"snapshot"}`), false},
		{"Go fact fallback", "第一个多少钱？", "15", model.NewAssistantMessage("稍等"), false},
		{"choose_card", "就吃第一个", "保存到我的选择", budgetToolMessage("choose_card", "{}"), true},
		{"Go choice fallback", "就吃第一个", "保存到我的选择", model.NewAssistantMessage("稍等"), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			db := foodDB(t)
			if _, err := db.Exec("INSERT INTO conversation VALUES('chat','a','now','now')"); err != nil {
				t.Fatal(err)
			}
			old, fresh, err := conversation.Accept(ctx, db, "a", "chat", "old", "午饭")
			if err != nil || !fresh {
				t.Fatal(old, fresh, err)
			}
			snapshot := json.RawMessage(`{"kind":"recommendation","text":"旧推荐","cards":[{"food_id":"f","variant_id":"cheap","restaurant_id":"r","food_name":"粥","restaurant_name":"食堂","price_yuan":15}],"alternatives":[]}`)
			if err := conversation.Complete(ctx, db, old.RequestID, snapshot); err != nil {
				t.Fatal(err)
			}
			turn, fresh, err := conversation.Accept(ctx, db, "a", "chat", "next", tc.text)
			if err != nil || !fresh {
				t.Fatal(turn, fresh, err)
			}
			m := &budgetTestModel{message: tc.reply}
			b := NewTurnBudget()
			for range 3 {
				if err := b.reserve(ctx, budgetTool); err != nil {
					t.Fatal(err)
				}
			}
			change := conversation.MealSearchChange{}
			raw, err := NewDialogue(db, friday, m)(ctx, Request{Budget: b, UserID: "a", ConversationID: "chat", RequestID: turn.RequestID, Text: tc.text, MealSearchChange: &change})
			var result answer
			if err != nil || json.Unmarshal(raw, &result) != nil || result.Kind != "answer" || !strings.Contains(result.Text, tc.want) || m.calls.Load() != 1 {
				t.Fatalf("reply = %s, err = %v, model calls = %d", raw, err, m.calls.Load())
			}
			if err := b.reserve(ctx, budgetTool); !errors.Is(err, errTurnBudget) {
				t.Fatalf("legacy tool should have used the final slot: %v", err)
			}
			if err := conversation.CompleteWithMealSearch(ctx, db, turn.RequestID, raw, change); err != nil {
				t.Fatal(err)
			}
			var count int
			want := 0
			if tc.choice {
				want = 1
			}
			if err := db.QueryRow("SELECT count(*) FROM meal_choice WHERE food_id='f' AND variant_id='cheap'").Scan(&count); err != nil || count != want {
				t.Fatalf("saved choices = %d, want %d, error = %v", count, want, err)
			}
		})
	}
}
