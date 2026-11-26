package ai

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"text/template"
	"time"

	"github.com/cloudwego/eino/schema"
	"github.com/lmorg/ttyphoon/ai/agent"
	"github.com/lmorg/ttyphoon/ai/agent/aitypes"
	"github.com/lmorg/ttyphoon/ai/agent/sessiondb"
	"github.com/lmorg/ttyphoon/ai/prompts"
	"github.com/lmorg/ttyphoon/ai/skills"
	"github.com/lmorg/ttyphoon/app"
	"github.com/lmorg/ttyphoon/config"
	"github.com/lmorg/ttyphoon/types"
	historymd "github.com/lmorg/ttyphoon/utils/history_md"
	"github.com/lmorg/ttyphoon/utils/imageattachment"
	runtime "github.com/lmorg/ttyphoon/utils/wailsruntime"
)

func ExplainCmdOutput(agt *agent.Agent) {
	sessionVariable, err := SessionInputVariable(agt)
	if err != nil {
		agt.Renderer().DisplayNotification(types.NOTIFY_ERROR, err.Error())
		return
	}
	params := &types.InputBoxWT{
		Options: types.InputBoxWTOptions{
			Title:           "Explain output",
			DraftKey:        AIWorkspaceDraftKey(agt),
			Placeholder:     "Optional",
			Multiline:       true,
			AllowImagePaste: true,
			Variables: []types.InputBoxWTVariables{
				agt.ListModelsInputVariable(),
				EffortInputVariable(),
				sessionVariable,
				SaveMarkdownToggle(false),
			},
		},

		OkFunc: func(v *types.InputBoxCallbackResultT) {
			if agt.Meta == nil {
				agt.Meta = &aitypes.Meta{}
			}
			agt.Meta.Variables = v.Variables

			agt.SetModelFromInputVariable(v.Variables)

			query := fmt.Sprintf("%s\n\n```\n%s\n```", v.String(), agt.Meta.CmdLine)
			query = strings.TrimSpace(query)
			images, err := prepareInputboxImages(agt, v.Images)
			if err != nil {
				agt.Renderer().DisplayNotification(types.NOTIFY_ERROR, err.Error())
				return
			}
			if err := ApplySessionInputVariable(agt, sessionVariable, v.Variables); err != nil {
				agt.Renderer().DisplayNotification(types.NOTIFY_ERROR, err.Error())
				return
			}
			askAI(agt, prompts.GetExplainCmdMessagesWithImages(agt, query, images), query)
		},
	}
	agt.Renderer().DisplayInputBoxW(params)
}

func ExplainDoc(agt *agent.Agent, filename, contents string, images []aitypes.ImageAttachment) {
	tile := agt.Renderer().ActiveTile()
	if tile == nil {
		return
	}
	sessionVariable, err := SessionInputVariable(agt)
	if err != nil {
		agt.Renderer().DisplayNotification(types.NOTIFY_ERROR, err.Error())
		return
	}

	agt.Meta = &aitypes.Meta{
		Pwd:         tile.Pwd(),
		CmdLine:     filename,
		OutputBlock: contents,
	}
	params := &types.InputBoxWT{
		Options: types.InputBoxWTOptions{
			Title:           "Ask AI about " + filename,
			DraftKey:        AIWorkspaceDraftKey(agt),
			Placeholder:     "Optional",
			Multiline:       true,
			AllowImagePaste: true,
			Variables: []types.InputBoxWTVariables{
				agt.ListModelsInputVariable(),
				EffortInputVariable(),
				sessionVariable,
				SaveMarkdownToggle(false),
			},
		},
		OkFunc: func(v *types.InputBoxCallbackResultT) {
			agt.Meta.Variables = v.Variables
			agt.SetModelFromInputVariable(v.Variables)
			pastedImages, err := prepareInputboxImages(agt, v.Images)
			if err != nil {
				agt.Renderer().DisplayNotification(types.NOTIFY_ERROR, err.Error())
				return
			}
			if err := ApplySessionInputVariable(agt, sessionVariable, v.Variables); err != nil {
				agt.Renderer().DisplayNotification(types.NOTIFY_ERROR, err.Error())
				return
			}
			attachments := append(append([]aitypes.ImageAttachment(nil), images...), pastedImages...)
			askAI(agt, prompts.GetExplainDocMessagesWithImages(agt, v.String(), attachments), v.String())
		},
	}
	agt.Renderer().DisplayInputBoxW(params)
}

const _STICKY_MESSAGE = "Asking %s...."

func AskAI(agt *agent.Agent, prompt string) {
	AskAIWithImages(agt, prompt, nil)
}

func AskAIWithImages(agt *agent.Agent, prompt string, images []aitypes.ImageAttachment) {
	go func() {
		attachments, err := prepareInputboxImages(agt, images)
		if err != nil {
			agt.Renderer().DisplayNotification(types.NOTIFY_ERROR, err.Error())
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), config.Config.Ai.RequestTimeoutDuration())
		defer cancel()
		sticky := agt.Renderer().DisplaySticky(
			types.NOTIFY_INFO,
			"Selecting skills for AI request....",
			func() {},
		)
		defer sticky.Close()
		messages := prompts.GetAskMessagesWithSkillSelectionAndImages(ctx, agt, prompt, attachments)
		askAI(agt, messages, prompt)
	}()
}

func prepareInputboxImages(agt *agent.Agent, images []aitypes.ImageAttachment) ([]aitypes.ImageAttachment, error) {
	stored, err := imageattachment.Store(images)
	if err != nil || len(stored) == 0 {
		return stored, err
	}
	if agt.Meta == nil {
		agt.Meta = &aitypes.Meta{}
	}
	for _, attachment := range stored {
		path := (&url.URL{Path: attachment.Path}).EscapedPath()
		agt.Meta.OutputBlock += fmt.Sprintf("\n\n![attached image](%s)", path)
	}
	return stored, nil
}

const SAVE_RESPONSE = "saveResponse"

const EFFORT_LEVEL = prompts.EffortVariableName

const (
	sessionVariableName = "ttyphoonSession"
	newSessionOption    = "New session"
)

func SessionInputVariable(agt *agent.Agent) (types.InputBoxWTVariables, error) {
	return sessionInputVariable(agt.Workspace())
}

func sessionInputVariable(workspace string) (types.InputBoxWTVariables, error) {
	state, err := sessiondb.GetFrontendState(workspace, 24)
	if err != nil {
		return types.InputBoxWTVariables{}, fmt.Errorf("cannot load AI sessions: %w", err)
	}

	var active string
	var other []string
	for _, session := range state.Sessions {
		label := fmt.Sprintf("%s (#%d)", session.Summary, session.TableID)
		if session.TableID == state.ActiveSessionID {
			active = label
		} else {
			other = append(other, label)
		}
	}
	if active == "" {
		return types.InputBoxWTVariables{}, fmt.Errorf("cannot find active AI session")
	}

	options := []string{active, "-", newSessionOption}
	if len(other) > 0 {
		options = append(options, "-")
		options = append(options, other...)
	}
	return types.InputBoxWTVariables{
		Name:        sessionVariableName,
		Label:       "Session",
		Description: "Choose an AI session, or start a new one when submitting this prompt.",
		Default:     active,
		Options:     options,
		Type:        "list",
	}, nil
}

func ApplySessionInputVariable(agt *agent.Agent, definition types.InputBoxWTVariables, variables map[string]any) error {
	return applySessionInputVariable(agt.Workspace(), definition, variables)
}

func applySessionInputVariable(workspace string, definition types.InputBoxWTVariables, variables map[string]any) error {
	selection, ok := variables[sessionVariableName].(string)
	if !ok || selection == "-" || !slices.Contains(definition.Options, selection) {
		return fmt.Errorf("invalid AI session selection")
	}

	if selection == newSessionOption {
		if sessiondb.GetActiveStreamIdentity(workspace).RunID != 0 {
			return fmt.Errorf("cannot create an AI session while a request is running")
		}
		_, err := sessiondb.CreateSession(workspace, "", 24)
		if err != nil {
			return fmt.Errorf("cannot create AI session: %w", err)
		}
		return nil
	}

	start := strings.LastIndex(selection, " (#")
	if start < 0 || !strings.HasSuffix(selection, ")") {
		return fmt.Errorf("invalid AI session selection %q", selection)
	}
	id, err := strconv.ParseInt(selection[start+3:len(selection)-1], 10, 64)
	if err != nil || id <= 0 {
		return fmt.Errorf("invalid AI session selection %q", selection)
	}
	if identity := sessiondb.GetActiveStreamIdentity(workspace); identity.RunID != 0 && identity.SessionID != id {
		return fmt.Errorf("cannot switch AI sessions while a request is running")
	}
	if _, err := sessiondb.SetActiveSession(workspace, id, 24); err != nil {
		return fmt.Errorf("cannot select AI session: %w", err)
	}
	return nil
}

func EffortInputVariable() types.InputBoxWTVariables {
	return types.InputBoxWTVariables{
		Name:        EFFORT_LEVEL,
		Label:       "Effort",
		Description: "Quick returns a focused pass; Thorough investigates alternatives and edge cases. This guides the agent but is not a time limit.",
		Default:     "Quick",
		Options:     []string{"Quick", "Balanced", "Thorough"},
		Type:        "list",
	}
}

func AIWorkspaceDraftKey(agt *agent.Agent) string {
	if agt == nil || agt.Workspace() == "" {
		return ""
	}
	return "ai-workspace:" + agt.Workspace()
}

func joinPromptMessages(messages []*schema.Message) string {
	if len(messages) == 0 {
		return ""
	}

	parts := make([]string, 0, len(messages))
	for i := range messages {
		if messages[i] == nil {
			continue
		}
		content := strings.TrimSpace(messages[i].Content)
		if content == "" {
			continue
		}
		parts = append(parts, fmt.Sprintf("[%s]\n%s", messages[i].Role, content))
	}

	return strings.Join(parts, "\n\n")
}

func askAI(agt *agent.Agent, promptMessages []*schema.Message, query string) {
	sticky := agt.Renderer().DisplaySticky(
		types.NOTIFY_INFO,
		fmt.Sprintf(_STICKY_MESSAGE, agt.ServiceName()),
		func() {},
	)

	go func() {
		defer func() {
			agt.SetSkillResourceDirectories(nil)
		}()

		startTime := time.Now()
		noteTime := startTime
		filenameCh := make(chan string, 1)
		saveResponse := true

		if len(agt.Meta.Variables) > 0 {
			if val, ok := agt.Meta.Variables[SAVE_RESPONSE]; ok {
				if b, ok := val.(bool); ok {
					saveResponse = b
				}
			}
		}

		if saveResponse {
			// Generate the note filename in parallel so it is ready when output is rendered.
			go func() {
				filenameCh <- buildAINoteFilename(agt, query, noteTime)
			}()
		}

		ctx, cancel := context.WithTimeout(context.Background(), config.Config.Ai.RequestTimeoutDuration())
		ctx = agent.WithOriginalUserRequest(ctx, query)
		sticky.UpdateCanceller(cancel)
		defer cancel()

		startAIJob(agt, query)

		result, err := agt.RunLLMWithMessageStream(ctx, promptMessages, nil)
		sticky.Close()
		status := aiPromptOutcome(err)
		if err != nil {
			agt.Renderer().DisplayNotification(types.NOTIFY_ERROR, err.Error())
			result = err.Error()
		}

		_, promptID, storeErr := sessiondb.AppendActiveSessionEntry(agt.Workspace(), query, agt.Meta.CmdLine, agt.Meta.OutputBlock, result)
		if storeErr != nil {
			agt.Renderer().DisplayNotification(types.NOTIFY_WARN, storeErr.Error())
		}

		emitAIFinalResponse(agt, result, promptID, status)
		finishAIJob(agt, status)

		endTime := time.Now()
		data := &historymd.TemplateFieldsT{
			AppName:      app.Name(),
			GroupName:    agt.Term().Tile().GroupName(),
			TileName:     agt.Term().Tile().Name(),
			TimeStart:    startTime.Format(historymd.FMT_DATE),
			TimeEnd:      endTime.Format(historymd.FMT_DATE),
			TimeDuration: endTime.Sub(startTime).String(),
			Pwd:          agt.Meta.Pwd,
			Agent:        agt.ServiceName(),
			Query:        query,
			FullPrompt:   joinPromptMessages(promptMessages),
			Output:       result,
		}

		var b []byte
		buf := bytes.NewBuffer(b)
		historymd.Ai(data, func(tmpl *template.Template, data *historymd.TemplateFieldsT) error {
			return tmpl.Execute(buf, data)
		})

		if saveResponse {
			filename := <-filenameCh
			agt.Renderer().NotesCreateAndOpen(filename, buf.String())
		}
	}()
}

func aiPromptOutcome(err error) string {
	if err == nil {
		return sessiondb.PromptStatusSuccess
	}
	if errors.Is(err, context.Canceled) {
		return sessiondb.PromptStatusCancelled
	}
	return sessiondb.PromptStatusFailed
}

func SaveMarkdownToggle(Default bool) types.InputBoxWTVariables {
	return types.InputBoxWTVariables{
		Name:        SAVE_RESPONSE,
		Label:       "Save response",
		Description: "Write output to disk?",
		Type:        "boolean",
		Default:     fmt.Sprintf("%v", Default),
	}
}

func startAIJob(agt *agent.Agent, title string) {
	sessiondb.WriteToSessionLog(sessiondb.SessionLogContext{
		Workspace:       agt.Workspace(),
		Query:           title,
		CommandLine:     agt.Meta.CmdLine,
		OutputBlock:     agt.Meta.OutputBlock,
		WorkspaceActive: agt.IsWorkspaceActive(),
		Emit: func(event string, payload any) {
			runtime.EventsEmit(agt.Renderer().GetWindowContext(), event, payload)
		},
	}, sessiondb.SESSION_LOG_START_JOB, title)
}

func emitAIFinalResponse(agt *agent.Agent, output string, promptID int64, status string) {
	sessiondb.WriteToSessionLog(sessiondb.SessionLogContext{
		Workspace:       agt.Workspace(),
		CommandLine:     agt.Meta.CmdLine,
		OutputBlock:     agt.Meta.OutputBlock,
		PromptID:        promptID,
		Status:          status,
		WorkspaceActive: agt.IsWorkspaceActive(),
		Emit: func(event string, payload any) {
			runtime.EventsEmit(agt.Renderer().GetWindowContext(), event, payload)
		},
	}, sessiondb.SESSION_LOG_FINALIZE_JOB, output)
}

func finishAIJob(agt *agent.Agent, status string) {
	sessiondb.WriteToSessionLog(sessiondb.SessionLogContext{
		Workspace:       agt.Workspace(),
		Status:          status,
		WorkspaceActive: agt.IsWorkspaceActive(),
		Emit: func(event string, payload any) {
			runtime.EventsEmit(agt.Renderer().GetWindowContext(), event, payload)
		},
	}, sessiondb.SESSION_LOG_FINISH_JOB, "")
}

func UriPrompt(agt *agent.Agent, prompt, tools string) {
	sessionVariable, err := SessionInputVariable(agt)
	if err != nil {
		agt.Renderer().DisplayNotification(types.NOTIFY_ERROR, err.Error())
		return
	}
	agt.Meta = &aitypes.Meta{}
	toolOptions := []string{""}
	if tools == "" {
		toolOptions[0] = "eg mcp(atlassian)"
	}
	agt.Renderer().DisplayInputBoxW(&types.InputBoxWT{
		Options: types.InputBoxWTOptions{
			Title:           "Invoke prompt from URI?",
			DraftKey:        AIWorkspaceDraftKey(agt),
			Multiline:       true,
			AllowImagePaste: true,
			Prefill:         prompt,
			Variables: []types.InputBoxWTVariables{
				{
					Name:        "tools",
					Label:       "Tools",
					Description: "Tools and MCP servers to use:\n",
					Default:     tools,
					Type:        "string",
					Options:     toolOptions,
				},
				agt.ListModelsInputVariable(),
				EffortInputVariable(),
				sessionVariable,
				SaveMarkdownToggle(false),
			},
		},
		OkFunc: func(v *types.InputBoxCallbackResultT) {
			if agt.Meta == nil {
				agt.Meta = &aitypes.Meta{}
			}
			agt.Meta.Variables = v.Variables

			agt.SetModelFromInputVariable(v.Variables)

			var selectedTools string
			raw, ok := v.Variables["tools"]
			if ok {
				selectedTools, _ = raw.(string)
			}

			parsedTools, err := skills.ParseTools(selectedTools)
			if err != nil {
				agt.Renderer().DisplayNotification(types.NOTIFY_ERROR, err.Error())
				return
			}
			err = agt.StartTools(parsedTools)
			if err != nil {
				agt.Renderer().DisplayNotification(types.NOTIFY_ERROR, err.Error())
				return
			}
			if err := ApplySessionInputVariable(agt, sessionVariable, v.Variables); err != nil {
				agt.Renderer().DisplayNotification(types.NOTIFY_ERROR, err.Error())
				return
			}
			AskAIWithImages(agt, v.String(), v.Images)
		},
	})
}
