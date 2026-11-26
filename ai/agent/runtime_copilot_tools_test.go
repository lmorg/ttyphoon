package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/lmorg/ttyphoon/ai/agent/aitypes"
	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/copilot-sdk/go/v2/rpc"
)

func TestCopilotToolSetEnforcesTTYphoonToolState(t *testing.T) {
	tool := &fakeStructuredAgentTool{fakeAgentTool: &fakeAgentTool{enabled: true}}
	owner := &Agent{
		_tools:     []aitypes.Tool{tool},
		toolStates: map[string]string{tool.Name(): ToolStateAlways},
	}
	set, err := newCopilotToolSet(context.Background(), &einoRuntime{agent: owner}, owner._tools)
	if err != nil {
		t.Fatal(err)
	}
	if len(set.definitions) != 1 || len(set.allowed) != 1 || set.allowed[0] != "custom:fake_tool" {
		t.Fatalf("unexpected Copilot tools: %#v", set.allowed)
	}
	handler := set.definitions[0].Handler
	args := map[string]any{"query": "needle", "json": map[string]any{"n": json.Number("9007199254740993")}}
	result, err := handler(copilot.ToolInvocation{Arguments: args})
	if err != nil || result.TextResultForLLM != "structured result" {
		t.Fatalf("allowed tool result = %#v, %v", result, err)
	}
	if tool.input == nil || tool.input.JSON.(map[string]any)["n"] != json.Number("9007199254740993") {
		t.Fatalf("tool input = %#v", tool.input)
	}

	tool.input = nil
	owner.toolStates[tool.Name()] = ToolStateDisabled
	result, err = handler(copilot.ToolInvocation{Arguments: args})
	if err != nil || !strings.Contains(result.TextResultForLLM, "disabled") || tool.input != nil {
		t.Fatalf("disabled tool result = %#v, %v; input = %#v", result, err, tool.input)
	}
	disabledSet, err := newCopilotToolSet(context.Background(), &einoRuntime{agent: owner}, owner._tools)
	if err != nil || len(disabledSet.allowed) != 0 {
		t.Fatalf("disabled tool was registered: %#v, %v", disabledSet, err)
	}
}

func TestCopilotToolSetRequestsTTYphoonApproval(t *testing.T) {
	for _, tc := range []struct {
		decision string
		executes bool
	}{
		{decision: "deny-once"},
		{decision: "allow-once", executes: true},
	} {
		t.Run(tc.decision, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			tool := &namedCopilotTestTool{
				fakeStructuredAgentTool: &fakeStructuredAgentTool{fakeAgentTool: &fakeAgentTool{enabled: true}},
				name:                    "grep",
			}
			owner := &Agent{_tools: []aitypes.Tool{tool}, toolStates: map[string]string{tool.Name(): ToolStateApproval}}
			set, err := newCopilotToolSet(ctx, &einoRuntime{agent: owner}, owner._tools)
			if err != nil {
				t.Fatal(err)
			}
			if len(set.definitions) != 1 || !set.definitions[0].OverridesBuiltInTool {
				t.Fatal("custom grep does not override the SDK built-in")
			}
			type outcome struct {
				result copilot.ToolResult
				err    error
			}
			done := make(chan outcome, 1)
			go func() {
				result, err := set.definitions[0].Handler(copilot.ToolInvocation{Arguments: map[string]any{"query": "needle"}})
				done <- outcome{result, err}
			}()
			var requestID string
			deadline := time.Now().Add(time.Second)
			for time.Now().Before(deadline) {
				writePermissionRequests.mu.Lock()
				for id, request := range writePermissionRequests.m {
					if request.toolName == tool.Name() {
						requestID = id
						break
					}
				}
				writePermissionRequests.mu.Unlock()
				if requestID != "" {
					break
				}
				time.Sleep(time.Millisecond)
			}
			if requestID == "" {
				t.Fatal("no TTYphoon permission request")
			}
			if err := ResolveWritePermissionRequest(requestID, tc.decision, ""); err != nil {
				t.Fatal(err)
			}
			result := <-done
			if result.err != nil || (tool.input != nil) != tc.executes {
				t.Fatalf("tool result = %#v, %v; input = %#v", result.result, result.err, tool.input)
			}
			if !tc.executes && !strings.Contains(result.result.TextResultForLLM, "refused") {
				t.Fatalf("denied result = %#v", result.result)
			}
		})
	}
}

func TestCopilotToolSetRejectsUnexpectedPermissionAndSubagents(t *testing.T) {
	tool := &fakeStructuredAgentTool{fakeAgentTool: &fakeAgentTool{enabled: true}}
	owner := &Agent{_tools: []aitypes.Tool{tool}, toolStates: map[string]string{tool.Name(): ToolStateAlways}}
	set, err := newCopilotToolSet(context.Background(), &einoRuntime{agent: owner}, owner._tools)
	if err != nil {
		t.Fatal(err)
	}
	managed := true
	for _, tc := range []struct {
		name       string
		request    copilot.PermissionRequest
		invocation copilot.PermissionInvocation
		approved   bool
	}{
		{name: "known", request: &rpc.PermissionRequestCustomTool{ToolName: "fake_tool"}, approved: true},
		{name: "unknown", request: &rpc.PermissionRequestCustomTool{ToolName: "other"}},
		{name: "managed request", request: &rpc.PermissionRequestCustomTool{ToolName: "fake_tool", ManagedApprovalRequired: &managed}},
		{name: "managed settings", request: &rpc.PermissionRequestCustomTool{ToolName: "fake_tool"}, invocation: copilot.PermissionInvocation{ManagedSettingsEnabled: true}},
		{name: "different permission", request: &rpc.PermissionRequestShell{}},
		{name: "nil"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			decision, err := set.permission(tc.request, tc.invocation)
			if err != nil {
				t.Fatal(err)
			}
			_, approved := decision.(*rpc.PermissionDecisionApproveOnce)
			if approved != tc.approved {
				t.Fatalf("decision = %T, want approved=%v", decision, tc.approved)
			}
		})
	}
	if _, err := set.definitions[0].Handler(copilot.ToolInvocation{Arguments: map[string]any{}, AgentID: "child"}); err == nil || tool.input != nil {
		t.Fatalf("built-in subagent invocation error = %v; input = %#v", err, tool.input)
	}
}

func TestCopilotToolSetHonoursCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	tool := &fakeStructuredAgentTool{fakeAgentTool: &fakeAgentTool{enabled: true}}
	owner := &Agent{_tools: []aitypes.Tool{tool}, toolStates: map[string]string{tool.Name(): ToolStateAlways}}
	set, err := newCopilotToolSet(ctx, &einoRuntime{agent: owner}, owner._tools)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	if _, err := set.definitions[0].Handler(copilot.ToolInvocation{Arguments: map[string]any{}}); !errors.Is(err, context.Canceled) || tool.input != nil {
		t.Fatalf("cancelled invocation error = %v; input = %#v", err, tool.input)
	}
}

func TestCopilotToolSetHonoursInvocationCancellation(t *testing.T) {
	tool := &fakeStructuredAgentTool{fakeAgentTool: &fakeAgentTool{enabled: true}}
	owner := &Agent{_tools: []aitypes.Tool{tool}, toolStates: map[string]string{tool.Name(): ToolStateAlways}}
	set, err := newCopilotToolSet(context.Background(), &einoRuntime{agent: owner}, owner._tools)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := set.definitions[0].Handler(copilot.ToolInvocation{Arguments: map[string]any{}, TraceContext: ctx}); !errors.Is(err, context.Canceled) || tool.input != nil {
		t.Fatalf("cancelled invocation error = %v; input = %#v", err, tool.input)
	}
}
