package runtime

import (
	"context"
	"encoding/json"
	"math"
	"slices"

	"trpc.group/trpc-go/trpc-agent-go/tool"
)

type Arguments struct {
	Op   string
	A, B float64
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

// WithDevelopmentCalculator installs the arithmetic tool and its observation-only
// finalizer together. Call only from test fixtures or the opt-in local CLI.
func WithDevelopmentCalculator(c Config) Config {
	calculate := c.Calculate
	if calculate == nil {
		calculate = Calculate
	}
	c.Tools = append(slices.Clone(c.Tools),
		ToolDefinition{
			Declaration: developmentDeclaration("calculator", "Arithmetic: op add/sub/mul/div and finite numbers a,b.", "op", "a", "b"),
			Validate: func(args json.RawMessage) bool {
				var fields map[string]json.RawMessage
				if err := json.Unmarshal(args, &fields); err != nil || len(fields) != 3 {
					return false
				}
				var op string
				var a, b *float64
				if json.Unmarshal(fields["op"], &op) != nil || json.Unmarshal(fields["a"], &a) != nil ||
					json.Unmarshal(fields["b"], &b) != nil || a == nil || b == nil {
					return false
				}
				return op == "add" || op == "sub" || op == "mul" || op == "div"
			},
			Execute: func(ctx context.Context, ledger Ledger, step Step, id string, args json.RawMessage) (Receipt, error) {
				var input Arguments
				if err := json.Unmarshal(args, &input); err != nil {
					return Rejected("invalid_arguments"), nil
				}
				value, err := calculate(ctx, input)
				if err != nil {
					if code := Code(err); code == "undefined_result" || code == "invalid_arguments" {
						return Rejected(code), nil
					}
					return Receipt{}, Fault("tool_failed")
				}
				return ledger.Observe(ctx, step, id, value)
			},
		},
		ToolDefinition{
			Declaration: developmentDeclaration("finish", "Commit a verified calculator observation using its obs_id.", "obs_id"),
			Validate: func(args json.RawMessage) bool {
				var fields map[string]json.RawMessage
				var id string
				return json.Unmarshal(args, &fields) == nil && len(fields) == 1 && json.Unmarshal(fields["obs_id"], &id) == nil && id != ""
			},
			Execute: func(ctx context.Context, ledger Ledger, step Step, _ string, args json.RawMessage) (Receipt, error) {
				var input struct {
					ID string `json:"obs_id"`
				}
				if err := json.Unmarshal(args, &input); err != nil {
					return Rejected("invalid_arguments"), nil
				}
				return ledger.Finish(ctx, step, input.ID)
			},
		},
	)
	return c
}

// Loose value types keep malformed calls and their corrective receipt in the
// SDK transcript. Each registration validates actual values before execution.
func developmentDeclaration(name, description string, keys ...string) tool.Declaration {
	props := map[string]*tool.Schema{}
	for _, key := range keys {
		props[key] = &tool.Schema{}
	}
	return tool.Declaration{Name: name, Description: description, InputSchema: &tool.Schema{Type: "object", Properties: props}}
}
