package agent

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"trpc.group/trpc-go/trpc-agent-go/agent/llmagent"
	"trpc.group/trpc-go/trpc-agent-go/model"
	"trpc.group/trpc-go/trpc-agent-go/model/openai"
	"trpc.group/trpc-go/trpc-agent-go/runner"
	"trpc.group/trpc-go/trpc-agent-go/tool"
	"trpc.group/trpc-go/trpc-agent-go/tool/function"
)

type sdkCountedModel struct {
	model.Model
	calls atomic.Int32
}

func (m *sdkCountedModel) GenerateContent(ctx context.Context, req *model.Request) (<-chan *model.Response, error) {
	m.calls.Add(1)
	return m.Model.GenerateContent(ctx, req)
}

// AF-AT23 SDK characterization. Exercises the pinned Runner and OpenAI
// adapter; the shared turn counter itself belongs to S-T17.
func TestMenuSDKBeforeTool(t *testing.T) {
	for _, tc := range []struct {
		name           string
		arguments      []string
		httpRetry      bool
		toolRetry      bool
		toolError      bool
		callbackReject bool
		wantBodies     int32
	}{
		{name: "two calls and HTTP retry", arguments: []string{`{"quantity":1}`, `{"quantity":2}`}, httpRetry: true, wantBodies: 2},
		{name: "malformed argument type", arguments: []string{`{"quantity":"wrong type"}`}},
		{name: "callback rejects before execution", arguments: []string{`{"quantity":1}`}, callbackReject: true},
		{name: "SDK tool retry does not reenter callback", arguments: []string{`{"quantity":1}`}, toolRetry: true, toolError: true, wantBodies: 2},
		{name: "no callable retry unless enabled", arguments: []string{`{"quantity":1}`}, toolError: true, wantBodies: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			var physicalCalls atomic.Int32
			var firstReply atomic.Bool
			var resultCount atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := physicalCalls.Add(1)
				if tc.httpRetry && n == 1 {
					w.Header().Set("Retry-After", "0.01")
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				var req struct {
					Messages []struct{ Role string }
				}
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Error(err)
					http.Error(w, "invalid request", http.StatusBadRequest)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				toolResults := int32(0)
				for _, msg := range req.Messages {
					if msg.Role == "tool" {
						toolResults++
					}
				}
				if firstReply.Swap(true) {
					resultCount.Store(toolResults)
					_, _ = io.WriteString(w, `{"id":"done","object":"chat.completion","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"done"}}]}`)
					return
				}
				calls := make([]map[string]any, 0, len(tc.arguments))
				for i, args := range tc.arguments {
					calls = append(calls, map[string]any{
						"id": []string{"call-a", "call-b"}[i], "type": "function",
						"function": map[string]string{"name": "search_menu", "arguments": args},
					})
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"id": "menu", "object": "chat.completion",
					"choices": []map[string]any{{
						"index": 0, "finish_reason": "tool_calls",
						"message": map[string]any{"role": "assistant", "tool_calls": calls},
					}},
				})
			}))
			defer upstream.Close()

			type request struct {
				Quantity int `json:"quantity"`
			}
			var bodies atomic.Int32
			search := function.NewFunctionTool(func(_ context.Context, args request) (int, error) {
				if n := bodies.Add(1); tc.toolError && n == 1 {
					return 0, io.ErrUnexpectedEOF
				}
				return args.Quantity, nil
			}, function.WithName("search_menu"), function.WithDescription("Read the test menu."))
			var mu sync.Mutex
			var beforeIDs []string
			callbacks := tool.NewCallbacks().RegisterBeforeTool(func(_ context.Context, args *tool.BeforeToolArgs) (*tool.BeforeToolResult, error) {
				mu.Lock()
				defer mu.Unlock()
				beforeIDs = append(beforeIDs, args.ToolCallID)
				if tc.callbackReject {
					return nil, context.Canceled
				}
				return nil, nil
			})
			counted := &sdkCountedModel{Model: openai.New("test", openai.WithBaseURL(upstream.URL), openai.WithAPIKey("local-test"))}
			options := []llmagent.Option{
				llmagent.WithModel(counted), llmagent.WithTools([]tool.Tool{search}),
				llmagent.WithToolCallbacks(callbacks), llmagent.WithEnableParallelTools(false),
				llmagent.WithMaxLLMCalls(3), llmagent.WithMaxToolIterations(2),
			}
			if tc.toolRetry {
				options = append(options, llmagent.WithToolCallRetryPolicy(&tool.RetryPolicy{MaxAttempts: 2, InitialInterval: time.Millisecond}))
			}
			r := runner.NewRunner("sdk-callback-test", llmagent.New("sdk-menu", options...))
			defer r.Close()
			events, err := r.Run(ctx, "test", "turn", model.NewUserMessage("use the test tool"))
			if err != nil {
				t.Fatal(err)
			}
			for range events {
			}
			if ctx.Err() != nil {
				t.Fatal(ctx.Err())
			}
			wantIDs := []string{"call-a", "call-b"}[:len(tc.arguments)]
			mu.Lock()
			gotIDs := append([]string(nil), beforeIDs...)
			mu.Unlock()
			if !reflect.DeepEqual(gotIDs, wantIDs) || bodies.Load() != tc.wantBodies {
				t.Fatalf("BeforeTool IDs %v, tool bodies %d, want %v and %d", gotIDs, bodies.Load(), wantIDs, tc.wantBodies)
			}
			if tc.httpRetry && (counted.calls.Load() != 2 || physicalCalls.Load() != 3 || resultCount.Load() != 2) {
				t.Fatalf("logical model calls %d, HTTP attempts %d, tool results %d",
					counted.calls.Load(), physicalCalls.Load(), resultCount.Load())
			}
		})
	}
}
