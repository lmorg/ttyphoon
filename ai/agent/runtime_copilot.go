package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/cloudwego/eino/schema"
	"github.com/google/uuid"
	"github.com/lmorg/ttyphoon/ai/agent/aitypes"
	"github.com/lmorg/ttyphoon/ai/agent/sessiondb"
	"github.com/lmorg/ttyphoon/app"
	"github.com/lmorg/ttyphoon/config"
	"github.com/lmorg/ttyphoon/types"
	"github.com/lmorg/ttyphoon/utils/envvars"
	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/copilot-sdk/go/v2/rpc"
)

type copilotRuntime struct {
	agent *Agent
}

var errCopilotFinish = errors.New("Copilot continuation stopped by user")
var errCopilotUnauthenticated = errors.New("Copilot is not signed in; sign in using GitHub CLI or configure supported credentials")

type copilotRedactedError struct {
	err     error
	message string
}

func (e *copilotRedactedError) Error() string { return e.message }
func (e *copilotRedactedError) Unwrap() error { return e.err }

func (r *copilotRuntime) toolAgent() *Agent { return r.agent }
func (r *copilotRuntime) Reset()            {}

type copilotStream struct {
	mu        sync.Mutex
	imported  map[string]bool
	deltas    map[string]bool
	text      strings.Builder
	err       error
	emit      func(string)
	reasoning func(string)
}

func newCopilotStream(history []rpc.HistoryImportConversationEvent, emit, reasoning func(string)) *copilotStream {
	stream := &copilotStream{
		imported:  make(map[string]bool),
		deltas:    make(map[string]bool),
		emit:      emit,
		reasoning: reasoning,
	}
	// Imported history is also delivered to the event handler, possibly after
	// the import RPC returns, so identify it by message ID rather than timing.
	for _, event := range history {
		if message, ok := event.(rpc.HistoryImportConversationEventAssistantMessage); ok {
			stream.imported[message.Data.MessageID] = true
		}
	}
	return stream
}

func (s *copilotStream) onEvent(event copilot.SessionEvent) {
	if event.AgentID != nil && *event.AgentID != "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch data := event.Data.(type) {
	case *copilot.AssistantMessageDeltaData:
		if s.imported[data.MessageID] {
			return
		}
		s.deltas[data.MessageID] = true
		s.text.WriteString(data.DeltaContent)
		if s.emit != nil {
			s.emit(data.DeltaContent)
		}
	case *copilot.AssistantMessageData:
		if !s.imported[data.MessageID] && !s.deltas[data.MessageID] && data.Content != "" {
			s.text.WriteString(data.Content)
			if s.emit != nil {
				s.emit(data.Content)
			}
		}
	case *copilot.AssistantReasoningDeltaData:
		if s.reasoning != nil {
			s.reasoning(data.DeltaContent)
		}
	case *copilot.SessionErrorData:
		s.err = fmt.Errorf("Copilot %s: %s", data.ErrorType, data.Message)
	}
}

func (s *copilotStream) result() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.text.String(), s.err
}

func (r *copilotRuntime) RunLLMWithStream(ctx context.Context, prompt string, emit func(string)) (string, error) {
	return r.RunLLMWithMessageStream(ctx, []*schema.Message{schema.UserMessage(prompt)}, emit)
}

func (r *copilotRuntime) RunLLMWithMessageStream(ctx context.Context, messages []*schema.Message, emit func(string)) (string, error) {
	r.agent.ResetToolPermissions()
	history, err := sessiondb.ActiveSessionEntries(r.agent.Workspace(), einoMaxHistoryTurns)
	if err != nil {
		return "", err
	}
	r.agent.toolMu.RLock()
	tools := append([]aitypes.Tool(nil), r.agent._tools...)
	r.agent.toolMu.RUnlock()
	emitter := &aiStreamEmitter{fn: emit, blocks: (&einoRuntime{agent: r.agent}).newStreamBlockWriter()}
	if emitter.blocks != nil {
		defer emitter.blocks.CloseAll()
	}
	defer emitter.flush()
	ctx = withAIStreamCallback(ctx, emitter)
	return r.run(ctx, buildEinoConversationMessages(history, messages), r.agent.ModelName(), tools, emitter.emitText, emitter.emitReasoning, true)
}

func (r *copilotRuntime) RunSkillSelection(ctx context.Context, messages []*schema.Message) (string, error) {
	return r.run(ctx, messages, r.agent.ModelName(), nil, nil, nil, false)
}

func (r *copilotRuntime) run(ctx context.Context, messages []*schema.Message, model string, tools []aitypes.Tool, emit, reasoning func(string), interactive bool) (response string, resultErr error) {
	environment, err := r.agent.ServiceEnvironment()
	if err != nil {
		return "", fmt.Errorf("resolve AI service environment: %w", err)
	}
	redact := environment.Redactor()
	defer func() {
		if resultErr != nil {
			resultErr = &copilotRedactedError{err: resultErr, message: redact(resultErr.Error())}
		}
	}()
	run := func() (string, error) {
		return r.runOnce(ctx, messages, model, tools, emit, reasoning, interactive, environment)
	}
	return runCopilotWithLogin(ctx, interactive, run, func(ctx context.Context) error {
		return copilotLogin(ctx, r.agent.Renderer(), environment)
	})
}

func runCopilotWithLogin(ctx context.Context, interactive bool, run func() (string, error), login func(context.Context) error) (string, error) {
	response, err := run()
	if !interactive || err != errCopilotUnauthenticated {
		return response, err
	}
	loginErr := login(ctx)
	if loginErr != nil && !errors.Is(loginErr, types.ErrInteractiveActionPaneClosed) {
		return "", loginErr
	}
	response, err = run()
	if err != nil && loginErr != nil {
		return response, errors.Join(loginErr, err)
	}
	return response, err
}

func (r *copilotRuntime) runOnce(ctx context.Context, messages []*schema.Message, model string, tools []aitypes.Tool, emit, reasoning func(string), interactive bool, environment *envvars.Environment) (response string, resultErr error) {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	system, history, prompt, err := copilotMessages(messages)
	if err != nil {
		return "", err
	}
	baseDir, err := os.MkdirTemp("", "ttyphoon-copilot-")
	if err != nil {
		return "", fmt.Errorf("create Copilot session directory: %w", err)
	}
	defer func() {
		if err := os.RemoveAll(baseDir); err != nil {
			resultErr = errors.Join(resultErr, fmt.Errorf("remove Copilot session directory: %w", err))
		}
	}()
	client := copilot.NewClient(&copilot.ClientOptions{
		Mode: copilot.ModeEmpty,
		Runtime: copilot.SpawnedStdioConnection{
			BaseDirectory: baseDir,
			Path:          copilotRuntimePath(environment.Value("COPILOT_CLI_PATH")),
			Env:           copilotEnvironment(environment),
		},
		GitHub: copilot.ClientGitHubOptions{UseLoggedInUser: copilot.Bool(true)},
	})
	if err := client.Start(ctx); err != nil {
		client.ForceStop()
		return "", fmt.Errorf("start Copilot runtime: %w", err)
	}
	defer func() {
		if err := client.Stop(); err != nil {
			client.ForceStop()
			resultErr = errors.Join(resultErr, fmt.Errorf("stop Copilot runtime: %w", err))
		}
	}()

	set, err := newCopilotToolSet(ctx, r, tools)
	if err != nil {
		return "", err
	}
	budget := newCopilotToolBudget(r.agent.MaxIterations(), config.Config.Ai.MaxContinuations, interactive, cancel)
	set.beforeCall = budget.beforeCall
	stream := newCopilotStream(history, emit, reasoning)
	session, err := client.CreateSession(ctx, &copilot.CreateSessionOptions{
		Model:                 model,
		ClientName:            app.Name(),
		EnableConfigDiscovery: copilot.Bool(false),
		SystemMessage:         &copilot.SystemMessageConfig{Mode: "append", Content: system},
		Tools:                 copilot.SessionToolOptions{Definitions: set.definitions, AvailableTools: []string{"custom:*"}},
		Agents:                copilot.SessionAgentOptions{IncludedBuiltinAgents: []string{}},
		Permissions:           copilot.SessionPermissionOptions{OnRequest: set.permission},
		Events:                copilot.SessionEventOptions{Streaming: copilot.Bool(true), OnEvent: stream.onEvent},
	})
	if err != nil {
		return "", fmt.Errorf("create Copilot session: %w", err)
	}
	defer func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := client.DeleteSession(cleanupCtx, session.SessionID); err != nil {
			resultErr = errors.Join(resultErr, fmt.Errorf("delete Copilot session: %w", err))
		}
	}()
	auth, err := session.RPC.GitHubAuth.GetStatus(ctx)
	if err != nil {
		return "", fmt.Errorf("check Copilot authentication: %w", err)
	}
	if !auth.IsAuthenticated {
		return "", errCopilotUnauthenticated
	}
	if err := verifyCopilotTools(ctx, session, set); err != nil {
		return "", err
	}
	var updateMu sync.Mutex
	var refresh func(context.Context, string) error
	refresh = func(callCtx context.Context, toolName string) error {
		if toolName != TOOL_START_MCP_SERVER {
			return nil
		}
		updateMu.Lock()
		defer updateMu.Unlock()
		r.agent.toolMu.RLock()
		current := append([]aitypes.Tool(nil), r.agent._tools...)
		r.agent.toolMu.RUnlock()
		next, err := newCopilotToolSet(ctx, r, current)
		if err != nil {
			return err
		}
		next.afterCall = refresh
		next.beforeCall = budget.beforeCall
		if err := session.SetTools(callCtx, next.definitions); err != nil {
			return fmt.Errorf("refresh Copilot tools: %w", err)
		}
		if err := verifyCopilotTools(callCtx, session, next); err != nil {
			return err
		}
		set.mu.Lock()
		set.names = next.names
		set.mu.Unlock()
		return nil
	}
	set.afterCall = refresh
	if len(history) > 0 {
		if _, err := session.RPC.History.ImportConversation(ctx, &rpc.SessionHistoryImportConversationRequest{Events: history}); err != nil {
			return "", fmt.Errorf("import Copilot conversation history: %w", err)
		}
	}
	_, err = session.SendAndWait(ctx, prompt)
	response, eventErr := stream.result()
	if errors.Is(context.Cause(ctx), errCopilotFinish) {
		return response, nil
	}
	if ctx.Err() != nil {
		return response, context.Cause(ctx)
	}
	if err != nil {
		return response, fmt.Errorf("Copilot request: %w", err)
	}
	if eventErr != nil {
		return response, eventErr
	}
	if strings.TrimSpace(response) == "" {
		return "", errors.New("Copilot returned an empty response")
	}
	return response, nil
}

type copilotPaneCloner interface {
	ClonePaneFocused(string, func([]byte, int, error)) error
}

func copilotLogin(ctx context.Context, renderer any, environment *envvars.Environment) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	gh, err := copilotFindGH(environment.Value("PATH"))
	if err != nil {
		return fmt.Errorf("Copilot is not signed in and GitHub CLI (gh) was not found on the service PATH: %w", err)
	}
	cloner, ok := renderer.(copilotPaneCloner)
	if !ok {
		return errors.New("Copilot is not signed in and an interactive terminal pane is unavailable; run gh auth login in a terminal")
	}
	command := copilotLoginCommand(gh, environment)
	type completion struct {
		exitCode int
		err      error
	}
	completed := make(chan completion, 1)
	if err := cloner.ClonePaneFocused(command, func(_ []byte, exitCode int, err error) {
		select {
		case completed <- completion{exitCode: exitCode, err: err}:
		default:
		}
	}); err != nil {
		return fmt.Errorf("open GitHub sign-in pane: %w", err)
	}
	emitAIStreamToolProgress(ctx, "\n\n**Sign in to GitHub in the new terminal pane to continue.**\n\n")
	select {
	case result := <-completed:
		if result.err != nil {
			return fmt.Errorf("GitHub sign-in pane: %w", result.err)
		}
		if result.exitCode != 0 {
			return fmt.Errorf("GitHub sign-in failed (exit code %d)", result.exitCode)
		}
		return nil
	case <-ctx.Done():
		return fmt.Errorf("stopped waiting for GitHub sign-in: %w; the sign-in pane may still be open", ctx.Err())
	}
}

func copilotFindGH(path string) (string, error) {
	for _, dir := range filepath.SplitList(path) {
		if dir == "" {
			dir = "."
		}
		dir, err := filepath.Abs(dir)
		if err != nil {
			continue
		}
		if executable, err := exec.LookPath(filepath.Join(dir, "gh")); err == nil {
			return executable, nil
		}
	}
	return "", exec.ErrNotFound
}

func copilotLoginCommand(gh string, environment *envvars.Environment) string {
	var command strings.Builder
	command.WriteString("unset GH_TOKEN GITHUB_TOKEN GH_ENTERPRISE_TOKEN GITHUB_ENTERPRISE_TOKEN; ")
	for _, name := range []string{"PATH", "HOME", "XDG_CONFIG_HOME", "GH_CONFIG_DIR", "GH_HOST"} {
		if value, ok := environment.Lookup(name); ok {
			fmt.Fprintf(&command, "export %s=%s; ", name, copilotShellQuote(value))
		} else {
			fmt.Fprintf(&command, "unset %s; ", name)
		}
	}
	command.WriteString(copilotShellQuote(gh))
	command.WriteString(" auth login")
	return command.String()
}

func copilotShellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

func copilotRuntimePath(override string) string {
	if override != "" {
		return override
	}
	return "copilot"
}

type copilotToolBudget struct {
	gate          chan struct{}
	limit         int
	continuations int
	used          int
	windows       int
	interactive   bool
	cancel        context.CancelCauseFunc
}

func newCopilotToolBudget(limit, continuations int, interactive bool, cancel context.CancelCauseFunc) *copilotToolBudget {
	return &copilotToolBudget{
		gate: make(chan struct{}, 1), limit: max(1, limit), continuations: max(1, continuations),
		windows: 1, interactive: interactive, cancel: cancel,
	}
}

func (b *copilotToolBudget) beforeCall(ctx context.Context, _ string) error {
	select {
	case b.gate <- struct{}{}:
		defer func() { <-b.gate }()
	case <-ctx.Done():
		return ctx.Err()
	}
	if b.used >= b.limit {
		if !b.interactive {
			err := fmt.Errorf("Copilot sub-agent exceeds max tool calls (%d)", b.limit)
			b.cancel(err)
			return err
		}
		if b.windows >= b.continuations {
			choice, err := RequestUserQuestion(ctx, fmt.Sprintf("The agent has reached the maximum number of continuations (%d). What should happen next?", b.continuations), []string{"continue", "finish up"})
			if err != nil {
				b.cancel(err)
				return err
			}
			if strings.EqualFold(strings.TrimSpace(choice), "finish up") {
				b.cancel(errCopilotFinish)
				return errCopilotFinish
			}
			b.windows = 0
		}
		b.windows++
		b.used = 0
		emitAIStreamToolProgress(ctx, fmt.Sprintf("\n\n**Continuing after max tool calls (%d/%d)**\n\n", b.windows, b.continuations))
	}
	b.used++
	return nil
}

func verifyCopilotTools(ctx context.Context, session *copilot.Session, set *copilotToolSet) error {
	if _, err := session.RPC.Tools.InitializeAndValidate(ctx); err != nil {
		return fmt.Errorf("initialize Copilot tools: %w", err)
	}
	metadata, err := session.RPC.Tools.GetCurrentMetadata(ctx)
	if err != nil {
		return fmt.Errorf("inspect Copilot tools: %w", err)
	}
	if len(metadata.Tools) != len(set.names) {
		return fmt.Errorf("Copilot exposed unexpected tools")
	}
	for _, tool := range metadata.Tools {
		if _, ok := set.names[tool.Name]; !ok {
			return fmt.Errorf("Copilot exposed unexpected tool %q", tool.Name)
		}
	}
	return nil
}

func copilotEnvironment(environment *envvars.Environment) []string {
	base := make(map[string]string)
	for _, entry := range os.Environ() {
		if key, value, ok := strings.Cut(entry, "="); ok {
			base[key] = value
		}
	}
	values := environment.Overlay(base)
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	env := make([]string, 0, len(keys))
	for _, key := range keys {
		env = append(env, key+"="+values[key])
	}
	return env
}

func copilotMessages(messages []*schema.Message) (string, []rpc.HistoryImportConversationEvent, copilot.MessageOptions, error) {
	var system []string
	var conversation []*schema.Message
	for _, message := range messages {
		if message == nil {
			continue
		}
		if message.Role == schema.System {
			system = append(system, message.Content)
		} else {
			conversation = append(conversation, message)
		}
	}
	if len(conversation) == 0 || conversation[len(conversation)-1].Role != schema.User {
		return "", nil, copilot.MessageOptions{}, errors.New("Copilot requires a final user message")
	}
	var history []rpc.HistoryImportConversationEvent
	for _, message := range conversation[:len(conversation)-1] {
		if len(message.UserInputMultiContent) != 0 || len(message.MultiContent) != 0 || len(message.ToolCalls) != 0 {
			return "", nil, copilot.MessageOptions{}, errors.New("unsupported multimodal or tool-call history for Copilot")
		}
		switch message.Role {
		case schema.User:
			history = append(history, rpc.HistoryImportConversationEventUserMessage{Data: rpc.HistoryImportUserMessage{Content: message.Content}})
		case schema.Assistant:
			history = append(history, rpc.HistoryImportConversationEventAssistantMessage{Data: rpc.HistoryImportAssistantMessage{MessageID: uuid.NewString(), Content: message.Content}})
		default:
			return "", nil, copilot.MessageOptions{}, fmt.Errorf("unsupported Copilot history role %q", message.Role)
		}
	}
	last := conversation[len(conversation)-1]
	prompt := copilot.MessageOptions{Prompt: last.Content}
	if len(last.MultiContent) != 0 {
		return "", nil, copilot.MessageOptions{}, errors.New("unsupported legacy multimodal input for Copilot")
	}
	if len(last.UserInputMultiContent) > 0 {
		var text []string
		for _, part := range last.UserInputMultiContent {
			switch part.Type {
			case schema.ChatMessagePartTypeText:
				text = append(text, part.Text)
			case schema.ChatMessagePartTypeImageURL:
				if part.Image == nil || part.Image.Base64Data == nil || part.Image.MIMEType == "" {
					return "", nil, copilot.MessageOptions{}, errors.New("Copilot requires inline image data and MIME type")
				}
				prompt.Attachments = append(prompt.Attachments, rpc.AttachmentBlob{Data: part.Image.Base64Data, MIMEType: part.Image.MIMEType})
			default:
				return "", nil, copilot.MessageOptions{}, fmt.Errorf("unsupported Copilot input type %q", part.Type)
			}
		}
		prompt.Prompt = strings.Join(text, "\n\n")
	}
	return strings.Join(system, "\n\n"), history, prompt, nil
}
