package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"sync"
	"time"

	"trpc.group/trpc-go/trpc-agent-go/agent"
	"trpc.group/trpc-go/trpc-agent-go/agent/llmagent"
	"trpc.group/trpc-go/trpc-agent-go/model"
	"trpc.group/trpc-go/trpc-agent-go/runner"
	"trpc.group/trpc-go/trpc-agent-go/tool"
)

// Fault contains a public code, never vendor text or raw arguments.
type Fault string

func (f Fault) Error() string { return string(f) }
func Code(err error) string {
	var f Fault
	if errors.As(err, &f) {
		return string(f)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "deadline_exceeded"
	}
	return "execution_failed"
}

type Input struct {
	Seq    int    `json:"input_seq"`
	Ticket string `json:"input_id"`
	Text   string `json:"text"`
}

func (i Input) Message() model.Message {
	v, _ := json.Marshal(i)
	return model.NewUserMessage(string(v))
}

type Step struct {
	ModelNo, Rev int
	Invocation   string
}
type Receipt struct {
	InputRev int      `json:"input_rev"`
	Status   string   `json:"status"`
	Code     string   `json:"code,omitempty"`
	ID       string   `json:"obs_id,omitempty"`
	Value    *float64 `json:"value,omitempty"`
}

func Rejected(code string) Receipt { return Receipt{Status: "not_executed", Code: code} }

type Ledger interface {
	BeginModel(context.Context, []Input, string) (Step, error)
	RecordHTTP(context.Context, Step) error
	RecordCalls(context.Context, Step, []model.ToolCall) (int, error)
	Observe(context.Context, Step, string, float64) (Receipt, error)
	Finish(context.Context, Step, string) (Receipt, error)
}
type Arguments struct {
	Op   string
	A, B float64
}
type Config struct {
	Timeout               time.Duration
	ModelLimit, ToolLimit int
	Calculate             func(context.Context, Arguments) (float64, error)
}

func (c Config) Defaults() Config {
	if c.Timeout <= 0 {
		c.Timeout = 45 * time.Second
	}
	if c.ModelLimit <= 0 {
		c.ModelLimit = 8
	}
	if c.ToolLimit <= 0 {
		c.ToolLimit = 8
	}
	if c.Calculate == nil {
		c.Calculate = Calculate
	}
	return c
}
func Calculate(ctx context.Context, a Arguments) (float64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	var n float64
	switch a.Op {
	case "add":
		n = a.A + a.B
	case "sub":
		n = a.A - a.B
	case "mul":
		n = a.A * a.B
	case "div":
		if a.B == 0 {
			return 0, Fault("undefined_result")
		}
		n = a.A / a.B
	default:
		return 0, Fault("invalid_arguments")
	}
	if math.IsInf(n, 0) || math.IsNaN(n) {
		return 0, Fault("undefined_result")
	}
	return n, nil
}

type binding struct {
	step    Step
	name    string
	args    []byte
	invalid bool
	receipt *Receipt
}
type Session struct {
	ledger    Ledger
	config    Config
	provider  model.Model
	sdk       runner.SteerableRunner
	mu        sync.Mutex
	calls     map[string]*binding
	failure   error
	committed bool
}

func New(provider model.Model, ledger Ledger, config Config) (*Session, error) {
	s := &Session{provider: provider, ledger: ledger, config: config.Defaults(), calls: make(map[string]*binding)}
	callbacks := tool.NewCallbacks().RegisterAfterTool(func(_ context.Context, args *tool.AfterToolArgs) (*tool.AfterToolResult, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if args.ToolName == "finish" && s.committed {
			return &tool.AfterToolResult{SkipSummarization: true}, nil
		}
		return nil, nil
	})
	calc := &nativeTool{s, "calculator", "Arithmetic: op add/sub/mul/div and finite numbers a,b.", []string{"op", "a", "b"}}
	end := &nativeTool{s, "finish", "Commit a verified calculator observation using its obs_id.", []string{"obs_id"}}
	a := llmagent.New("calculator", llmagent.WithModel(guardModel{s}), llmagent.WithTools([]tool.Tool{calc, end}), llmagent.WithToolCallbacks(callbacks), llmagent.WithEnableParallelTools(false), llmagent.WithMaxLLMCalls(s.config.ModelLimit), llmagent.WithMaxToolIterations(s.config.ToolLimit), llmagent.WithGenerationConfig(model.GenerationConfig{Stream: false}), llmagent.WithInstruction("Read the user text in each authenticated input envelope. Use one native tool call at a time. Finish with the current observation ID."))
	r := runner.NewRunner("mealmate-v2-development", a)
	var ok bool
	s.sdk, ok = r.(runner.SteerableRunner)
	if !ok {
		r.Close()
		return nil, Fault("steering_unavailable")
	}
	return s, nil
}
func (s *Session) Steer(id string, i Input) error { return s.sdk.EnqueueUserMessage(id, i.Message()) }
func (s *Session) Run(ctx context.Context, owner, id string, i Input, ready func()) error {
	defer s.sdk.Close()
	events, err := s.sdk.Run(ctx, owner, id, i.Message(), agent.WithRequestID(id), agent.WithToolCallArgumentsJSONRepairEnabled(false))
	ready()
	if err != nil {
		return Fault("runner_failed")
	}
	failed := false
	for e := range events {
		if e != nil && e.IsError() {
			failed = true
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.committed:
		return nil
	case ctx.Err() != nil:
		return context.Cause(ctx)
	case s.failure != nil:
		return s.failure
	case failed:
		return Fault("runner_failed")
	default:
		return Fault("missing_finish")
	}
}
func (s *Session) fail(err error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failure == nil {
		s.failure = err
	}
	return err
}

type nativeTool struct {
	s                 *Session
	name, description string
	keys              []string
}

func (t *nativeTool) Declaration() *tool.Declaration {
	// Keep the SDK transcript schema permissive on value types so a bad call and its
	// matching correction remain in history. The complete batch is strictly preflighted.
	props := map[string]*tool.Schema{}
	for _, k := range t.keys {
		props[k] = &tool.Schema{}
	}
	return &tool.Declaration{Name: t.name, Description: t.description, InputSchema: &tool.Schema{Type: "object", Properties: props}}
}
func (t *nativeTool) Call(ctx context.Context, args []byte) (any, error) {
	s := t.s
	id, ok := tool.ToolCallIDFromContext(ctx)
	s.mu.Lock()
	b := s.calls[id]
	if !ok || b == nil || b.name != t.name || !sameArguments(b.args, args) {
		s.mu.Unlock()
		return nil, s.fail(Fault("unbound_call"))
	}
	if b.receipt != nil {
		r := *b.receipt
		s.mu.Unlock()
		return r, nil
	}
	s.mu.Unlock()
	var result Receipt
	var err error
	switch {
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case b.invalid:
		result = Rejected("invalid_arguments")
	case t.name == "finish":
		var input struct {
			ID string `json:"obs_id"`
		}
		_ = json.Unmarshal(args, &input)
		result, err = s.ledger.Finish(ctx, b.step, input.ID)
	default:
		var input Arguments
		_ = json.Unmarshal(args, &input)
		var value float64
		value, err = s.config.Calculate(ctx, input)
		if err == nil {
			result, err = s.ledger.Observe(ctx, b.step, id, value)
		} else if code := Code(err); code == "undefined_result" || code == "invalid_arguments" {
			result = Rejected(code)
			err = nil
		} else {
			err = Fault("tool_failed")
		}
	}
	if err != nil {
		return nil, s.fail(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	result.InputRev = b.step.Rev
	b.receipt = &result
	if t.name == "finish" && result.Status == "committed" {
		s.committed = true
	}
	return result, nil
}
