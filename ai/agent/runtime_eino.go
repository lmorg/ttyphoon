package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/cloudwego/eino-ext/components/model/claude"
	einoOllama "github.com/cloudwego/eino-ext/components/model/ollama"
	"github.com/cloudwego/eino-ext/components/model/openai"
	"github.com/cloudwego/eino/callbacks"
	einoModel "github.com/cloudwego/eino/components/model"
	einoTool "github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/compose"
	einoAgent "github.com/cloudwego/eino/flow/agent"
	"github.com/cloudwego/eino/flow/agent/react"
	"github.com/cloudwego/eino/schema"
	einoCBUtils "github.com/cloudwego/eino/utils/callbacks"
	"github.com/eino-contrib/jsonschema"
	"github.com/lmorg/ttyphoon/ai/agent/aitypes"
	"github.com/lmorg/ttyphoon/ai/agent/sessiondb"
	"github.com/lmorg/ttyphoon/ai/modelenv"
	"github.com/lmorg/ttyphoon/config"
	"github.com/lmorg/ttyphoon/types"
	runtime "github.com/lmorg/ttyphoon/utils/wailsruntime"
)

type einoRuntime struct {
	agent               *Agent
	agentReact          *react.Agent
	chatModel           einoModel.ToolCallingChatModel
	tools               []aitypes.Tool
	boundedWindowRunner func(context.Context, []*schema.Message, func(string)) (string, error)
}

func (r *einoRuntime) newStreamBlockWriter() *aiStreamBlockWriter {
	if r == nil || r.agent == nil || r.agent.Renderer() == nil {
		return nil
	}
	workspace := r.agent.Workspace()
	return newAIStreamBlockWriter(workspace, func(block sessiondb.AIStreamBlock) {
		// Blocks are persisted before they are emitted, so suppressing a hidden
		// workspace or a historical view loses nothing: returning to the view
		// rebuilds it from sqlite.
		if !r.agent.IsWorkspaceActive() || !sessiondb.PanelShowsLive(workspace) {
			return
		}
		runtime.EventsEmit(r.agent.Renderer().GetWindowContext(), "aiStreamBlock", block)
	})
}

const einoMaxHistoryTurns = 8

const (
	maxTransientStreamRetries = 2
	transientStreamRetryDelay = 250 * time.Millisecond
	maxRateLimitRetries       = 3
	rateLimitRetryBaseDelay   = time.Second
	rateLimitRetryMaxDelay    = 30 * time.Second
)

// Anthropic's output cap; too low truncates tool-call JSON args mid-stream (e.g. large HTML body fields), leaving invalid JSON.
const einoAnthropicMaxTokens = 8192

var toolSummariserExclusions = map[string]struct{}{
	"report": {},
}

type aiStreamCallbackCtxKey struct{}
type aiStreamBlockParentCtxKey struct{}
type continuationCheckpointCtxKey struct{}

const (
	continuationCheckpointMaxFieldChars = 4000
	continuationCheckpointMaxTotalChars = 20000
)

type continuationCheckpoint struct {
	mu               sync.Mutex
	visibleOutput    string
	toolObservations []aitypes.ToolObservation
}

type toolExecutionRuntime interface {
	toolAgent() *Agent
	summariseToolOutput(context.Context, string, string, string) (string, error)
}

type einoAgentTool struct {
	runtime         toolExecutionRuntime
	delegate        aitypes.Tool
	stringInputTool aitypes.StringInputTool
	info            *schema.ToolInfo
	structuredInput reflect.Type
}

func newEinoAgentTool(r *einoRuntime, t aitypes.Tool) (*einoAgentTool, error) {
	if r == nil {
		return newAgentTool(nil, t)
	}
	return newAgentTool(r, t)
}

func newAgentTool(r toolExecutionRuntime, t aitypes.Tool) (*einoAgentTool, error) {
	if t == nil {
		return nil, fmt.Errorf("nil tool")
	}

	var (
		params          *schema.ParamsOneOf
		structuredInput reflect.Type
		stringInputTool aitypes.StringInputTool
	)
	if jsonSchemaTool, ok := t.(aitypes.JSONSchemaTool); ok {
		rawSchema := jsonSchemaTool.JSONSchema()
		if len(rawSchema) == 0 {
			return nil, fmt.Errorf("JSON schema tool %q returned an empty schema", t.Name())
		}
		var js jsonschema.Schema
		if err := json.Unmarshal(rawSchema, &js); err != nil {
			return nil, fmt.Errorf("invalid schema for tool %q: %w", t.Name(), err)
		}
		params = schema.NewParamsOneOfByJSONSchema(&js)
		stringInputTool = jsonSchemaTool
	} else if structured, ok := t.(aitypes.StructuredTool); ok {
		structuredInput = structured.InputType()
		if structuredInput == nil {
			return nil, fmt.Errorf("structured tool %q returned a nil input type", t.Name())
		}
		if structuredInput.Kind() == reflect.Pointer {
			structuredInput = structuredInput.Elem()
		}
		if structuredInput.Kind() == reflect.Interface {
			return nil, fmt.Errorf("structured tool %q input type %s is not a concrete JSON type", t.Name(), structuredInput)
		}
		params = schema.NewParamsOneOfByJSONSchema(structuredToolSchema(structuredInput))
	} else {
		return nil, fmt.Errorf("tool %q must implement StructuredTool or JSONSchemaTool", t.Name())
	}

	return &einoAgentTool{
		runtime:         r,
		delegate:        t,
		stringInputTool: stringInputTool,
		structuredInput: structuredInput,
		info: &schema.ToolInfo{
			Name:        sanitizeToolName(t.Name()),
			Desc:        t.Description(),
			ParamsOneOf: params,
		},
	}, nil
}

func (t *einoAgentTool) Info(context.Context) (*schema.ToolInfo, error) {
	return t.info, nil
}

func (t *einoAgentTool) InvokableRun(ctx context.Context, argumentsInJSON string, _ ...einoTool.Option) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	toolCallBlock := OpenAITypedStreamBlock(ctx, sessiondb.StreamBlockToolCall, t.delegate.Name())
	if toolCallBlock != nil {
		toolCallBlock.Emit(argumentsInJSON)
		ctx = toolCallBlock.ChildContext(ctx)
		defer toolCallBlock.Close()
	} else {
		toolCallID := emitAIStreamToolBlockIDWithLabel(ctx, sessiondb.StreamBlockToolCall, argumentsInJSON, t.delegate.Name())
		ctx = withAIStreamBlockParent(ctx, toolCallID)
	}

	var structuredInput any
	if t.structuredInput != nil {
		input := reflect.New(t.structuredInput)
		if err := decodeStructuredToolInput(argumentsInJSON, input.Interface()); err != nil {
			emitAIStreamToolBlock(ctx, sessiondb.StreamBlockToolError, err.Error())
			recordContinuationToolObservation(ctx, aitypes.ToolObservation{
				Tool: t.delegate.Name(), Status: "error", Error: err.Error(),
			})
			return fmt.Sprintf("invalid structured arguments: %s", err), nil
		}
		structuredInput = input.Interface()
	}

	if t.runtime != nil && t.runtime.toolAgent() != nil {
		// Approval and execution must resolve paths on the same filesystem.
		ctx = context.WithValue(ctx, toolWorkspaceContextKey{}, &toolWorkspaceContext{agent: t.runtime.toolAgent()})
		var prepareCall func() error
		if _, ok := t.delegate.(aitypes.WorkspaceTool); ok {
			prepareCall = func() error {
				_, err := t.runtime.toolAgent().WorkspaceContext(ctx)
				return err
			}
		}
		var describeCall func() string
		if describer, ok := t.delegate.(aitypes.ToolCallDescriber); ok {
			callInput := any(argumentsInJSON)
			if structuredInput != nil {
				callInput = structuredInput
			}
			describeCall = func() string {
				return describer.CallDescription(ctx, callInput)
			}
		}
		if err := t.runtime.toolAgent().requestToolPermission(ctx, t.delegate.Name(), describeCall, prepareCall); err != nil {
			emitAIStreamToolBlock(ctx, sessiondb.StreamBlockToolError, err.Error())
			recordContinuationToolObservation(ctx, t.toolObservationForInput(argumentsInJSON, structuredInput, "", err))
			if errors.Is(err, ErrToolPermissionRefused) {
				return fmt.Sprintf("%s. Do not retry this tool call; continue the task without it, or tell the user what you need.", err), nil
			}
			return "", err
		}
	}

	var (
		output string
		err    error
	)
	if t.structuredInput != nil {
		output, err = t.delegate.(aitypes.StructuredTool).CallStructured(ctx, structuredInput)
	} else {
		stringInputTool := t.stringInputTool
		if stringInputTool == nil {
			var ok bool
			stringInputTool, ok = t.delegate.(aitypes.StringInputTool)
			if !ok {
				return "", fmt.Errorf("tool %q has no string-input adapter", t.delegate.Name())
			}
		}
		output, err = stringInputTool.Call(ctx, argumentsInJSON)
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		emitAIStreamToolBlock(ctx, sessiondb.StreamBlockToolError, err.Error())
		recordContinuationToolObservation(ctx, t.toolObservationForInput(argumentsInJSON, structuredInput, output, err))
		if ctxErr := ctx.Err(); ctxErr != nil {
			return output, ctxErr
		}
		failure := fmt.Sprintf("Tool %q failed: %s\nReview the error and retry with corrected input, or use another tool. The operation may have partially completed; check existing state before retrying.", t.delegate.Name(), err)
		if output != "" {
			failure += "\nPartial tool output:\n" + output
		}
		return failure, nil
	}

	// Interposer: compress oversized tool outputs so the main agent's context stays
	// under the LLM's window. The main agent only ever sees the summarised form.
	threshold := config.Config.Ai.ToolSummariseThresholdChars
	_, excludedFromSummarising := toolSummariserExclusions[t.delegate.Name()]
	summarising := t.runtime != nil && !excludedFromSummarising && threshold > 0 && len(output) > threshold
	streamedOutput := false
	if streamTool, ok := t.delegate.(interface{ StreamsOutput() bool }); ok {
		streamedOutput = streamTool.StreamsOutput()
	}

	// When summarising, the streamed summary replaces the raw output in the UI + log.
	if output != "" && !summarising && !streamedOutput {
		emitAIStreamToolBlock(ctx, sessiondb.StreamBlockToolOutput, output)
	}

	if summarising {
		summary, sErr := t.runtime.summariseToolOutput(ctx, t.delegate.Name(), argumentsInJSON, output)
		if sErr != nil {
			emitAIStreamToolBlock(ctx, sessiondb.StreamBlockToolError, sErr.Error())
			recordContinuationToolObservation(ctx, t.toolObservationForInput(argumentsInJSON, structuredInput, "", fmt.Errorf("tool output too large, summariser failed: %w", sErr)))
			return fmt.Sprintf("[tool output too large, summariser failed: %s]", sErr), nil
		}
		emitAIStreamToolBlock(ctx, sessiondb.StreamBlockSummary, summary)
		recordContinuationToolObservation(ctx, t.toolObservationForInput(argumentsInJSON, structuredInput, summary, nil))
		return summary, nil
	}

	recordContinuationToolObservation(ctx, t.toolObservationForInput(argumentsInJSON, structuredInput, output, nil))
	return output, nil
}

func (r *einoRuntime) toolAgent() *Agent {
	return r.agent
}

func (t *einoAgentTool) toolObservationForInput(rawInput string, structuredInput any, output string, err error) aitypes.ToolObservation {
	if structuredInput != nil {
		if provider, ok := t.delegate.(aitypes.StructuredToolObservationProvider); ok {
			observation := provider.ObservationStructured(structuredInput, output, err)
			if strings.TrimSpace(observation.Tool) == "" {
				observation.Tool = t.delegate.Name()
			}
			return observation
		}
	}
	return t.toolObservation(rawInput, output, err)
}

func (t *einoAgentTool) toolObservation(input, output string, err error) aitypes.ToolObservation {
	if provider, ok := t.delegate.(aitypes.ToolObservationProvider); ok {
		observation := provider.Observation(input, output, err)
		if strings.TrimSpace(observation.Tool) == "" {
			observation.Tool = t.delegate.Name()
		}
		return observation
	}

	observation := aitypes.ToolObservation{
		Tool:    t.delegate.Name(),
		Status:  "ok",
		Inputs:  []string{input},
		Outputs: []string{output},
	}
	if err != nil {
		observation.Status = "error"
		observation.Error = err.Error()
	}
	return observation
}

// aiStreamEmitter serialises text and reasoning chunks onto a single stream,
// wrapping reasoning in a markdown blockquote that opens on the first reasoning
// chunk and closes when non-reasoning content follows.
//
// Reasoning arrives token by token, so chunks are buffered and flushed at most
// every aiStreamEmitInterval to keep the IPC message count down.
type aiStreamEmitter struct {
	mu     sync.Mutex
	fn     func(string)
	blocks *aiStreamBlockWriter
	// scope is the block ID owning this emitter: a sub-agent's block, or "" for
	// the root agent. Sub-agents share the writer, so this keeps blocks apart.
	scope      string
	inThinking bool
	pending    strings.Builder
	lastEmit   time.Time
	flushTimer *time.Timer
}

const aiStreamEmitInterval = types.AI_EMIT_INTERVAL * time.Millisecond

func (e *aiStreamEmitter) flushLocked() {
	if e.flushTimer != nil {
		e.flushTimer.Stop()
		e.flushTimer = nil
	}
	if e.pending.Len() == 0 {
		return
	}
	e.fn(e.pending.String())
	e.pending.Reset()
	e.lastEmit = time.Now()
}

// flush pushes any buffered reasoning out, eg once a turn's stream has drained.
func (e *aiStreamEmitter) flush() {
	if e == nil || e.fn == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.flushLocked()
}

func (e *aiStreamEmitter) emitText(text string) {
	if e == nil || text == "" {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.blocks != nil {
		e.blocks.CloseCurrentThinking(e.scope)
		e.blocks.AppendText(text, e.scope)
		return
	}
	if e.fn != nil {
		e.emitLegacyTextLocked(text)
	}
}

func (e *aiStreamEmitter) emitLegacyText(text string) {
	if e == nil || e.fn == nil || text == "" {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.emitLegacyTextLocked(text)
}

func (e *aiStreamEmitter) emitLegacyTextLocked(text string) {
	e.flushLocked()
	if e.inThinking {
		e.fn("\n\n")
		e.inThinking = false
	}
	e.fn(text)
	e.lastEmit = time.Now()
}

func (e *aiStreamEmitter) emitReasoning(text string) {
	if e == nil || text == "" {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.blocks != nil {
		e.blocks.AppendThinking(text, e.scope)
		return
	}
	if e.fn == nil {
		return
	}
	if !e.inThinking {
		e.pending.WriteString("\n> **Thinking:** ")
		e.inThinking = true
	}
	e.pending.WriteString(strings.ReplaceAll(text, "\n", "\n> "))

	if elapsed := time.Since(e.lastEmit); elapsed >= aiStreamEmitInterval {
		e.flushLocked()
	} else if e.flushTimer == nil {
		e.flushTimer = time.AfterFunc(aiStreamEmitInterval-elapsed, e.flush)
	}
}

func withAIStreamCallback(ctx context.Context, emitter *aiStreamEmitter) context.Context {
	if emitter == nil {
		return ctx
	}
	return context.WithValue(ctx, aiStreamCallbackCtxKey{}, emitter)
}

func withContinuationCheckpoint(ctx context.Context, checkpoint *continuationCheckpoint) context.Context {
	if checkpoint == nil {
		return ctx
	}
	return context.WithValue(ctx, continuationCheckpointCtxKey{}, checkpoint)
}

func continuationCheckpointFromContext(ctx context.Context) (*continuationCheckpoint, bool) {
	if ctx == nil {
		return nil, false
	}
	checkpoint, ok := ctx.Value(continuationCheckpointCtxKey{}).(*continuationCheckpoint)
	return checkpoint, ok && checkpoint != nil
}

func recordContinuationToolObservation(ctx context.Context, observation aitypes.ToolObservation) {
	checkpoint, ok := continuationCheckpointFromContext(ctx)
	if !ok {
		return
	}
	checkpoint.mu.Lock()
	defer checkpoint.mu.Unlock()
	observation.Tool = truncateContinuationField(strings.TrimSpace(observation.Tool))
	observation.Status = truncateContinuationField(strings.TrimSpace(observation.Status))
	observation.Summary = truncateContinuationField(strings.TrimSpace(observation.Summary))
	observation.Error = truncateContinuationField(strings.TrimSpace(observation.Error))
	observation.Inputs = truncateContinuationFields(observation.Inputs)
	observation.Outputs = truncateContinuationFields(observation.Outputs)
	observation.FilesRead = truncateContinuationFields(observation.FilesRead)
	observation.FilesModified = truncateContinuationFields(observation.FilesModified)
	observation.DirectoriesListed = truncateContinuationFields(observation.DirectoriesListed)
	for i := range observation.SearchesRun {
		observation.SearchesRun[i].Query = truncateContinuationField(strings.TrimSpace(observation.SearchesRun[i].Query))
		observation.SearchesRun[i].FileFilter = truncateContinuationField(strings.TrimSpace(observation.SearchesRun[i].FileFilter))
		observation.SearchesRun[i].TopPaths = truncateContinuationFields(observation.SearchesRun[i].TopPaths)
	}
	for i := range observation.CommandsRun {
		observation.CommandsRun[i].Command = truncateContinuationField(strings.TrimSpace(observation.CommandsRun[i].Command))
		observation.CommandsRun[i].Status = truncateContinuationField(strings.TrimSpace(observation.CommandsRun[i].Status))
		observation.CommandsRun[i].Summary = truncateContinuationField(strings.TrimSpace(observation.CommandsRun[i].Summary))
	}
	checkpoint.toolObservations = append(checkpoint.toolObservations, observation)
}

func (c *continuationCheckpoint) setVisibleOutput(output string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.visibleOutput = truncateContinuationField(strings.TrimSpace(output))
}

func (c *continuationCheckpoint) snapshot() continuationCheckpoint {
	if c == nil {
		return continuationCheckpoint{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return continuationCheckpoint{
		visibleOutput:    c.visibleOutput,
		toolObservations: append([]aitypes.ToolObservation(nil), c.toolObservations...),
	}
}

func emitAIStreamToolProgress(ctx context.Context, text string) {
	if text == "" || ctx == nil {
		return
	}
	if emitter, ok := ctx.Value(aiStreamCallbackCtxKey{}).(*aiStreamEmitter); ok {
		if emitter.blocks != nil {
			emitter.blocks.AppendNoticeForParent(text, aiStreamBlockParent(ctx))
			return
		}
		emitter.emitLegacyText(text)
	}
}

func newChildAIStreamEmitter(ctx context.Context, emit func(string)) *aiStreamEmitter {
	emitter := &aiStreamEmitter{fn: emit, scope: aiStreamBlockParent(ctx)}
	emitter.blocks = streamBlockWriterFromContext(ctx)
	return emitter
}

func streamBlockWriterFromContext(ctx context.Context) *aiStreamBlockWriter {
	if ctx == nil {
		return nil
	}
	emitter, ok := ctx.Value(aiStreamCallbackCtxKey{}).(*aiStreamEmitter)
	if !ok || emitter == nil {
		return nil
	}
	return emitter.blocks
}

func emitAIStreamToolBlock(ctx context.Context, kind sessiondb.StreamBlockKind, content string) {
	emitAIStreamToolBlockID(ctx, kind, content)
}

func emitAIStreamToolBlockID(ctx context.Context, kind sessiondb.StreamBlockKind, content string) string {
	return emitAIStreamToolBlockIDWithLabel(ctx, kind, content, "")
}

func emitAIStreamToolBlockIDWithLabel(ctx context.Context, kind sessiondb.StreamBlockKind, content, label string) string {
	if ctx == nil || content == "" {
		return ""
	}
	emitter, ok := ctx.Value(aiStreamCallbackCtxKey{}).(*aiStreamEmitter)
	if !ok || emitter == nil {
		return ""
	}
	blockID := ""
	if emitter.blocks != nil {
		blockID = emitter.blocks.AppendStandaloneWithLabel(kind, content, aiStreamBlockParent(ctx), label)
	} else {
		emitter.emitLegacyText(content)
	}
	return blockID
}

func EmitAIStreamBlock(ctx context.Context, kind sessiondb.StreamBlockKind, content string) {
	if ctx == nil || content == "" {
		return
	}
	emitter, ok := ctx.Value(aiStreamCallbackCtxKey{}).(*aiStreamEmitter)
	if !ok || emitter == nil {
		return
	}
	if emitter.blocks != nil {
		emitter.blocks.AppendStandalone(kind, content, aiStreamBlockParent(ctx))
	} else {
		emitter.emitLegacyText(content)
	}
}

func withAIStreamBlockParent(ctx context.Context, parentID string) context.Context {
	if ctx == nil || parentID == "" {
		return ctx
	}
	return context.WithValue(ctx, aiStreamBlockParentCtxKey{}, parentID)
}

func aiStreamBlockParent(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	parentID, _ := ctx.Value(aiStreamBlockParentCtxKey{}).(string)
	return parentID
}

type AIStreamBlockEmitter struct {
	block *aiStreamBlockHandle
}

func OpenAIStreamBlock(ctx context.Context, kind sessiondb.StreamBlockKind, parentID string) *AIStreamBlockEmitter {
	return openAIStreamBlock(ctx, kind, parentID, "")
}

// OpenAITypedStreamBlock streams only on the addressable block transport.
func OpenAITypedStreamBlock(ctx context.Context, kind sessiondb.StreamBlockKind, label string) *AIStreamBlockEmitter {
	return openAIStreamBlock(ctx, kind, aiStreamBlockParent(ctx), label)
}

func openAIStreamBlock(ctx context.Context, kind sessiondb.StreamBlockKind, parentID, label string) *AIStreamBlockEmitter {
	if ctx == nil {
		return nil
	}
	emitter, ok := ctx.Value(aiStreamCallbackCtxKey{}).(*aiStreamEmitter)
	if !ok || emitter == nil || emitter.blocks == nil {
		return nil
	}
	if parentID == "" {
		parentID = aiStreamBlockParent(ctx)
	}
	return &AIStreamBlockEmitter{
		block: emitter.blocks.OpenWithLabel(kind, parentID, label),
	}
}

func (e *AIStreamBlockEmitter) Emit(text string) {
	if e == nil || e.block == nil || text == "" {
		return
	}
	e.block.Append(text)
}

func (e *AIStreamBlockEmitter) Close() {
	if e != nil && e.block != nil {
		e.block.Close()
	}
}

// ChildContext scopes blocks emitted from ctx beneath this block.
func (e *AIStreamBlockEmitter) ChildContext(ctx context.Context) context.Context {
	if e == nil || e.block == nil {
		return ctx
	}
	return withAIStreamBlockParent(ctx, e.block.block.BlockID)
}

// EmitAIStreamToolProgress returns the current run's panel and log emitter.
func EmitAIStreamToolProgress(ctx context.Context) func(string) {
	return func(text string) {
		emitAIStreamToolProgress(ctx, text)
	}
}

func (r *einoRuntime) toolsConfig() (compose.ToolsNodeConfig, error) {
	einoTools := make([]einoTool.BaseTool, 0)
	usedNames := make(map[string]struct{})

	selectedTools := r.tools
	if selectedTools == nil {
		r.agent.toolMu.RLock()
		selectedTools = append([]aitypes.Tool(nil), r.agent._tools...)
		r.agent.toolMu.RUnlock()
	}
	for _, tool := range selectedTools {
		if r.agent.ToolState(tool.Name()) == ToolStateDisabled {
			continue
		}

		einoTool, err := newEinoAgentTool(r, tool)
		if err != nil {
			return compose.ToolsNodeConfig{}, err
		}

		info, err := einoTool.Info(context.Background())
		if err != nil {
			return compose.ToolsNodeConfig{}, err
		}

		uniqueName := uniqueToolName(info.Name, usedNames)
		info.Name = uniqueName
		usedNames[uniqueName] = struct{}{}

		einoTools = append(einoTools, einoTool)
	}

	return compose.ToolsNodeConfig{Tools: einoTools}, nil
}

func sanitizeToolName(name string) string {
	if name == "" {
		return "tool"
	}

	var b strings.Builder
	b.Grow(len(name))

	for _, r := range name {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-' {
			b.WriteRune(r)
			continue
		}
		b.WriteRune('_')
	}

	safe := strings.Trim(b.String(), "_-")
	if safe == "" {
		safe = "tool"
	}

	// Anthropic currently enforces max length 128 for tool names.
	if len(safe) > 128 {
		safe = safe[:128]
	}

	return safe
}

func uniqueToolName(base string, used map[string]struct{}) string {
	if _, ok := used[base]; !ok {
		return base
	}

	const maxLen = 128
	for i := 2; ; i++ {
		suffix := fmt.Sprintf("_%d", i)
		name := base
		if len(name)+len(suffix) > maxLen {
			name = name[:maxLen-len(suffix)]
		}
		candidate := name + suffix
		if _, ok := used[candidate]; !ok {
			return candidate
		}
	}
}

func newEinoRuntime(agent *Agent) (*einoRuntime, error) {
	r := &einoRuntime{agent: agent}
	if err := r.init(); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *einoRuntime) init() error {
	switch r.agent.ProviderName() {
	case LLM_OPENAI:
		return r.initOpenAI()
	case LLM_ANTHROPIC:
		return r.initAnthropic()
	case LLM_OLLAMA:
		return r.initOllama()
	default:
		return fmt.Errorf("service %q is not yet supported by the Eino runtime", r.agent.ServiceName())
	}
}

func (r *einoRuntime) initOpenAI() error {
	toolsConfig, err := r.toolsConfig()
	if err != nil {
		return err
	}

	environment, err := r.agent.ServiceEnvironment()
	if err != nil {
		return fmt.Errorf("resolve AI service environment: %w", err)
	}
	settings, err := modelenv.OpenAIConfig(environment, r.agent.ModelName())
	if err != nil {
		return err
	}
	chatModel, err := openai.NewChatModel(context.Background(), &settings)
	if err != nil {
		return err
	}
	r.chatModel = chatModel

	// OpenAI-compatible proxies (OpenRouter et al) often emit content or reasoning
	// chunks before tool_calls, which the default first-chunk checker would miss.
	r.agentReact, err = react.NewAgent(context.Background(), &react.AgentConfig{
		ToolCallingModel:      chatModel,
		ToolsConfig:           toolsConfig,
		ToolReturnDirectly:    map[string]struct{}{TOOL_START_MCP_SERVER: {}},
		MaxStep:               r.agent.MaxIterations(),
		StreamToolCallChecker: streamToolCallCheckerAllChunks,
	})
	if err != nil {
		return err
	}

	return nil
}

func (r *einoRuntime) initAnthropic() error {
	toolsConfig, err := r.toolsConfig()
	if err != nil {
		return err
	}

	environment, err := r.agent.ServiceEnvironment()
	if err != nil {
		return fmt.Errorf("resolve AI service environment: %w", err)
	}
	settings, err := modelenv.ClaudeConfig(environment, r.agent.ModelName(), einoAnthropicMaxTokens)
	if err != nil {
		return err
	}
	settings.ThinkingConfig = &anthropic.ThinkingConfigParamUnion{
		OfAdaptive: &anthropic.ThinkingConfigAdaptiveParam{},
	}
	settings.AdditionalRequestFields = map[string]any{
		"output_config": map[string]any{
			"effort": "high",
		},
	}
	chatModel, err := claude.NewChatModel(context.Background(), &settings)
	if err != nil {
		return err
	}
	r.chatModel = chatModel

	r.agentReact, err = react.NewAgent(context.Background(), &react.AgentConfig{
		ToolCallingModel:      chatModel,
		ToolsConfig:           toolsConfig,
		ToolReturnDirectly:    map[string]struct{}{TOOL_START_MCP_SERVER: {}},
		MaxStep:               r.agent.MaxIterations(),
		StreamToolCallChecker: streamToolCallCheckerAllChunks,
	})
	if err != nil {
		return err
	}

	return nil
}

func (r *einoRuntime) initOllama() error {
	toolsConfig, err := r.toolsConfig()
	if err != nil {
		return err
	}

	environment, err := r.agent.ServiceEnvironment()
	if err != nil {
		return fmt.Errorf("resolve AI service environment: %w", err)
	}
	settings, err := modelenv.OllamaConfig(environment, r.agent.ModelName())
	if err != nil {
		return err
	}

	chatModel, err := einoOllama.NewChatModel(context.Background(), &settings)
	if err != nil {
		return err
	}
	r.chatModel = chatModel

	r.agentReact, err = react.NewAgent(context.Background(), &react.AgentConfig{
		ToolCallingModel:   chatModel,
		ToolsConfig:        toolsConfig,
		ToolReturnDirectly: map[string]struct{}{TOOL_START_MCP_SERVER: {}},
		MaxStep:            r.agent.MaxIterations(),
	})
	if err != nil {
		return err
	}

	return nil
}

// streamToolCallCheckerAllChunks scans the full stream for tool calls.
// This is safer for providers like Claude that may emit text before tool calls.
func streamToolCallCheckerAllChunks(_ context.Context, modelOutput *schema.StreamReader[*schema.Message]) (bool, error) {
	defer modelOutput.Close()

	for {
		msg, err := modelOutput.Recv()
		if err == io.EOF {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if msg == nil {
			continue
		}
		if len(msg.ToolCalls) > 0 {
			return true, nil
		}
	}
}

func (r *einoRuntime) Reset() {
	r.agentReact = nil
}

func (r *einoRuntime) RunSkillSelection(ctx context.Context, messages []*schema.Message) (string, error) {
	if r.chatModel == nil {
		if err := r.init(); err != nil {
			return "", err
		}
	}
	response, err := r.chatModel.Generate(ctx, messages)
	if err != nil {
		return "", err
	}
	if response == nil {
		return "", nil
	}
	return response.Content, nil
}

func buildEinoConversationMessages(history []sessiondb.Entry, currentMessages []*schema.Message) []*schema.Message {
	start := 0
	if len(history) > einoMaxHistoryTurns {
		start = len(history) - einoMaxHistoryTurns
	}

	messages := make([]*schema.Message, 0, ((len(history)-start)*2)+len(currentMessages))

	for i := start; i < len(history); i++ {
		query := strings.TrimSpace(history[i].Prompt)
		if query != "" {
			messages = append(messages, schema.UserMessage(query))
		}

		response := strings.TrimSpace(history[i].LLMResponse)
		if response != "" {
			messages = append(messages, schema.AssistantMessage(response, nil))
		}
	}

	// Anthropic requires system messages to precede all user and assistant messages.
	// Prompt builders place the system message before the current user message,
	// but restored history means it would otherwise be inserted mid-conversation.
	systemMessages := make([]*schema.Message, 0, len(currentMessages))
	for _, message := range currentMessages {
		if message != nil && message.Role == schema.System {
			systemMessages = append(systemMessages, message)
		}
	}
	messages = append(systemMessages, messages...)
	for _, message := range currentMessages {
		if message == nil || message.Role == schema.System {
			continue
		}
		messages = append(messages, message)
	}
	return messages
}

func (r *einoRuntime) RunLLMWithMessageStream(ctx context.Context, messages []*schema.Message, streamCallback func(string)) (string, error) {
	var response strings.Builder
	continuationMessages := append([]*schema.Message(nil), messages...)
	transientRetries := 0
	rateLimitRetries := 0

	// Tool permissions are scoped to the user prompt, so continuations inherit them.
	r.agent.ResetToolPermissions()

	// Continuation-boundary messages (progress markers, the max-continuation
	// question) are emitted from this loop, not from inside
	// runLLMWithMessageStream, so this ctx needs its own stream callback too -
	// otherwise they're silently dropped and RequestUserQuestion hangs forever
	// waiting on a choice the user was never shown.
	ctx = withAIStreamCallback(ctx, &aiStreamEmitter{fn: streamCallback, blocks: r.newStreamBlockWriter()})

	for continuation := 0; ; continuation++ {
		log.Printf("[debug] Continuation %d of %d", continuation+1, config.Config.Ai.MaxContinuations)
		checkpoint := &continuationCheckpoint{}
		windowCtx := withContinuationCheckpoint(ctx, checkpoint)
		result, err := r.runBoundedWindow(windowCtx, continuationMessages, streamCallback)
		checkpoint.setVisibleOutput(result)
		response.WriteString(result)
		if isRateLimitError(err) && ctx.Err() == nil && rateLimitRetries < maxRateLimitRetries {
			rateLimitRetries++
			delay := rateLimitRetryDelay(err, rateLimitRetries, time.Now())
			emitAIStreamToolProgress(ctx, fmt.Sprintf(
				"\n\n**Rate limited; retrying in %s (%d/%d)**\n\n",
				delay.Round(time.Millisecond), rateLimitRetries, maxRateLimitRetries,
			))
			if waitErr := waitForRetry(ctx, delay); waitErr != nil {
				return response.String(), waitErr
			}
			retrySummary := formatContinuationCheckpointMessage(checkpoint)
			continuationMessages = append(continuationMessages, schema.UserMessage(retrySummary))
			continue
		}
		if isTransientStreamError(err) && ctx.Err() == nil && transientRetries < maxTransientStreamRetries {
			transientRetries++
			if waitErr := waitForTransientStreamRetry(ctx); waitErr != nil {
				return response.String(), waitErr
			}
			retrySummary := formatContinuationCheckpointMessage(checkpoint)
			emitAIStreamToolProgress(ctx, fmt.Sprintf(
				"\n\n**Retrying interrupted model stream (%d/%d)**\n\n",
				transientRetries, maxTransientStreamRetries,
			))
			continuationMessages = append(continuationMessages, schema.UserMessage(retrySummary))
			continue
		}
		if err == nil {
			transientRetries = 0
			rateLimitRetries = 0
		}
		if err == nil || !isMaxStepError(err) {
			return response.String(), err
		}

		continuationSummary := formatContinuationCheckpointMessage(checkpoint)
		nextContinuation := continuation + 1

		if nextContinuation >= config.Config.Ai.MaxContinuations {
			choice, choiceErr := RequestUserQuestion(ctx,
				fmt.Sprintf("The agent has reached the maximum number of continuations (%d). What should happen next?", config.Config.Ai.MaxContinuations),
				[]string{"continue", "finish up"},
			)
			if choiceErr != nil {
				return response.String(), choiceErr
			}
			if strings.EqualFold(strings.TrimSpace(choice), "finish up") {
				emitAIStreamToolProgress(ctx, fmt.Sprintf("\n\n**Continuation summary**\n\n%s\n\n", continuationSummary))
				return response.String(), nil
			}
			// The user explicitly granted another continuation window. Reset the
			// bounded counter so the same decision is available again later.
			continuation = -1
			nextContinuation = 1
		}

		// User-facing counts describe windows, where the initial run is window 1.
		emitAIStreamToolProgress(ctx, fmt.Sprintf(
			"\n\n**Continuing after max steps (%d/%d)**\n\n",
			nextContinuation+1, config.Config.Ai.MaxContinuations+1,
		))
		continuationMessages = append(continuationMessages, schema.UserMessage(continuationSummary))
	}
}

func (r *einoRuntime) runBoundedWindow(ctx context.Context, messages []*schema.Message, streamCallback func(string)) (string, error) {
	if r.boundedWindowRunner != nil {
		return r.boundedWindowRunner(ctx, messages, streamCallback)
	}
	return r.runLLMWithMessageStream(ctx, messages, streamCallback)
}

func formatContinuationCheckpointMessage(checkpoint *continuationCheckpoint) string {
	snapshot := checkpoint.snapshot()
	var b strings.Builder
	b.WriteString("The previous agent run reached its tool-step limit. Continue the original task from the current state. Do not repeat completed actions; verify existing work before taking the next action.\n")
	b.WriteString("\n## Continuation checkpoint\n")

	if len(snapshot.toolObservations) > 0 {
		b.WriteString("\n### Tool observations\n")
		for _, observation := range snapshot.toolObservations {
			name := observation.Tool
			if name == "" {
				name = "unknown"
			}
			b.WriteString("\n- Tool: `")
			b.WriteString(name)
			b.WriteString("`")
			if observation.Status != "" {
				b.WriteString("\n  Status: ")
				b.WriteString(observation.Status)
			}
			if observation.Summary != "" {
				b.WriteString("\n  Summary: ")
				b.WriteString(observation.Summary)
			}
			if len(observation.Inputs) > 0 {
				b.WriteString("\n  Inputs: ")
				b.WriteString(strings.Join(observation.Inputs, ", "))
			}
			if len(observation.Outputs) > 0 {
				b.WriteString("\n  Outputs: ")
				b.WriteString(strings.Join(observation.Outputs, ", "))
			}
			if len(observation.FilesRead) > 0 {
				b.WriteString("\n  Files read: ")
				b.WriteString(strings.Join(observation.FilesRead, ", "))
			}
			if len(observation.FilesModified) > 0 {
				b.WriteString("\n  Files modified: ")
				b.WriteString(strings.Join(observation.FilesModified, ", "))
			}
			if len(observation.DirectoriesListed) > 0 {
				b.WriteString("\n  Directories listed: ")
				b.WriteString(strings.Join(observation.DirectoriesListed, ", "))
			}
			if len(observation.Counts) > 0 {
				b.WriteString("\n  Counts: ")
				keys := make([]string, 0, len(observation.Counts))
				for key := range observation.Counts {
					keys = append(keys, key)
				}
				sort.Strings(keys)
				first := true
				for _, key := range keys {
					if !first {
						b.WriteString(", ")
					}
					first = false
					b.WriteString(fmt.Sprintf("%s=%d", key, observation.Counts[key]))
				}
			}
			for _, search := range observation.SearchesRun {
				b.WriteString("\n  Search: ")
				b.WriteString(search.Query)
				if search.FileFilter != "" {
					b.WriteString(" (filter: ")
					b.WriteString(search.FileFilter)
					b.WriteString(")")
				}
				b.WriteString(fmt.Sprintf(" -> %d result(s)", search.ResultCount))
				if len(search.TopPaths) > 0 {
					b.WriteString("; top paths: ")
					b.WriteString(strings.Join(search.TopPaths, ", "))
				}
			}
			for _, command := range observation.CommandsRun {
				b.WriteString("\n  Command: ")
				b.WriteString(command.Command)
				if command.Status != "" {
					b.WriteString(" [")
					b.WriteString(command.Status)
					b.WriteString("]")
				}
				if command.ExitCode != nil {
					b.WriteString(fmt.Sprintf(" exit=%d", *command.ExitCode))
				}
				if command.Summary != "" {
					b.WriteString(" - ")
					b.WriteString(command.Summary)
				}
			}
			if observation.Error != "" {
				b.WriteString("\n  Error: ")
				b.WriteString(observation.Error)
			}
			b.WriteByte('\n')
		}
	}

	if snapshot.visibleOutput != "" {
		b.WriteString("\n### Visible assistant output\n\n")
		b.WriteString(snapshot.visibleOutput)
		b.WriteByte('\n')
	}
	if len(snapshot.toolObservations) == 0 && snapshot.visibleOutput == "" {
		b.WriteString("\nNo visible output or tool observations were captured from the exhausted window.\n")
	}

	return compactContinuationMessage(b.String())
}

func truncateContinuationField(value string) string {
	if len(value) <= continuationCheckpointMaxFieldChars {
		return value
	}
	return value[:continuationCheckpointMaxFieldChars] + "\n[truncated for continuation]"
}

func truncateContinuationFields(values []string) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		out = append(out, truncateContinuationField(value))
	}
	return out
}

func compactContinuationMessage(value string) string {
	if len(value) <= continuationCheckpointMaxTotalChars {
		return value
	}
	return value[:continuationCheckpointMaxTotalChars] + "\n\n[continuation checkpoint truncated]"
}

func (r *einoRuntime) runLLMWithMessageStream(ctx context.Context, messages []*schema.Message, streamCallback func(string)) (string, error) {
	if r.agentReact == nil {
		if err := r.init(); err != nil {
			return "", err
		}
	}

	blocks := streamBlockWriterFromContext(ctx)
	if blocks == nil {
		blocks = r.newStreamBlockWriter()
	}
	emitter := &aiStreamEmitter{fn: streamCallback, blocks: blocks}
	if emitter.blocks != nil {
		defer emitter.blocks.CloseAll()
	}
	ctx = withAIStreamCallback(ctx, emitter)

	history, err := sessiondb.ActiveSessionEntries(r.agent.Workspace(), einoMaxHistoryTurns)
	if err != nil {
		return "", err
	}

	// The react agent's stream branch consumes intermediate model turns to detect tool calls,
	// so reasoning content emitted before tool calls never reaches the outer stream. Hook a
	// per-model-node callback to observe every turn's stream and forward reasoning to the emitter.
	reasoningWait := &sync.WaitGroup{}
	modelHandler := &einoCBUtils.ModelCallbackHandler{
		OnEndWithStreamOutput: func(cbCtx context.Context, _ *callbacks.RunInfo, stream *schema.StreamReader[*einoModel.CallbackOutput]) context.Context {
			reasoningWait.Add(1)
			go func() {
				defer reasoningWait.Done()
				drainReasoningStream(stream, emitter)
				emitter.flush()
			}()
			return cbCtx
		},
	}
	cbHandler := einoCBUtils.NewHandlerHelper().ChatModel(modelHandler).Handler()

	stream := r.streamWithMcpLaunches(ctx, buildEinoConversationMessages(history, messages),
		einoAgent.WithComposeOptions(compose.WithCallbacks(cbHandler)))
	defer stream.Close()

	// Reasoning is streamed to the frontend and log via the callback above; the outer loop only
	// accumulates Content into the returned string used for conversation history.
	var response strings.Builder
	var chunkCount, contentChunks, contentBytes int
	streamStart := time.Now()
	var firstContentAt, lastContentAt time.Time
	for {
		msg, recvErr := stream.Recv()
		if recvErr == io.EOF {
			break
		}
		if recvErr != nil {
			reasoningWait.Wait()
			emitter.flush()
			if emitter.blocks != nil {
				emitter.blocks.CloseAll()
			}
			return response.String(), recvErr
		}

		if msg == nil {
			continue
		}
		chunkCount++

		if msg.Content != "" {
			contentChunks++
			contentBytes += len(msg.Content)
			if firstContentAt.IsZero() {
				firstContentAt = time.Now()
			}
			lastContentAt = time.Now()
			response.WriteString(msg.Content)
			emitter.emitText(msg.Content)
		}
	}
	reasoningWait.Wait()
	emitter.flush()
	if emitter.blocks != nil {
		emitter.blocks.CloseAll()
	}

	spread := time.Duration(0)
	if !firstContentAt.IsZero() && !lastContentAt.IsZero() {
		spread = lastContentAt.Sub(firstContentAt)
	}
	log.Printf(
		"[debug] AI outer stream drained: chunks=%d content_chunks=%d content_bytes=%d ttfb=%s content_spread=%s total=%s",
		chunkCount, contentChunks, contentBytes,
		firstContentAt.Sub(streamStart).Round(time.Millisecond),
		spread.Round(time.Millisecond),
		time.Since(streamStart).Round(time.Millisecond),
	)

	return response.String(), nil
}

// MCP startup changes the tool set. Finish that graph's tool batch, retain its
// full message history, and bind a fresh graph before the next model turn.
func (r *einoRuntime) streamWithMcpLaunches(ctx context.Context, messages []*schema.Message, options ...einoAgent.AgentOption) *schema.StreamReader[*schema.Message] {
	reader, writer := schema.Pipe[*schema.Message](1)
	go func() {
		defer writer.Close()
		runner := r.agentReact
		for launches := 0; ; launches++ {
			futureOption, future := react.WithMessageFuture()
			runOptions := append(append([]einoAgent.AgentOption{}, options...), futureOption)
			stream, err := runner.Stream(ctx, messages, runOptions...)
			if err != nil {
				writer.Send(nil, err)
				return
			}
			type capturedMessages struct {
				messages []*schema.Message
				err      error
			}
			captured := make(chan capturedMessages, 1)
			go func() {
				result := capturedMessages{}
				iterator := future.GetMessageStreams()
				for {
					part, ok, err := iterator.Next()
					if err != nil {
						result.err = err
						break
					}
					if !ok {
						break
					}
					message, err := schema.ConcatMessageStream(part)
					if err != nil {
						result.err = err
						break
					}
					result.messages = append(result.messages, message)
				}
				captured <- result
			}()
			launched := false
			for {
				message, recvErr := stream.Recv()
				if recvErr == io.EOF {
					break
				}
				if recvErr != nil {
					err = recvErr
					break
				}
				if message != nil && message.Role == schema.Tool && message.ToolName == TOOL_START_MCP_SERVER {
					launched = true
					continue
				}
				if writer.Send(message, nil) {
					stream.Close()
					return
				}
			}
			stream.Close()
			result := <-captured
			if err != nil {
				writer.Send(nil, err)
				return
			}
			if result.err != nil {
				writer.Send(nil, result.err)
				return
			}
			if !launched {
				return
			}
			if launches >= max(1, r.agent.MaxIterations()) {
				writer.Send(nil, fmt.Errorf("MCP startup continuation exceeds max steps"))
				return
			}
			if err := ctx.Err(); err != nil {
				writer.Send(nil, err)
				return
			}
			messages = append(messages, result.messages...)
			tools, err := r.toolsConfig()
			if err == nil {
				runner, err = react.NewAgent(ctx, &react.AgentConfig{
					ToolCallingModel: r.chatModel, ToolsConfig: tools,
					MaxStep:               r.agent.MaxIterations(),
					ToolReturnDirectly:    map[string]struct{}{TOOL_START_MCP_SERVER: {}},
					StreamToolCallChecker: streamToolCallCheckerAllChunks,
				})
			}
			if err != nil {
				writer.Send(nil, err)
				return
			}
		}
	}()
	return reader
}

func isMaxStepError(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "exceeds max steps")
}

func isTransientStreamError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) && (netErr.Timeout() || netErr.Temporary()) {
		return true
	}
	message := strings.ToLower(err.Error())
	for _, marker := range []string{
		"failed to receive stream chunk",
		"connection reset by peer",
		"connection closed",
		"broken pipe",
		"unexpected eof",
	} {
		if strings.Contains(message, marker) {
			return true
		}
	}
	return false
}

func isRateLimitError(err error) bool {
	if err == nil {
		return false
	}
	var apiErr *openai.APIError
	if errors.As(err, &apiErr) && apiErr.HTTPStatusCode == http.StatusTooManyRequests {
		return true
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "status code: 429") ||
		strings.Contains(message, "429 too many requests") ||
		strings.Contains(message, "too many requests")
}

func rateLimitRetryDelay(err error, attempt int, now time.Time) time.Duration {
	if retryAfter := retryAfterFromError(err, now); retryAfter > 0 {
		return retryAfter
	}
	delay := rateLimitRetryBaseDelay << max(0, attempt-1)
	return min(delay, rateLimitRetryMaxDelay)
}

func retryAfterFromError(err error, now time.Time) time.Duration {
	for current := err; current != nil; current = errors.Unwrap(current) {
		value := reflect.ValueOf(current)
		if value.Kind() == reflect.Pointer {
			if value.IsNil() {
				continue
			}
			value = value.Elem()
		}
		if value.Kind() != reflect.Struct {
			continue
		}
		response := value.FieldByName("Response")
		if !response.IsValid() || !response.CanInterface() {
			continue
		}
		httpResponse, ok := response.Interface().(*http.Response)
		if !ok || httpResponse == nil {
			continue
		}
		if milliseconds, err := strconv.ParseFloat(strings.TrimSpace(httpResponse.Header.Get("Retry-After-Ms")), 64); err == nil && milliseconds > 0 {
			return time.Duration(milliseconds * float64(time.Millisecond))
		}
		if delay := parseRetryAfter(httpResponse.Header.Get("Retry-After"), now); delay > 0 {
			return delay
		}
	}
	return 0
}

func parseRetryAfter(value string, now time.Time) time.Duration {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0
	}
	if seconds, err := strconv.ParseFloat(value, 64); err == nil && seconds > 0 {
		return time.Duration(seconds * float64(time.Second))
	}
	if retryAt, err := http.ParseTime(value); err == nil && retryAt.After(now) {
		return retryAt.Sub(now)
	}
	return 0
}

func waitForTransientStreamRetry(ctx context.Context) error {
	return waitForRetry(ctx, transientStreamRetryDelay)
}

func waitForRetry(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func drainReasoningStream(stream *schema.StreamReader[*einoModel.CallbackOutput], emitter *aiStreamEmitter) {
	defer stream.Close()
	start := time.Now()
	var reasoningChunks, contentChunks int
	var reasoningBytes, contentBytes int
	for {
		out, err := stream.Recv()
		if err == io.EOF {
			log.Printf(
				"[debug] AI model-turn stream drained: reasoning_chunks=%d reasoning_bytes=%d content_chunks=%d content_bytes=%d elapsed=%s",
				reasoningChunks, reasoningBytes, contentChunks, contentBytes,
				time.Since(start).Round(time.Millisecond),
			)
			return
		}
		if err != nil {
			return
		}
		if out == nil || out.Message == nil {
			continue
		}
		if out.Message.ReasoningContent != "" {
			reasoningChunks++
			reasoningBytes += len(out.Message.ReasoningContent)
			emitter.emitReasoning(out.Message.ReasoningContent)
		}
		if out.Message.Content != "" {
			contentChunks++
			contentBytes += len(out.Message.Content)
		}
	}
}

func (r *einoRuntime) RunLLMWithStream(ctx context.Context, prompt string, streamCallback func(string)) (string, error) {
	return r.RunLLMWithMessageStream(ctx, []*schema.Message{schema.UserMessage(prompt)}, streamCallback)
}
