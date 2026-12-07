package agent

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"trpc.group/trpc-go/trpc-agent-go/model"
	"trpc.group/trpc-go/trpc-agent-go/model/openai"
)

func TestSelectionJSONFollowsToolResult(t *testing.T) {
	for _, tc := range []struct {
		role          model.Role
		name, content string
		want          bool
	}{
		{model.RoleUser, "", "[{}]", false},
		{model.RoleTool, "lookup_fact", `{"status":"success"}`, false},
		{model.RoleTool, "search_menu", "[{}]", true},
		{model.RoleTool, "search_menu", "[]", false},
		{model.RoleTool, "search_menu", "null", false},
		{model.RoleTool, "search_menu", `{"status":"success"}`, true},
		{model.RoleTool, "search_menu", `{"status":"partial"}`, true},
		{model.RoleTool, "search_menu", `{"status":"no_results"}`, true},
		{model.RoleTool, "search_menu", `{"status":"needs_clarification"}`, true},
		{model.RoleTool, "search_menu", `{"status":"constraint_conflict"}`, true},
		{model.RoleTool, "search_menu", `{"status":"error"}`, false},
	} {
		req := &model.Request{Messages: []model.Message{{Role: tc.role, ToolName: tc.name, Content: tc.content}}}
		prepared := deepSeekRequest(req)
		if !prepared.Stream || (prepared.ExtraFields["response_format"] != nil) != tc.want || req.Stream || len(req.ExtraFields) != 0 {
			t.Fatalf("bad request for %+v", tc)
		}
	}
}

type stoppedModel struct{ reason string }

func (m *stoppedModel) Info() model.Info { return model.Info{Name: "test"} }
func (m *stoppedModel) GenerateContent(context.Context, *model.Request) (<-chan *model.Response, error) {
	out := make(chan *model.Response, 1)
	out <- &model.Response{Object: model.ObjectTypeChatCompletion, Done: true, Choices: []model.Choice{{
		Message: model.NewAssistantMessage("incomplete"), FinishReason: &m.reason,
	}}}
	close(out)
	return out, nil
}

func TestIncompleteModelResponseIsNotPublished(t *testing.T) {
	for _, reason := range []string{"length", "content_filter"} {
		t.Run(reason, func(t *testing.T) {
			text, err := runDialogModel(context.Background(), &stoppedModel{reason}, "hello", nil, false, func() bool { return false })
			if err == nil || text != "" {
				t.Fatalf("got %q, error %v", text, err)
			}
		})
	}
}

// The HTTP stream can end cleanly after one chunk even if the provider never
// finished its reply. A partial sentence must not become a successful message.
func TestNativeStreamEndsBeforeFinish(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: "+`{"id":"s","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","content":"half a sentence"}}]}`+"\n\n")
	}))
	defer upstream.Close()
	native := openai.New("test", openai.WithBaseURL(upstream.URL), openai.WithAPIKey("local-test"))
	text, err := runDialogModel(context.Background(), deepSeekChat{native}, "hello", nil, false, func() bool { return false })
	if err == nil || text != "" {
		t.Fatalf("partial upstream reply returned %q, error %v", text, err)
	}
}

func TestNativeStreamCompletesOneToolCall(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, choice := range []string{
			`{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"menu-1","type":"function","function":{"name":"search_menu","arguments":"{"}}]}}`,
			`{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"}"}}]}}`,
			`{"index":0,"delta":{},"finish_reason":"tool_calls"}`,
		} {
			fmt.Fprintf(w, "data: {\"id\":\"s\",\"object\":\"chat.completion.chunk\",\"choices\":[%s]}\n\n", choice)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer upstream.Close()
	native := deepSeekChat{openai.New("test", openai.WithBaseURL(upstream.URL), openai.WithAPIKey("local-test"))}
	out, err := native.GenerateContent(t.Context(), &model.Request{Messages: []model.Message{model.NewUserMessage("test")}})
	if err != nil {
		t.Fatal(err)
	}
	full := <-out
	calls := full.Choices[0].Message.ToolCalls
	if len(calls) != 1 || calls[0].ID != "menu-1" || calls[0].Function.Name != "search_menu" || string(calls[0].Function.Arguments) != "{}" {
		t.Fatalf("bad tool call: %+v", calls)
	}
	if _, ok := <-out; ok {
		t.Fatal("unexpected second response")
	}
}
