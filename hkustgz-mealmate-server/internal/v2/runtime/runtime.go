package runtime

import (
	"context"
	"encoding/json"
	"errors"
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
	InputRev  int             `json:"input_rev"`
	Status    string          `json:"status"`
	Code      string          `json:"code,omitempty"`
	ID        string          `json:"obs_id,omitempty"`
	Value     *float64        `json:"value,omitempty"`
	Wire      json.RawMessage `json:"-"`
	Committed bool            `json:"-"`
}

func (r Receipt) MarshalJSON() ([]byte, error) {
	if len(r.Wire) != 0 {
		return r.Wire, nil
	}
	type calculatorReceipt Receipt
	return json.Marshal(calculatorReceipt(r))
}

func Rejected(code string) Receipt { return Receipt{Status: "not_executed", Code: code} }

type Ledger interface {
	BeginModel(context.Context, []Input, string) (Step, error)
	ResponseReceived(context.Context, Step) error
	RecordHTTP(context.Context, Step) error
	RecordCalls(context.Context, Step, []model.ToolCall) (int, error)
	Observe(context.Context, Step, string, float64) (Receipt, error)
	Finish(context.Context, Step, string) (Receipt, error)
}
type Config struct {
	Tools                 []ToolDefinition
	Instruction           string
	RunContext            func(context.Context, Ledger) ([]model.Message, error)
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
	return c
}

type binding struct {
	step    Step
	name    string
	args    []byte
	invalid bool
	receipt *Receipt
}
type Session struct {
	ledger          Ledger
	config          Config
	provider        model.Model
	sdk             runner.SteerableRunner
	mu              sync.Mutex
	tools           map[string]ToolDefinition
	calls           map[string]*binding
	failure         error
	committed       bool
	contextMessages []model.Message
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
	s.tools = make(map[string]ToolDefinition, len(config.Tools))
	var registered []tool.Tool
	for _, def := range config.Tools {
		name := def.Declaration.Name
		if name == "" || def.Validate == nil || def.Execute == nil {
			return nil, Fault("invalid_tool_registration")
		}
		if _, exists := s.tools[name]; exists {
			return nil, Fault("duplicate_tool_registration")
		}
		s.tools[name] = def
		registered = append(registered, &nativeTool{s: s, definition: def})
	}
	instruction := "Read the user text in each authenticated input envelope. Use one declared native tool at a time. Only a registered finish tool can commit a result."
	if config.Instruction != "" {
		instruction += "\n" + config.Instruction
	}
	a := llmagent.New("mealmate-v2", llmagent.WithModel(guardModel{s}), llmagent.WithTools(registered), llmagent.WithToolCallbacks(callbacks), llmagent.WithEnableParallelTools(false), llmagent.WithMaxLLMCalls(s.config.ModelLimit), llmagent.WithMaxToolIterations(s.config.ToolLimit), llmagent.WithGenerationConfig(model.GenerationConfig{Stream: false}), llmagent.WithInstruction(instruction))
	r := runner.NewRunner("mealmate-v2", a)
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
	if s.config.RunContext != nil {
		messages, err := s.config.RunContext(ctx, s.ledger)
		if err != nil {
			ready()
			return err
		}
		s.contextMessages = messages
	}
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

// ToolDefinition is trusted Go assembly. The same registration controls SDK
// declarations, proposal preflight and execution.
type ToolDefinition struct {
	Declaration tool.Declaration
	Validate    func(json.RawMessage) bool
	Execute     func(context.Context, Ledger, Step, string, json.RawMessage) (Receipt, error)
}

type nativeTool struct {
	s          *Session
	definition ToolDefinition
}

func (t *nativeTool) Declaration() *tool.Declaration { return &t.definition.Declaration }
func (t *nativeTool) Call(ctx context.Context, args []byte) (any, error) {
	s := t.s
	id, ok := tool.ToolCallIDFromContext(ctx)
	s.mu.Lock()
	b := s.calls[id]
	if !ok || b == nil || b.name != t.definition.Declaration.Name || !sameArguments(b.args, args) {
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
	default:
		result, err = t.definition.Execute(ctx, s.ledger, b.step, id, args)
	}
	if err != nil {
		return nil, s.fail(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	result.InputRev = b.step.Rev
	b.receipt = &result
	if t.definition.Declaration.Name == "finish" && (result.Committed || result.Status == "committed") {
		s.committed = true
	}
	return result, nil
}
