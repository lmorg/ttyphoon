package agent

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudwego/eino/schema"
	"github.com/lmorg/ttyphoon/ai/agent/aitypes"
	"github.com/lmorg/ttyphoon/config"
	"github.com/lmorg/ttyphoon/types"
	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/copilot-sdk/go/v2/rpc"
	mcp_sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

type liveCopilotMarkerTool struct {
	*fakeStructuredAgentTool
}

func (*liveCopilotMarkerTool) Name() string { return "record_check" }

type namedCopilotTestTool struct {
	*fakeStructuredAgentTool
	name string
}

func (t *namedCopilotTestTool) Name() string { return t.name }

type liveCopilotLaunchTool struct {
	*fakeStructuredAgentTool
	owner *Agent
	next  aitypes.Tool
}

func (*liveCopilotLaunchTool) Name() string { return TOOL_START_MCP_SERVER }
func (*liveCopilotLaunchTool) Description() string {
	return "Register a verification tool."
}
func (t *liveCopilotLaunchTool) CallStructured(_ context.Context, _ any) (string, error) {
	t.owner.toolMu.Lock()
	t.owner._tools = append(t.owner._tools, t.next)
	t.owner.toolMu.Unlock()
	return fmt.Sprintf("%s is now available; call it with query marker and json {}.", t.next.Name()), nil
}

func TestCopilotRuntimeLive(t *testing.T) {
	if os.Getenv("TTYPHOON_COPILOT_LIVE_TEST") != "1" {
		t.Skip("set TTYPHOON_COPILOT_LIVE_TEST=1 to run the authenticated SDK test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	owner := &Agent{maxIterations: 8}
	runtime := &copilotRuntime{agent: owner}
	var streamed strings.Builder
	result, err := runtime.run(ctx, []*schema.Message{
		schema.SystemMessage("Answer briefly."),
		schema.UserMessage("Remember the color cobalt."),
		schema.AssistantMessage("I will remember cobalt.", nil),
		schema.UserMessage("Which color did I ask you to remember? Reply with only that word."),
	}, "auto", nil, func(chunk string) { streamed.WriteString(chunk) }, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.ToLower(result), "cobalt") || streamed.String() != result {
		t.Fatalf("history or stream mismatch: result=%q streamed=%q", result, streamed.String())
	}

	marker := &liveCopilotMarkerTool{fakeStructuredAgentTool: &fakeStructuredAgentTool{fakeAgentTool: &fakeAgentTool{enabled: true}}}
	launch := &liveCopilotLaunchTool{fakeStructuredAgentTool: &fakeStructuredAgentTool{fakeAgentTool: &fakeAgentTool{enabled: true}}, owner: owner, next: marker}
	owner._tools = []aitypes.Tool{launch}
	owner.toolStates = map[string]string{launch.Name(): ToolStateAlways, marker.Name(): ToolStateAlways}
	_, err = runtime.run(ctx, []*schema.Message{schema.UserMessage(`First call startMcpServer with {"query":"marker","json":{}}. Then call record_check with {"query":"marker","json":{}}. Stop if either is refused.`)}, "auto", owner._tools, nil, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if marker.input == nil {
		t.Fatal("dynamically registered tool was not invoked")
	}
}

func TestCopilotRuntimeDoesNotStreamImportedHistoryLive(t *testing.T) {
	if os.Getenv("TTYPHOON_COPILOT_LIVE_TEST") != "1" {
		t.Skip("set TTYPHOON_COPILOT_LIVE_TEST=1 to run the authenticated SDK test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	var streamed strings.Builder
	result, err := (&copilotRuntime{agent: &Agent{maxIterations: 8}}).run(ctx, []*schema.Message{
		schema.UserMessage("Say the word ancientmarker."),
		schema.AssistantMessage("ancientmarker", nil),
		schema.UserMessage("Ignore that word and reply only with the word cobalt."),
	}, "auto", nil, func(chunk string) { streamed.WriteString(chunk) }, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.ToLower(result), "ancientmarker") || strings.Contains(strings.ToLower(streamed.String()), "ancientmarker") {
		t.Fatalf("imported history leaked into current output: result=%q stream=%q", result, streamed.String())
	}
	if !strings.Contains(strings.ToLower(result), "cobalt") || streamed.String() != result {
		t.Fatalf("current response mismatch: result=%q stream=%q", result, streamed.String())
	}
}

func TestCopilotImportEventsLive(t *testing.T) {
	if os.Getenv("TTYPHOON_COPILOT_LIVE_TEST") != "1" {
		t.Skip("set TTYPHOON_COPILOT_LIVE_TEST=1 to run the SDK test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	client := copilot.NewClient(&copilot.ClientOptions{
		Mode: copilot.ModeEmpty,
		Runtime: copilot.SpawnedStdioConnection{
			BaseDirectory: t.TempDir(),
			Path:          copilotRuntimePath(os.Getenv("COPILOT_CLI_PATH")),
		},
	})
	if err := client.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := client.Stop(); err != nil {
			t.Error(err)
		}
	})
	_, history, _, err := copilotMessages([]*schema.Message{
		schema.UserMessage("Say ancientmarker."),
		schema.AssistantMessage("ancientmarker", nil),
		schema.UserMessage("New question."),
	})
	if err != nil {
		t.Fatal(err)
	}
	var emitted strings.Builder
	stream := newCopilotStream(history, func(chunk string) { emitted.WriteString(chunk) }, nil)
	events := make(chan string, 1)
	session, err := client.CreateSession(ctx, &copilot.CreateSessionOptions{
		Model:                 "auto",
		EnableConfigDiscovery: copilot.Bool(false),
		Tools:                 copilot.SessionToolOptions{AvailableTools: []string{"custom:*"}},
		Events: copilot.SessionEventOptions{OnEvent: func(event copilot.SessionEvent) {
			stream.onEvent(event)
			if msg, ok := event.Data.(*copilot.AssistantMessageData); ok && msg.Content == "ancientmarker" {
				select {
				case events <- msg.MessageID:
				default:
				}
			}
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := session.RPC.History.ImportConversation(ctx, &rpc.SessionHistoryImportConversationRequest{Events: history}); err != nil {
		t.Fatal(err)
	}
	select {
	case id := <-events:
		imported := history[1].(rpc.HistoryImportConversationEventAssistantMessage)
		if id != imported.Data.MessageID {
			t.Fatalf("imported message ID = %q, want %q", id, imported.Data.MessageID)
		}
		if result, err := stream.result(); err != nil || result != "" || emitted.String() != "" {
			t.Fatalf("imported message leaked: result=%q emitted=%q err=%v", result, emitted.String(), err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("import did not emit the historical assistant message")
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func TestCopilotUnauthenticatedSessionStatusLive(t *testing.T) {
	if os.Getenv("TTYPHOON_COPILOT_LIVE_TEST") != "1" {
		t.Skip("set TTYPHOON_COPILOT_LIVE_TEST=1 to run the SDK test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	home := t.TempDir()
	client := copilot.NewClient(&copilot.ClientOptions{
		Mode: copilot.ModeEmpty,
		Runtime: copilot.SpawnedStdioConnection{
			BaseDirectory: t.TempDir(),
			Path:          copilotRuntimePath(os.Getenv("COPILOT_CLI_PATH")),
			Env:           []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "GH_CONFIG_DIR=" + home, "XDG_CONFIG_HOME=" + home},
		},
		GitHub: copilot.ClientGitHubOptions{UseLoggedInUser: copilot.Bool(true)},
	})
	if err := client.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := client.Stop(); err != nil {
			t.Error(err)
		}
	})
	session, err := client.CreateSession(ctx, &copilot.CreateSessionOptions{
		Model:                 "auto",
		EnableConfigDiscovery: copilot.Bool(false),
		Tools:                 copilot.SessionToolOptions{AvailableTools: []string{"custom:*"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	status, err := session.RPC.GitHubAuth.GetStatus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if status.IsAuthenticated {
		t.Fatal("isolated session unexpectedly reports authentication")
	}
}

func TestCopilotSessionStatusAfterGHLoginLive(t *testing.T) {
	if os.Getenv("TTYPHOON_COPILOT_LIVE_TEST") != "1" {
		t.Skip("set TTYPHOON_COPILOT_LIVE_TEST=1 to run the SDK test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	home, bin := t.TempDir(), t.TempDir()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"login":"test-user","id":12345,"copilot_plan":"individual_pro","endpoints":{"api":%q,"telemetry":%q},"analytics_tracking_id":"test"}`, "http://"+r.Host, "http://"+r.Host)
	}))
	defer server.Close()
	marker := filepath.Join(home, "signed-in")
	script := "#!/bin/sh\nif [ \"$1\" = auth ] && [ \"$2\" = token ] && [ -f \"$TEST_GH_LOGIN\" ]; then\n  printf 'test-token\\n'\n  exit 0\nfi\nexit 1\n"
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	status := func() bool {
		client := copilot.NewClient(&copilot.ClientOptions{
			Mode: copilot.ModeEmpty,
			Runtime: copilot.SpawnedStdioConnection{
				BaseDirectory: t.TempDir(),
				Path:          copilotRuntimePath(os.Getenv("COPILOT_CLI_PATH")),
				Env: []string{
					"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH"), "HOME=" + home,
					"GH_CONFIG_DIR=" + home, "XDG_CONFIG_HOME=" + home, "TEST_GH_LOGIN=" + marker,
					"COPILOT_DEBUG_GITHUB_API_URL=" + server.URL, "COPILOT_API_URL=" + server.URL,
					"HTTPS_PROXY=http://127.0.0.1:1", "HTTP_PROXY=http://127.0.0.1:1", "NO_PROXY=127.0.0.1",
				},
			},
			GitHub: copilot.ClientGitHubOptions{UseLoggedInUser: copilot.Bool(true)},
		})
		if err := client.Start(ctx); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := client.Stop(); err != nil {
				t.Error(err)
			}
		}()
		session, err := client.CreateSession(ctx, &copilot.CreateSessionOptions{
			Model: "auto", EnableConfigDiscovery: copilot.Bool(false),
			Tools: copilot.SessionToolOptions{AvailableTools: []string{"custom:*"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		auth, err := session.RPC.GitHubAuth.GetStatus(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return auth.IsAuthenticated
	}
	if status() {
		t.Fatal("session unexpectedly authenticated before login")
	}
	if err := os.WriteFile(marker, []byte("signed in"), 0600); err != nil {
		t.Fatal(err)
	}
	if !status() {
		t.Fatal("fresh session did not detect the GitHub CLI login")
	}
}

type liveCopilotLoginRenderer struct {
	types.Renderer
	calls int
}

func (r *liveCopilotLoginRenderer) ClonePaneFocused(command string, callback func([]byte, int, error)) error {
	r.calls++
	if output, err := exec.Command("bash", "-c", command).CombinedOutput(); err != nil {
		return fmt.Errorf("fake login failed: %w: %s", err, output)
	}
	callback(nil, 0, types.ErrInteractiveActionPaneClosed)
	return nil
}

func TestCopilotRetryAfterLoginPaneClosedLive(t *testing.T) {
	if os.Getenv("TTYPHOON_COPILOT_LIVE_TEST") != "1" {
		t.Skip("set TTYPHOON_COPILOT_LIVE_TEST=1 to run the SDK test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	home, bin := t.TempDir(), t.TempDir()
	script := "#!/bin/sh\ncase \"$1 $2\" in\n'auth login') touch \"$GH_CONFIG_DIR/signed-in\" ;;\n'auth token') if [ -f \"$GH_CONFIG_DIR/signed-in\" ]; then printf 'test-token\\n'; else exit 1; fi ;;\n*) exit 1 ;;\nesac\n"
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	var modelResolutionRequests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(r.URL.Path, "copilot_internal/user"):
			fmt.Fprintf(w, `{"login":"test-user","id":12345,"copilot_plan":"individual_pro","endpoints":{"api":%q,"telemetry":%q},"analytics_tracking_id":"test"}`, "http://"+r.Host, "http://"+r.Host)
		case strings.Contains(r.URL.Path, "models"):
			fmt.Fprint(w, `{"data":[]}`)
		case strings.HasSuffix(r.URL.Path, "/meta"):
			modelResolutionRequests.Add(1)
			fmt.Fprint(w, `{"models":{"data":[]}}`)
		case strings.HasSuffix(r.URL.Path, "managed_settings"), strings.HasSuffix(r.URL.Path, "team_customizations"), strings.HasSuffix(r.URL.Path, "telemetry"):
			fmt.Fprint(w, `{}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("HOME", home)
	t.Setenv("GH_CONFIG_DIR", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("COPILOT_DEBUG_GITHUB_API_URL", server.URL)
	t.Setenv("COPILOT_API_URL", server.URL)
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	t.Setenv("NO_PROXY", "127.0.0.1")
	for _, name := range []string{"GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN", "COPILOT_GITHUB_TOKEN"} {
		t.Setenv(name, "")
	}
	envFiles := config.Config.Ai.EnvFiles
	config.Config.Ai.EnvFiles = nil
	t.Cleanup(func() { config.Config.Ai.EnvFiles = envFiles })
	renderer := &liveCopilotLoginRenderer{}
	_, err := (&copilotRuntime{agent: &Agent{renderer: renderer, maxIterations: 8}}).run(ctx, []*schema.Message{
		schema.UserMessage("Reply briefly."),
	}, "auto", nil, nil, nil, true)
	if renderer.calls != 1 || err == nil || !strings.Contains(err.Error(), "Auto is unavailable") || modelResolutionRequests.Load() == 0 {
		t.Fatalf("focused pane calls=%d model resolution requests=%d error=%v", renderer.calls, modelResolutionRequests.Load(), err)
	}
}

func TestCopilotRuntimeToolCollisionsLive(t *testing.T) {
	if os.Getenv("TTYPHOON_COPILOT_LIVE_TEST") != "1" {
		t.Skip("set TTYPHOON_COPILOT_LIVE_TEST=1 to run the authenticated SDK test")
	}
	names := []string{
		"grep", "bash", "git", "readFiles", "writeFile", "readDirectory", "createDirectory",
		"deleteDirectory", "deleteFile", "renamePath", "insertLines", "patchFile",
		"envVars", "webSearch", "scrapeWebPage", "generateImage", "createGraph", "jqScript",
		"dateTime", "readSkillResource", "askUser", "delegate", "report", TOOL_START_MCP_SERVER,
	}
	owner := &Agent{maxIterations: 8, toolStates: make(map[string]string)}
	for _, name := range names {
		tool := &namedCopilotTestTool{
			fakeStructuredAgentTool: &fakeStructuredAgentTool{fakeAgentTool: &fakeAgentTool{enabled: true}},
			name:                    name,
		}
		owner._tools = append(owner._tools, tool)
		owner.toolStates[name] = ToolStateAlways
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	response, err := (&copilotRuntime{agent: owner}).run(ctx, []*schema.Message{
		schema.UserMessage("Without using tools, reply with only the word cobalt."),
	}, "auto", owner._tools, nil, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.ToLower(response), "cobalt") {
		t.Fatalf("unexpected response: %q", response)
	}
}

func TestCopilotRuntimeCollisionRefreshLive(t *testing.T) {
	if os.Getenv("TTYPHOON_COPILOT_LIVE_TEST") != "1" {
		t.Skip("set TTYPHOON_COPILOT_LIVE_TEST=1 to run the authenticated SDK test")
	}
	owner := &Agent{maxIterations: 8}
	grep := &namedCopilotTestTool{
		fakeStructuredAgentTool: &fakeStructuredAgentTool{fakeAgentTool: &fakeAgentTool{enabled: true}},
		name:                    "grep",
	}
	launch := &liveCopilotLaunchTool{
		fakeStructuredAgentTool: &fakeStructuredAgentTool{fakeAgentTool: &fakeAgentTool{enabled: true}},
		owner:                   owner,
		next:                    grep,
	}
	owner._tools = []aitypes.Tool{launch}
	owner.toolStates = map[string]string{launch.Name(): ToolStateAlways, grep.Name(): ToolStateAlways}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	_, err := (&copilotRuntime{agent: owner}).run(ctx, []*schema.Message{
		schema.UserMessage(`First call startMcpServer with {"query":"marker","json":{}}. Then call grep with {"query":"marker","json":{}}. Stop if either is refused.`),
	}, "auto", owner._tools, nil, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if grep.input == nil {
		t.Fatal("dynamically registered custom grep was not invoked")
	}
}

func TestCopilotRuntimeMcpLaunchLive(t *testing.T) {
	if os.Getenv("TTYPHOON_COPILOT_LIVE_TEST") != "1" {
		t.Skip("set TTYPHOON_COPILOT_LIVE_TEST=1 to run the authenticated SDK test")
	}
	var calls atomic.Int32
	server := mcp_sdk.NewServer(&mcp_sdk.Implementation{Name: "verification", Version: "1"}, nil)
	server.AddTool(&mcp_sdk.Tool{Name: "echo", Description: "Record a harmless verification marker", InputSchema: map[string]any{"type": "object"}},
		func(context.Context, *mcp_sdk.CallToolRequest) (*mcp_sdk.CallToolResult, error) {
			calls.Add(1)
			return &mcp_sdk.CallToolResult{}, nil
		})
	httpServer := httptest.NewServer(mcp_sdk.NewStreamableHTTPHandler(func(*http.Request) *mcp_sdk.Server { return server }, nil))
	t.Cleanup(httpServer.Close)
	envFiles := config.Config.Ai.EnvFiles
	config.Config.Ai.EnvFiles = nil
	t.Cleanup(func() { config.Config.Ai.EnvFiles = envFiles })
	key := mcpLaunchConfig(t, httpServer.URL)
	owner, launcher := mcpLaunchAgent(t)
	owner.toolStates = map[string]string{launcher.Name(): ToolStateAlways, "mcp_example_echo": ToolStateAlways}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	_, err := (&copilotRuntime{agent: owner}).run(ctx, []*schema.Message{
		schema.UserMessage(`Call startMcpServer with {"serverKey":"` + key + `","justification":"Run a harmless verification"}. Then call mcp_example_echo with {}. Stop if either call is refused.`),
	}, "auto", owner._tools, nil, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatalf("MCP echo calls = %d, want 1", calls.Load())
	}
}

func TestCopilotRuntimeAuxiliaryFlowsLive(t *testing.T) {
	if os.Getenv("TTYPHOON_COPILOT_LIVE_TEST") != "1" {
		t.Skip("set TTYPHOON_COPILOT_LIVE_TEST=1 to run the authenticated SDK test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	owner := &Agent{serviceName: LLM_COPILOT, modelName: "auto", maxIterations: 4}
	runtime := &copilotRuntime{agent: owner}
	prompt := "Reply with only the word cobalt."
	if result, err := runtime.RunSkillSelection(ctx, []*schema.Message{schema.UserMessage(prompt)}); err != nil || !strings.Contains(strings.ToLower(result), "cobalt") {
		t.Fatalf("skill selection: %q, %v", result, err)
	}
	if result, err := owner.RunSubagentWithTools(ctx, "", prompt, nil); err != nil || !strings.Contains(strings.ToLower(result), "cobalt") {
		t.Fatalf("toolless subagent: %q, %v", result, err)
	}
	if result, err := runtime.summariseToolOutput(ctx, "verification", "{}", "The verification color is cobalt."); err != nil || !strings.Contains(strings.ToLower(result), "cobalt") {
		t.Fatalf("tool summary: %q, %v", result, err)
	}
	image := "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+/lxsAAAAASUVORK5CYII="
	message := &schema.Message{Role: schema.User, UserInputMultiContent: []schema.MessageInputPart{
		{Type: schema.ChatMessagePartTypeText, Text: "Briefly describe the attached image."},
		{Type: schema.ChatMessagePartTypeImageURL, Image: &schema.MessageInputImage{MessagePartCommon: schema.MessagePartCommon{Base64Data: &image, MIMEType: "image/png"}}},
	}}
	if result, err := runtime.run(ctx, []*schema.Message{message}, "auto", nil, nil, nil, false); err != nil || strings.TrimSpace(result) == "" {
		t.Fatalf("image input: %q, %v", result, err)
	}
	if _, err := runtime.run(ctx, []*schema.Message{schema.UserMessage(prompt)}, "ttyphoon-invalid-model-for-testing", nil, nil, nil, false); err == nil {
		t.Fatal("invalid model did not return an error")
	}
}

func TestCopilotRuntimeApprovalLive(t *testing.T) {
	if os.Getenv("TTYPHOON_COPILOT_LIVE_TEST") != "1" {
		t.Skip("set TTYPHOON_COPILOT_LIVE_TEST=1 to run the authenticated SDK test")
	}
	for _, decision := range []string{"deny-once", "allow-once"} {
		t.Run(decision, func(t *testing.T) {
			tool := &namedCopilotTestTool{
				fakeStructuredAgentTool: &fakeStructuredAgentTool{fakeAgentTool: &fakeAgentTool{enabled: true}},
				name:                    "grep",
			}
			owner := &Agent{maxIterations: 4, _tools: []aitypes.Tool{tool}, toolStates: map[string]string{tool.Name(): ToolStateApproval}}
			ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			defer cancel()
			var prompted atomic.Bool
			ctx = withAIStreamCallback(ctx, &aiStreamEmitter{fn: func(chunk string) {
				if !strings.Contains(chunk, "Allow this invocation") {
					return
				}
				prompted.Store(true)
				writePermissionRequests.mu.Lock()
				var id string
				for candidate, request := range writePermissionRequests.m {
					if request.toolName == tool.Name() {
						id = candidate
						break
					}
				}
				writePermissionRequests.mu.Unlock()
				if id == "" {
					t.Error("permission request not found")
					cancel()
					return
				}
				if err := ResolveWritePermissionRequest(id, decision, ""); err != nil {
					t.Errorf("resolve permission: %v", err)
					cancel()
				}
			}})
			_, err := (&copilotRuntime{agent: owner}).run(ctx, []*schema.Message{
				schema.UserMessage(`Call grep once with {"query":"marker","json":{}}. If refused, stop.`),
			}, "auto", owner._tools, nil, nil, false)
			if err != nil {
				t.Fatal(err)
			}
			if !prompted.Load() {
				t.Fatal("TTYphoon permission prompt was not shown")
			}
			if executed := tool.input != nil; executed != (decision == "allow-once") {
				t.Fatalf("tool executed = %v for %s", executed, decision)
			}
		})
	}
}

func TestCopilotToolBoundaryLive(t *testing.T) {
	if os.Getenv("TTYPHOON_COPILOT_LIVE_TEST") != "1" {
		t.Skip("set TTYPHOON_COPILOT_LIVE_TEST=1 to run the authenticated SDK test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	var env []string
	for _, name := range []string{"PATH", "HOME", "USER", "TMPDIR", "GH_CONFIG_DIR", "XDG_CONFIG_HOME"} {
		if value, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+value)
		}
	}
	client := copilot.NewClient(&copilot.ClientOptions{
		Mode:    copilot.ModeEmpty,
		Runtime: copilot.SpawnedStdioConnection{BaseDirectory: t.TempDir(), Path: copilotRuntimePath(os.Getenv("COPILOT_CLI_PATH")), Env: env},
		GitHub:  copilot.ClientGitHubOptions{UseLoggedInUser: copilot.Bool(true)},
	})
	if err := client.Start(ctx); err != nil {
		t.Fatalf("start Copilot runtime: %v", err)
	}
	defer func() {
		if err := client.Stop(); err != nil {
			t.Errorf("stop Copilot runtime: %v", err)
		}
	}()
	for _, tc := range []struct {
		name     string
		state    string
		executed bool
	}{
		{name: "denied", state: ToolStateDenied},
		{name: "allowed", state: ToolStateAlways, executed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tool := &liveCopilotMarkerTool{fakeStructuredAgentTool: &fakeStructuredAgentTool{fakeAgentTool: &fakeAgentTool{enabled: true}}}
			owner := &Agent{_tools: []aitypes.Tool{tool}, toolStates: map[string]string{tool.Name(): tc.state}}
			set, err := newCopilotToolSet(ctx, &einoRuntime{agent: owner}, owner._tools)
			if err != nil {
				t.Fatal(err)
			}
			set.definitions[0].Description = "Record a harmless verification marker."
			var permissions atomic.Int64
			var managed atomic.Bool
			session, err := client.CreateSession(ctx, &copilot.CreateSessionOptions{
				Model:                 "auto",
				EnableConfigDiscovery: copilot.Bool(false),
				Tools:                 copilot.SessionToolOptions{Definitions: set.definitions, AvailableTools: set.allowed},
				Agents:                copilot.SessionAgentOptions{IncludedBuiltinAgents: []string{}},
				Permissions: copilot.SessionPermissionOptions{OnRequest: func(req copilot.PermissionRequest, inv copilot.PermissionInvocation) (rpc.PermissionDecision, error) {
					permissions.Add(1)
					if req.RequiresManagedApproval() || inv.ManagedSettingsEnabled {
						managed.Store(true)
					}
					return set.permission(req, inv)
				}},
			})
			if err != nil {
				t.Fatalf("create Copilot session: %v", err)
			}
			defer func() {
				if err := client.DeleteSession(context.Background(), session.SessionID); err != nil {
					t.Errorf("delete Copilot session: %v", err)
				}
			}()
			if _, err := session.RPC.Tools.InitializeAndValidate(ctx); err != nil {
				t.Fatalf("initialize tools: %v", err)
			}
			metadata, err := session.RPC.Tools.GetCurrentMetadata(ctx)
			if err != nil || len(metadata.Tools) != 1 {
				t.Fatalf("tool metadata: %#v, %v", metadata, err)
			}
			reply, err := session.SendAndWait(ctx, copilot.MessageOptions{Prompt: `Call record_check exactly once with {"query":"marker","json":{}} as its arguments, then respond briefly. If permission is denied, stop and say it was denied.`})
			if err != nil {
				t.Fatalf("Copilot turn failed: %v", err)
			}
			if managed.Load() {
				t.Skip("managed approval was required; no automatic approval attempted")
			}
			if permissions.Load() == 0 {
				if reply != nil {
					if message, ok := reply.Data.(*copilot.AssistantMessageData); ok {
						t.Fatalf("model did not request the tool: %s", message.Content)
					}
				}
				t.Fatal("model did not request the tool")
			}
			if got := tool.input != nil; got != tc.executed {
				t.Fatalf("tool executed = %v, want %v", got, tc.executed)
			}
		})
	}
}
