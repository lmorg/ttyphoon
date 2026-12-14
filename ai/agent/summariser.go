package agent

import (
	"context"
	_ "embed"
	"fmt"

	"github.com/cloudwego/eino/schema"
	"github.com/lmorg/ttyphoon/ai/agent/sessiondb"
	"github.com/lmorg/ttyphoon/ai/subagent"
)

// summariserPrefix is prepended to every summarised tool output so the main
// agent knows the payload it received is a compression rather than raw data.
// The system prompt tells the model to treat this prefix as a signal that
// details (JSON schemas, exact numbers, IDs, etc.) may need to be re-fetched.
const summariserPrefix = "[output summarised by subagent]\n\n"

//go:embed summariser_prompt.md
var summariserSystemPrompt string

// summariseToolOutput runs a stateless one-shot chat completion using the same
// LLM service/model as the main agent to compress a single tool's output.
// Called by einoAgentTool.InvokableRun when the raw output would push the main
// agent's conversation over its context budget.
func (r *einoRuntime) summariseToolOutput(ctx context.Context, toolName, toolInput, rawOutput string) (string, error) {
	streamBlock := OpenAIStreamBlock(ctx, sessiondb.StreamBlockSummary, "")
	if streamBlock != nil {
		defer streamBlock.Close()
	}
	emitStream := EmitAIStreamToolProgress(ctx)
	if streamBlock != nil {
		emitStream = streamBlock.Emit
	}
	environment, err := r.agent.ServiceEnvironment()
	if err != nil {
		return "", fmt.Errorf("resolve AI service environment: %w", err)
	}
	content, err := subagent.New(r.agent.ProviderName(), r.agent.SummariseModelName(), environment).Run(ctx, subagent.Request{
		SystemPrompt:         summariserSystemPrompt,
		Prompt:               toolOutputSummaryPrompt(ctx, toolName, toolInput, rawOutput),
		EmitStream:           emitStream,
		DisableStreamFraming: true,
		FormatStreamChunk: func(text string) string {
			return text
		},
	})
	if err != nil {
		return "", err
	}
	return summariserPrefix + content, nil
}

func (r *copilotRuntime) summariseToolOutput(ctx context.Context, toolName, toolInput, rawOutput string) (string, error) {
	streamBlock := OpenAIStreamBlock(ctx, sessiondb.StreamBlockSummary, "")
	emit := EmitAIStreamToolProgress(ctx)
	if streamBlock != nil {
		defer streamBlock.Close()
		emit = streamBlock.Emit
	}
	content, err := r.run(ctx, []*schema.Message{
		schema.SystemMessage(summariserSystemPrompt),
		schema.UserMessage(toolOutputSummaryPrompt(ctx, toolName, toolInput, rawOutput)),
	}, r.agent.SummariseModelName(), nil, emit, nil, false)
	if err != nil {
		return "", err
	}
	return summariserPrefix + content, nil
}

func toolOutputSummaryPrompt(ctx context.Context, toolName, toolInput, rawOutput string) string {
	var prompt string
	if request := OriginalUserRequestFromContext(ctx); request != "" {
		prompt = fmt.Sprintf("Original user request:\n%s\n\n", request)
	}
	return prompt + fmt.Sprintf(
		"Tool name: %s\nTool input arguments (JSON):\n%s\n\nTool raw output:\n%s",
		toolName, toolInput, rawOutput,
	)
}
