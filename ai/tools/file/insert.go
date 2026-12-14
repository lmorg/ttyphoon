package filetools

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"text/template"

	"github.com/lmorg/ttyphoon/ai/agent"
	"github.com/lmorg/ttyphoon/ai/agent/aitypes"
	"github.com/lmorg/ttyphoon/debug"
	"github.com/lmorg/ttyphoon/types"
	"github.com/lmorg/ttyphoon/utils/markdownutil"
)

type InsertLines struct {
	agent   aitypes.Agent
	enabled bool
}

func init() {
	agent.ToolsAdd(&InsertLines{})
}

//go:embed insert_description.md
var insertLinesDescription string

//go:embed insert_auth_desc.md
var insertFileAuthDescription string

var insertFileAuthDescriptionTemplate = template.Must(template.New("insert-file-auth-description").Funcs(markdownutil.TemplateFuncMap()).Parse(insertFileAuthDescription))

func (t *InsertLines) New(agent aitypes.Agent) (aitypes.Tool, error) {
	return &InsertLines{agent: agent, enabled: true}, nil
}

func (t *InsertLines) Enabled() bool { return t.enabled }
func (t *InsertLines) Toggle()       { t.enabled = !t.enabled }

func (t *InsertLines) Name() string            { return "insertLines" }
func (t *InsertLines) RequiresWorkspace()      {}
func (t *InsertLines) Path() string            { return "internal" }
func (t *InsertLines) Description() string     { return insertLinesDescription }
func (t *InsertLines) InputType() reflect.Type { return reflect.TypeOf(insertLinesInputT{}) }
func (t *InsertLines) DefaultPermissions() aitypes.DefaultPermissions {
	return aitypes.DefaultPermissions{Invocation: "askPermission", Subagents: "deny"}
}

type insertT struct {
	Line int    `json:"line"`
	Text string `json:"text"`
}

type insertLinesInputT struct {
	File    string    `json:"file"`
	Inserts []insertT `json:"inserts"`
}

func (t *InsertLines) CallStructured(ctx context.Context, input any) (string, error) {
	request, ok := input.(*insertLinesInputT)
	if !ok || request == nil {
		return "", fmt.Errorf("insertLines received an invalid structured input %T", input)
	}
	return t.apply(ctx, request)
}

func (t *InsertLines) CallDescription(_ context.Context, input any) string {
	request, ok := input.(*insertLinesInputT)
	if !ok || request == nil {
		return "Tool received an invalid structured input"
	}

	var description bytes.Buffer
	if err := insertFileAuthDescriptionTemplate.Execute(&description, request); err != nil {
		return fmt.Sprintf("Unable to render description: %v", err)
	}
	return description.String()
}

func (t *InsertLines) apply(ctx context.Context, request *insertLinesInputT) (string, error) {
	debug.Log(request)
	if strings.TrimSpace(request.File) == "" {
		return "ERROR: 'file' is required", nil
	}
	if len(request.Inserts) == 0 {
		return "ERROR: 'inserts' must contain at least one insert", nil
	}

	filename, workspace, err := resolveWorkspacePathContext(ctx, t.agent, request.File)
	if err != nil {
		return t.fail(fmt.Sprintf("ERROR '%s': %s", request.File, err)), nil
	}

	t.agent.Renderer().DisplayNotification(types.NOTIFY_INFO, t.agent.ServiceName()+" inserting lines into file: "+request.File)

	info, err := workspace.Filesystem.Stat(filename)
	if err != nil {
		return t.fail(fmt.Sprintf("ERROR '%s': cannot open file, use writeFile to create new files: %s", request.File, err)), nil
	}
	if info.IsDir() {
		return t.fail(fmt.Sprintf("ERROR '%s': path is a directory", request.File)), nil
	}

	b, err := workspaceReadFile(ctx, workspace, filename)
	if err != nil {
		return t.fail(fmt.Sprintf("ERROR '%s': %s", request.File, err)), nil
	}

	updated, err := applyLineInserts(string(b), request.Inserts)
	if err != nil {
		return t.fail(fmt.Sprintf("ERROR '%s': %s", request.File, err)), nil
	}

	if workspace.Remote {
		err = workspaceWriteFile(workspace, filename, []byte(updated))
	} else {
		err = writeFileAtomic(filename, []byte(updated), info.Mode().Perm())
	}
	if err != nil {
		if workspace.Remote {
			message := fmt.Sprintf("ERROR '%s': remote save failed (file may be incomplete): %s", request.File, err)
			t.agent.Renderer().DisplayNotification(types.NOTIFY_ERROR, message)
			return message, nil
		}
		return t.fail(fmt.Sprintf("ERROR '%s': %s", request.File, err)), nil
	}

	result := fmt.Sprintf("INFO '%s': %d insert(s) applied successfully\n", request.File, len(request.Inserts))
	debug.Log(result)
	return result, nil
}

func (t *InsertLines) fail(message string) string {
	t.agent.Renderer().DisplayNotification(types.NOTIFY_ERROR, message)
	debug.Log(message)
	return message + "\nNo changes were written to disk.\n"
}

func (t *InsertLines) Observation(input, output string, err error) aitypes.ToolObservation {
	var request insertLinesInputT
	if json.Unmarshal([]byte(input), &request) != nil {
		return aitypes.ToolObservation{Tool: t.Name(), Status: "ok", Inputs: []string{input}}
	}
	return t.observation(&request, output, err)
}

func (t *InsertLines) ObservationStructured(input any, output string, err error) aitypes.ToolObservation {
	request, ok := input.(*insertLinesInputT)
	if !ok || request == nil {
		return aitypes.ToolObservation{Tool: t.Name(), Status: "error", Error: fmt.Sprintf("invalid structured input %T", input)}
	}
	return t.observation(request, output, err)
}

func (t *InsertLines) observation(request *insertLinesInputT, output string, err error) aitypes.ToolObservation {
	observation := aitypes.ToolObservation{Tool: t.Name(), Status: "ok"}
	if err != nil {
		observation.Status = "error"
		observation.Error = err.Error()
	}
	if request.File != "" {
		observation.FilesModified = []string{request.File}
	}
	observation.Counts = map[string]int{"inserts": len(request.Inserts)}
	if strings.Contains(output, "ERROR") {
		observation.Status = "error"
		observation.Error = output
	}
	return observation
}

// applyLineInserts applies every insert or none. Line numbers all address the
// original content, so inserts are applied bottom-up to keep them valid.
func applyLineInserts(content string, inserts []insertT) (string, error) {
	lines, trailingNewline := splitLines(content)

	order := make([]int, len(inserts))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool {
		if inserts[order[a]].Line != inserts[order[b]].Line {
			return inserts[order[a]].Line > inserts[order[b]].Line
		}
		return order[a] > order[b]
	})

	for _, i := range order {
		if inserts[i].Line < 0 || inserts[i].Line > len(lines) {
			return "", fmt.Errorf("insert %d: line %d is out of range, the file has %d lines", i+1, inserts[i].Line, len(lines))
		}

		newLines, _ := splitLines(inserts[i].Text)
		if len(newLines) == 0 {
			continue
		}

		expanded := make([]string, 0, len(lines)+len(newLines))
		expanded = append(expanded, lines[:inserts[i].Line]...)
		expanded = append(expanded, newLines...)
		expanded = append(expanded, lines[inserts[i].Line:]...)
		lines = expanded
	}

	updated := strings.Join(lines, "\n")
	if trailingNewline && updated != "" {
		updated += "\n"
	}
	return updated, nil
}

// splitLines reports whether content ended with a newline so the terminator can
// be restored without gaining or losing a blank final line.
func splitLines(content string) (lines []string, trailingNewline bool) {
	if content == "" {
		return nil, false
	}

	trailingNewline = strings.HasSuffix(content, "\n")
	if trailingNewline {
		content = content[:len(content)-1]
	}

	return strings.Split(content, "\n"), trailingNewline
}
