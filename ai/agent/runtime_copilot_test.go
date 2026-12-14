package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"
	"github.com/lmorg/ttyphoon/ai/agent/sessiondb"
	"github.com/lmorg/ttyphoon/config"
	"github.com/lmorg/ttyphoon/types"
	"github.com/lmorg/ttyphoon/utils/envvars"
	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/copilot-sdk/go/v2/rpc"
)

type copilotTestPane struct {
	command  string
	callback func([]byte, int, error)
	err      error
}

func (p *copilotTestPane) ClonePaneFocused(command string, callback func([]byte, int, error)) error {
	p.command, p.callback = command, callback
	return p.err
}

func TestCopilotRunWithLogin(t *testing.T) {
	for _, tc := range []struct {
		name        string
		interactive bool
		firstErr    error
		loginErr    error
		wantRuns    int
		wantLogins  int
	}{
		{name: "login and retry", interactive: true, firstErr: errCopilotUnauthenticated, wantRuns: 2, wantLogins: 1},
		{name: "login fails", interactive: true, firstErr: errCopilotUnauthenticated, loginErr: errors.New("login failed"), wantRuns: 1, wantLogins: 1},
		{name: "pane closed", interactive: true, firstErr: errCopilotUnauthenticated, loginErr: types.ErrInteractiveActionPaneClosed, wantRuns: 2, wantLogins: 1},
		{name: "noninteractive", firstErr: errCopilotUnauthenticated, wantRuns: 1},
		{name: "cleanup failure", interactive: true, firstErr: errors.Join(errCopilotUnauthenticated, errors.New("cleanup failed")), wantRuns: 1},
		{name: "other failure", interactive: true, firstErr: errors.New("other error"), wantRuns: 1},
		{name: "already authenticated", interactive: true, wantRuns: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runs, logins := 0, 0
			result, err := runCopilotWithLogin(context.Background(), tc.interactive, func() (string, error) {
				runs++
				if runs == 1 && tc.firstErr != nil {
					return "", tc.firstErr
				}
				return "response", nil
			}, func(context.Context) error {
				logins++
				return tc.loginErr
			})
			if runs != tc.wantRuns || logins != tc.wantLogins {
				t.Fatalf("runs=%d logins=%d", runs, logins)
			}
			if tc.loginErr != nil && tc.wantRuns == 1 && !errors.Is(err, tc.loginErr) ||
				tc.firstErr != nil && tc.wantLogins == 0 && !errors.Is(err, tc.firstErr) ||
				(tc.firstErr == nil || tc.wantRuns == 2) && (err != nil || result != "response") {
				t.Fatalf("result=%q error=%v", result, err)
			}
		})
	}
}

func TestCopilotClosedLoginPaneReportsFailedRetry(t *testing.T) {
	runs := 0
	_, err := runCopilotWithLogin(context.Background(), true, func() (string, error) {
		runs++
		return "", errCopilotUnauthenticated
	}, func(context.Context) error {
		return fmt.Errorf("sign-in pane: %w", types.ErrInteractiveActionPaneClosed)
	})
	if runs != 2 || !errors.Is(err, types.ErrInteractiveActionPaneClosed) || !errors.Is(err, errCopilotUnauthenticated) {
		t.Fatalf("runs=%d error=%v", runs, err)
	}
}

func TestCopilotLoginPane(t *testing.T) {
	dir := t.TempDir()
	gh := filepath.Join(dir, "gh")
	if err := os.WriteFile(gh, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	environment, err := envvars.Resolve(nil, map[string]string{"PATH": dir})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name     string
		exitCode int
		paneErr  error
		cancel   bool
		wantErr  string
	}{
		{name: "success"},
		{name: "failed", exitCode: 1, wantErr: "exit code 1"},
		{name: "closed", paneErr: types.ErrInteractiveActionPaneClosed, wantErr: "pane closed"},
		{name: "cancelled", cancel: true, wantErr: "context canceled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			pane := &copilotTestPane{}
			done := make(chan error, 1)
			opened := make(chan struct{})
			cloner := &copilotTestSignalPane{pane: pane, opened: opened}
			go func() { done <- copilotLogin(ctx, cloner, environment) }()
			<-opened
			if !strings.HasSuffix(pane.command, "' auth login") || !strings.Contains(pane.command, copilotShellQuote(gh)) {
				t.Fatalf("unexpected command: %s", pane.command)
			}
			select {
			case err := <-done:
				t.Fatalf("login returned before pane completion: %v", err)
			default:
			}
			if tc.cancel {
				cancel()
			} else {
				pane.callback(nil, tc.exitCode, tc.paneErr)
			}
			err := <-done
			if tc.wantErr == "" && err != nil || tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("login error = %v, want %q", err, tc.wantErr)
			}
			if tc.cancel {
				pane.callback(nil, 0, nil)
			}
		})
	}
	if err := copilotLogin(context.Background(), &copilotTestPane{err: errors.New("open failed")}, environment); err == nil || !strings.Contains(err.Error(), "open failed") {
		t.Fatalf("pane creation error = %v", err)
	}
	if err := copilotLogin(context.Background(), nil, environment); err == nil || !strings.Contains(err.Error(), "pane is unavailable") {
		t.Fatalf("missing pane error = %v", err)
	}
}

type copilotTestSignalPane struct {
	pane   *copilotTestPane
	opened chan struct{}
}

func (p *copilotTestSignalPane) ClonePaneFocused(command string, callback func([]byte, int, error)) error {
	err := p.pane.ClonePaneFocused(command, callback)
	close(p.opened)
	return err
}

func TestCopilotLoginCommandUsesServiceEnvironment(t *testing.T) {
	dir := t.TempDir()
	output := filepath.Join(dir, "output")
	gh := filepath.Join(dir, "gh' test")
	script := "#!/bin/sh\nprintf '%s\\n' \"$1 $2\" \"$HOME\" \"$GH_CONFIG_DIR\" \"${GH_TOKEN-unset}\" > \"$TEST_OUTPUT\"\n"
	if err := os.WriteFile(gh, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	environment, err := envvars.Resolve(nil, map[string]string{
		"PATH": dir, "HOME": "home' with spaces", "GH_CONFIG_DIR": "config' with spaces",
	})
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", "-c", copilotLoginCommand(gh, environment))
	cmd.Env = append(os.Environ(), "TEST_OUTPUT="+output, "GH_TOKEN=secret")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("login command: %v: %s", err, output)
	}
	got, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "auth login\nhome' with spaces\nconfig' with spaces\nunset\n" {
		t.Fatalf("login environment = %q", got)
	}
}

func TestCopilotLoginMissingGH(t *testing.T) {
	environment, err := envvars.Resolve(nil, map[string]string{"PATH": t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if err := copilotLogin(context.Background(), &copilotTestPane{}, environment); err == nil || !strings.Contains(err.Error(), "gh") {
		t.Fatalf("missing gh error = %v", err)
	}
}

func TestCopilotRuntimeSelectedForConfiguredService(t *testing.T) {
	services := config.Config.Ai.Services()
	const key = "test-copilot-runtime"
	previous, existed := services[key]
	services[key] = &config.AIServiceT{Label: key, Provider: LLM_COPILOT}
	t.Cleanup(func() {
		if existed {
			services[key] = previous
		} else {
			delete(services, key)
		}
	})
	if runtime := newPreferredRuntime(&Agent{serviceName: key}); runtime == nil {
		t.Fatal("configured Copilot runtime is nil")
	} else if _, ok := runtime.(*copilotRuntime); !ok {
		t.Fatalf("configured Copilot runtime = %T", runtime)
	}
}

func TestCopilotRuntimeReportsMissingExternalExecutable(t *testing.T) {
	oldFiles := config.Config.Ai.EnvFiles
	config.Config.Ai.EnvFiles = nil
	t.Cleanup(func() { config.Config.Ai.EnvFiles = oldFiles })
	t.Setenv("PATH", t.TempDir())
	for _, tc := range []struct {
		name     string
		override string
		want     string
	}{
		{name: "default", want: "copilot"},
		{name: "override", override: filepath.Join(t.TempDir(), "missing-copilot"), want: "missing-copilot"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("COPILOT_CLI_PATH", tc.override)
			_, err := (&copilotRuntime{agent: &Agent{}}).run(context.Background(), []*schema.Message{schema.UserMessage("hello")}, "auto", nil, nil, nil, false)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("missing runtime error = %v, want %q", err, tc.want)
			}
			if tc.override != "" && !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("missing override error does not wrap os.ErrNotExist: %v", err)
			}
		})
	}
}

func TestCopilotMessagesPreservesHistoryAndImages(t *testing.T) {
	image := "aGVsbG8="
	current := &schema.Message{Role: schema.User, UserInputMultiContent: []schema.MessageInputPart{
		{Type: schema.ChatMessagePartTypeText, Text: "Describe this"},
		{Type: schema.ChatMessagePartTypeImageURL, Image: &schema.MessageInputImage{MessagePartCommon: schema.MessagePartCommon{Base64Data: &image, MIMEType: "image/png"}}},
	}}
	messages := buildEinoConversationMessages([]sessiondb.Entry{{Prompt: "Question", LLMResponse: "Answer"}}, []*schema.Message{schema.SystemMessage("System"), current})
	system, history, prompt, err := copilotMessages(messages)
	if err != nil {
		t.Fatal(err)
	}
	if system != "System" || len(history) != 2 || prompt.Prompt != "Describe this" || len(prompt.Attachments) != 1 {
		t.Fatalf("converted messages = %q, %#v, %#v", system, history, prompt)
	}
	user, ok := history[0].(rpc.HistoryImportConversationEventUserMessage)
	if !ok || user.Data.Content != "Question" {
		t.Fatalf("history user = %#v", history[0])
	}
	assistant, ok := history[1].(rpc.HistoryImportConversationEventAssistantMessage)
	if !ok || assistant.Data.Content != "Answer" || len(assistant.Data.ToolRequests) != 0 {
		t.Fatalf("history assistant = %#v", history[1])
	}
	blob, ok := prompt.Attachments[0].(rpc.AttachmentBlob)
	if !ok || blob.Data == nil || *blob.Data != image || blob.MIMEType != "image/png" {
		t.Fatalf("image = %#v", prompt.Attachments[0])
	}
}

func TestCopilotMessagesRejectsUnsupportedInput(t *testing.T) {
	for _, messages := range [][]*schema.Message{
		{schema.AssistantMessage("no user", nil)},
		{{Role: schema.User, UserInputMultiContent: []schema.MessageInputPart{{Type: schema.ChatMessagePartTypeImageURL}}}},
		{schema.ToolMessage("result", "tool"), schema.UserMessage("question")},
	} {
		if _, _, _, err := copilotMessages(messages); err == nil {
			t.Fatalf("accepted unsupported messages: %#v", messages)
		}
	}
}

func TestCopilotStreamIgnoresImportedAssistantMessages(t *testing.T) {
	history := []rpc.HistoryImportConversationEvent{
		rpc.HistoryImportConversationEventAssistantMessage{Data: rpc.HistoryImportAssistantMessage{MessageID: "old"}},
	}
	var emitted, reasoning strings.Builder
	stream := newCopilotStream(history, func(s string) { emitted.WriteString(s) }, func(s string) { reasoning.WriteString(s) })
	agentID := "subagent"
	for _, event := range []copilot.SessionEvent{
		{Data: &copilot.AssistantMessageDeltaData{MessageID: "new", DeltaContent: "new "}},
		{Data: &copilot.AssistantMessageData{MessageID: "old", Content: "old"}},
		{Data: &copilot.AssistantMessageDeltaData{MessageID: "old", DeltaContent: "old delta"}},
		{AgentID: &agentID, Data: &copilot.AssistantMessageData{MessageID: "child", Content: "child"}},
		{Data: &copilot.AssistantReasoningDeltaData{DeltaContent: "thinking"}},
		{Data: &copilot.AssistantMessageDeltaData{MessageID: "new", DeltaContent: "answer"}},
		{Data: &copilot.AssistantMessageData{MessageID: "new", Content: "new answer"}},
		{Data: &copilot.AssistantMessageData{MessageID: "next", Content: " fallback"}},
	} {
		stream.onEvent(event)
	}
	result, err := stream.result()
	if err != nil || result != "new answer fallback" || emitted.String() != result || reasoning.String() != "thinking" {
		t.Fatalf("result=%q emitted=%q reasoning=%q err=%v", result, emitted.String(), reasoning.String(), err)
	}
}

func TestCopilotToolBudgetStopsNonInteractiveRun(t *testing.T) {
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	budget := newCopilotToolBudget(1, 1, false, cancel)
	if err := budget.beforeCall(ctx, "one"); err != nil {
		t.Fatal(err)
	}
	if err := budget.beforeCall(ctx, "two"); err == nil || !strings.Contains(err.Error(), "max tool calls") {
		t.Fatalf("limit error = %v", err)
	}
	if context.Cause(ctx) == nil {
		t.Fatal("limit did not cancel the run")
	}
}

func TestCopilotToolBudgetInteractiveContinuation(t *testing.T) {
	for _, choice := range []string{"continue", "finish up", ""} {
		t.Run(choice, func(t *testing.T) {
			ctx, cancel := context.WithCancelCause(context.Background())
			defer cancel(nil)
			ctx = withAIStreamCallback(ctx, &aiStreamEmitter{fn: func(chunk string) {
				if id := userQuestionRequestIDFromMarkdown(chunk); id != "" {
					if err := ResolveUserQuestionRequest(id, choice); err != nil {
						t.Errorf("resolve question: %v", err)
					}
				}
			}})
			budget := newCopilotToolBudget(1, 1, true, cancel)
			if err := budget.beforeCall(ctx, "one"); err != nil {
				t.Fatal(err)
			}
			err := budget.beforeCall(ctx, "two")
			switch choice {
			case "continue":
				if err != nil || ctx.Err() != nil {
					t.Fatalf("continue: %v, context: %v", err, context.Cause(ctx))
				}
			case "finish up":
				if !errors.Is(err, errCopilotFinish) || !errors.Is(context.Cause(ctx), errCopilotFinish) {
					t.Fatalf("finish: %v, context: %v", err, context.Cause(ctx))
				}
			default:
				if err == nil || context.Cause(ctx) == nil {
					t.Fatalf("cancelled question: %v, context: %v", err, context.Cause(ctx))
				}
			}
		})
	}
}

func TestCopilotRedactedErrorPreservesCancellation(t *testing.T) {
	err := &copilotRedactedError{err: context.Canceled, message: "[REDACTED]"}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation lost: %v", err)
	}
}
