package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/lmorg/ttyphoon/ai/agent/aitypes"
	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/copilot-sdk/go/v2/rpc"
)

// copilotToolSet exposes only TTYphoon's tools. Each invocation still passes
// through the same permission, input decoding and output handling as Eino.
type copilotToolSet struct {
	definitions []copilot.Tool
	allowed     []string
	names       map[string]struct{}
	mu          sync.RWMutex
	beforeCall  func(context.Context, string) error
	afterCall   func(context.Context, string) error
}

func newCopilotToolSet(ctx context.Context, runtime toolExecutionRuntime, tools []aitypes.Tool) (*copilotToolSet, error) {
	if runtime == nil || runtime.toolAgent() == nil {
		return nil, fmt.Errorf("Copilot tools require an agent runtime")
	}
	set := &copilotToolSet{
		definitions: make([]copilot.Tool, 0, len(tools)),
		allowed:     make([]string, 0, len(tools)),
		names:       make(map[string]struct{}, len(tools)),
	}
	for _, tool := range tools {
		if runtime.toolAgent().ToolState(tool.Name()) == ToolStateDisabled {
			continue
		}
		adapter, err := newAgentTool(runtime, tool)
		if err != nil {
			return nil, err
		}
		info, err := adapter.Info(ctx)
		if err != nil {
			return nil, err
		}
		name := uniqueToolName(info.Name, set.names)
		schema, err := info.ParamsOneOf.ToJSONSchema()
		if err != nil {
			return nil, fmt.Errorf("Copilot tool %q schema: %w", tool.Name(), err)
		}
		data, err := json.Marshal(schema)
		if err != nil {
			return nil, fmt.Errorf("Copilot tool %q schema: %w", tool.Name(), err)
		}
		var parameters map[string]any
		if err := json.Unmarshal(data, &parameters); err != nil {
			return nil, fmt.Errorf("Copilot tool %q schema: %w", tool.Name(), err)
		}
		definition := copilot.DefineTool(name, info.Desc, func(arguments json.RawMessage, invocation copilot.ToolInvocation) (copilot.ToolResult, error) {
			if invocation.AgentID != "" {
				return copilot.ToolResult{}, fmt.Errorf("Copilot built-in subagents cannot invoke TTYphoon tools")
			}
			callCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			if invocation.TraceContext != nil {
				stop := context.AfterFunc(invocation.TraceContext, cancel)
				defer stop()
				if err := invocation.TraceContext.Err(); err != nil {
					return copilot.ToolResult{}, err
				}
			}
			if set.beforeCall != nil {
				if err := set.beforeCall(callCtx, tool.Name()); err != nil {
					return copilot.ToolResult{}, err
				}
			}
			output, err := adapter.InvokableRun(callCtx, string(arguments))
			if err != nil {
				return copilot.ToolResult{}, err
			}
			if set.afterCall != nil {
				if err := set.afterCall(callCtx, tool.Name()); err != nil {
					return copilot.ToolResult{}, err
				}
			}
			return copilot.ToolResult{TextResultForLLM: output, ResultType: "success"}, nil
		})
		definition.Parameters = parameters
		definition.Defer = copilot.ToolDeferNever
		definition.OverridesBuiltInTool = true
		set.names[name] = struct{}{}
		set.allowed = append(set.allowed, "custom:"+name)
		set.definitions = append(set.definitions, definition)
	}
	return set, nil
}

func (s *copilotToolSet) permission(request copilot.PermissionRequest, invocation copilot.PermissionInvocation) (rpc.PermissionDecision, error) {
	if request == nil || request.RequiresManagedApproval() || invocation.ManagedSettingsEnabled {
		return &rpc.PermissionDecisionReject{}, nil
	}
	custom, ok := request.(*rpc.PermissionRequestCustomTool)
	if !ok {
		return &rpc.PermissionDecisionReject{}, nil
	}
	s.mu.RLock()
	_, ok = s.names[custom.ToolName]
	s.mu.RUnlock()
	if !ok {
		return &rpc.PermissionDecisionReject{}, nil
	}
	// The actual invocation is still gated by TTYphoon's own permission check.
	return &rpc.PermissionDecisionApproveOnce{}, nil
}
