package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"sync"

	openaiopt "github.com/openai/openai-go/option"
	"go.uber.org/zap"
	"trpc.group/trpc-go/trpc-agent-go/agent"
	sdklog "trpc.group/trpc-go/trpc-agent-go/log"
	"trpc.group/trpc-go/trpc-agent-go/model"
	"trpc.group/trpc-go/trpc-agent-go/model/openai"
)

// QuietSDK is called at dedicated process startup, before starting any workers.
// The stock loggers may format private tool arguments or provider error bodies.
var quietOnce sync.Once

func QuietSDK() {
	quietOnce.Do(func() {
		quiet := zap.NewNop().Sugar()
		sdklog.Default = quiet
		sdklog.ContextDefault = quiet
	})
}

type requestMeterKey struct{}
type meteredTransport struct{ next http.RoundTripper }

func (t meteredTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if before, ok := r.Context().Value(requestMeterKey{}).(func(context.Context) error); ok {
		if err := before(r.Context()); err != nil {
			return nil, err
		}
	}
	return t.next.RoundTrip(r)
}

const DeepSeekBaseURL = "https://api.deepseek.com/v1"

func NewProvider(name, key, base string, client *http.Client, retries int) model.Model {
	return newProvider(name, key, base, client, retries)
}

func NewDeepSeekProvider(name, key string, client *http.Client) model.Model {
	return newProvider(name, key, DeepSeekBaseURL, client, 0, openai.WithExtraFields(map[string]any{
		"thinking":    map[string]string{"type": "disabled"},
		"tool_choice": "required",
	}))
}

func newProvider(name, key, base string, client *http.Client, retries int, extra ...openai.Option) model.Model {
	metered := *client
	next := client.Transport
	if next == nil {
		next = http.DefaultTransport
	}
	metered.Transport = meteredTransport{next}
	options := []openai.Option{openai.WithBaseURL(base), openai.WithAPIKey(key),
		openai.WithOpenAIOptions(openaiopt.WithHTTPClient(&metered), openaiopt.WithMaxRetries(retries))}
	return openai.New(name, append(options, extra...)...)
}

type guardModel struct{ s *Session }

func (m guardModel) Info() model.Info { return m.s.provider.Info() }
func (m guardModel) GenerateContent(ctx context.Context, q *model.Request) (<-chan *model.Response, error) {
	s := m.s
	s.mu.Lock()
	failure := s.failure
	finished := s.committed
	s.mu.Unlock()
	if failure != nil {
		return nil, failure
	}
	if finished {
		return nil, s.fail(Fault("already_finished"))
	}
	inv, ok := agent.InvocationFromContext(ctx)
	if !ok || inv.InvocationID == "" {
		return nil, s.fail(Fault("missing_invocation"))
	}
	var inputs []Input
	for _, msg := range q.Messages {
		if msg.Role != model.RoleUser {
			continue
		}
		var i Input
		if json.Unmarshal([]byte(msg.Content), &i) != nil || i.Ticket == "" {
			return nil, s.fail(Fault("unbound_input"))
		}
		inputs = append(inputs, i)
	}
	step, err := s.ledger.BeginModel(ctx, inputs, inv.InvocationID)
	if err != nil {
		return nil, s.fail(err)
	}
	providerCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	providerCtx = context.WithValue(providerCtx, requestMeterKey{}, func(ctx context.Context) error { return s.ledger.RecordHTTP(ctx, step) })
	request := q
	if len(s.contextMessages) != 0 {
		copied := *q
		first := 0
		for first < len(q.Messages) && q.Messages[first].Role == model.RoleSystem {
			first++
		}
		copied.Messages = make([]model.Message, 0, len(q.Messages)+len(s.contextMessages))
		copied.Messages = append(copied.Messages, q.Messages[:first]...)
		copied.Messages = append(copied.Messages, s.contextMessages...)
		copied.Messages = append(copied.Messages, q.Messages[first:]...)
		request = &copied
	}
	stream, err := s.provider.GenerateContent(providerCtx, request)
	if err != nil || stream == nil {
		return nil, s.fail(Fault("provider_error"))
	}
	var whole *model.Response
	for {
		select {
		case <-ctx.Done():
			return nil, context.Cause(ctx)
		case resp, ok := <-stream:
			if !ok {
				if err := s.preflight(step, whole); err != nil {
					return nil, s.fail(err)
				}
				out := make(chan *model.Response, 1)
				out <- whole
				close(out)
				return out, nil
			}
			if resp == nil {
				return nil, s.fail(Fault("provider_error"))
			}
			// Receipt of a complete provider response is a transport fact, independent
			// of whether its proposed action passes our business preflight.
			if isProviderCompletion(resp) {
				if err := s.ledger.ResponseReceived(ctx, step); err != nil {
					return nil, s.fail(err)
				}
			}
			if err := s.accountFrame(ctx, step, resp); err != nil {
				return nil, s.fail(err)
			}
			if resp.Error != nil {
				return nil, s.fail(Fault("provider_error"))
			}
			if resp.IsPartial {
				return nil, s.fail(Fault("unexpected_partial_response"))
			}
			if whole != nil {
				return nil, s.fail(Fault("invalid_model_response"))
			}
			whole = resp
		}
	}
}

// Slice 1 uses non-streaming Chat Completions. Dispatch alone, SDK error/
// delta frames, or a nominally "done" frame without an assistant choice
// provide no successful-response witness.
func isProviderCompletion(r *model.Response) bool {
	if r.Error != nil || !r.Done || r.IsPartial || r.Object != model.ObjectTypeChatCompletion || len(r.Choices) == 0 {
		return false
	}
	for _, c := range r.Choices {
		if c.Message.Role != model.RoleAssistant || c.FinishReason == nil || *c.FinishReason == "" {
			return false
		}
	}
	return true
}

// Account for visible proposals before protocol validation or SDK dispatch.
func (s *Session) accountFrame(ctx context.Context, step Step, r *model.Response) error {
	var calls []model.ToolCall
	hasDelta := false
	for _, ch := range r.Choices {
		calls = append(calls, ch.Message.ToolCalls...)
		calls = append(calls, ch.Delta.ToolCalls...)
		hasDelta = hasDelta || len(ch.Delta.ToolCalls) > 0
	}
	if len(calls) == 0 {
		return nil
	}
	// Keep provider-controlled unknown names out of the durable diagnostic ledger.
	for i := range calls {
		if _, ok := s.tools[calls[i].Function.Name]; !ok {
			calls[i].Function.Name = "unknown"
		}
	}
	used, err := s.ledger.RecordCalls(ctx, step, calls)
	if err != nil {
		return err
	}
	if used > s.config.ToolLimit {
		return Fault("tool_budget")
	}
	if hasDelta {
		return Fault("unexpected_partial_response")
	}
	return nil
}
func (s *Session) preflight(step Step, r *model.Response) error {
	if r == nil || !isProviderCompletion(r) {
		return Fault("invalid_model_response")
	}
	var proposals []model.ToolCall
	for _, ch := range r.Choices {
		proposals = append(proposals, ch.Message.ToolCalls...)
	}
	if len(proposals) > 1 {
		return Fault("multiple_tool_calls")
	}
	if len(proposals) == 0 {
		return Fault("missing_finish")
	}
	if len(r.Choices) != 1 {
		return Fault("invalid_model_response")
	}
	ch := r.Choices[0]
	if ch.Message.Role != model.RoleAssistant || ch.Message.Content != "" || ch.FinishReason == nil || *ch.FinishReason != "tool_calls" {
		return Fault("invalid_model_response")
	}
	c := proposals[0]
	if c.ID == "" || len(c.ID) > 128 || c.Type != "function" {
		return Fault("invalid_tool_call")
	}
	def, ok := s.tools[c.Function.Name]
	if !ok {
		return Fault("unknown_tool")
	}
	if !json.Valid(c.Function.Arguments) {
		return Fault("invalid_tool_json")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if old := s.calls[c.ID]; old != nil {
		if old.step.Rev != step.Rev || old.name != c.Function.Name || !sameArguments(old.args, c.Function.Arguments) {
			return Fault("call_id_conflict")
		}
		return nil
	}
	s.calls[c.ID] = &binding{name: c.Function.Name, step: step, args: bytes.Clone(c.Function.Arguments), invalid: !def.Validate(c.Function.Arguments)}
	return nil
}
func sameArguments(a, b []byte) bool {
	if bytes.Equal(a, b) {
		return true
	}
	var x, y map[string]any
	return json.Unmarshal(a, &x) == nil && json.Unmarshal(b, &y) == nil && reflect.DeepEqual(x, y)
}
