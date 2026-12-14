package filetools

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"text/template"

	"github.com/lmorg/ttyphoon/ai/agent"
	"github.com/lmorg/ttyphoon/ai/agent/aitypes"
	"github.com/lmorg/ttyphoon/debug"
	"github.com/lmorg/ttyphoon/types"
	"github.com/lmorg/ttyphoon/utils/markdownutil"
	"github.com/lmorg/ttyphoon/utils/notes"
	"golang.org/x/tools/txtar"
)

type Write struct {
	agent   aitypes.Agent
	enabled bool
}

func init() {
	agent.ToolsAdd(&Write{})
}

//go:embed write_description.md
var writeFileDescription string

//go:embed write_auth_desc.md
var writeFileAuthDescription string

var writeFileAuthDescriptionTemplate = template.Must(template.New("write-file-auth-description").Funcs(markdownutil.TemplateFuncMap()).Parse(writeFileAuthDescription))

func (t *Write) New(agent aitypes.Agent) (aitypes.Tool, error) {
	return &Write{agent: agent, enabled: true}, nil
}

func (t *Write) Enabled() bool { return t.enabled }
func (t *Write) Toggle()       { t.enabled = !t.enabled }

func (t *Write) Name() string       { return "writeFile" }
func (t *Write) RequiresWorkspace() {}
func (t *Write) Path() string       { return "internal" }
func (t *Write) DefaultPermissions() aitypes.DefaultPermissions {
	return aitypes.DefaultPermissions{Invocation: "askPermission", Subagents: "deny"}
}

type writeFileInputT struct {
	Archive string `json:"archive"`
}

func (t *Write) Description() string {
	return writeFileDescription
}

func (t *Write) InputType() reflect.Type { return reflect.TypeOf(writeFileInputT{}) }

func (t *Write) CallStructured(ctx context.Context, input any) (string, error) {
	request, ok := input.(*writeFileInputT)
	if !ok || request == nil {
		return "", fmt.Errorf("writeFile received an invalid structured input %T", input)
	}
	return t.writeFiles(ctx, request.Archive)
}

func (t *Write) CallDescription(ctx context.Context, input any) string {
	request, ok := input.(*writeFileInputT)
	if !ok || request == nil {
		return "Tool received an invalid structured input"
	}

	arc := txtar.Parse([]byte(request.Archive))
	workspace, workspaceErr := workspaceContext(ctx, t.agent)
	descriptionInput := writeFileAuthDescriptionInput{Files: make([]writeFileAuthDescriptionEntry, 0, len(arc.Files))}
	for _, file := range arc.Files {
		entry := writeFileAuthDescriptionEntry{Name: file.Name, Content: string(file.Data)}
		var filename string
		err := workspaceErr
		if err == nil {
			filename, err = resolveCapturedWorkspacePath(workspace, file.Name)
		}
		if err != nil {
			entry.PathError = "Path cannot be resolved: " + err.Error()
		} else {
			_, statErr := workspace.Filesystem.Stat(workspaceDirName(workspace, filename))
			entry.CreatesDirectories = errors.Is(statErr, os.ErrNotExist)
			if statErr != nil && !entry.CreatesDirectories {
				entry.PathError = "Parent directory cannot be inspected: " + statErr.Error()
			}
		}
		descriptionInput.Files = append(descriptionInput.Files, entry)
	}

	var description bytes.Buffer
	if err := writeFileAuthDescriptionTemplate.Execute(&description, descriptionInput); err != nil {
		return fmt.Sprintf("Unable to render description: %v", err)
	}
	return description.String()
}

func (t *Write) ObservationStructured(input any, output string, err error) aitypes.ToolObservation {
	request, ok := input.(*writeFileInputT)
	if !ok || request == nil {
		return aitypes.ToolObservation{Tool: t.Name(), Status: "error", Error: fmt.Sprintf("invalid structured input %T", input)}
	}
	return t.observation(request.Archive, output, err)
}

func (t *Write) writeFiles(ctx context.Context, input string) (string, error) {
	debug.Log(input)

	var result string

	arc := txtar.Parse([]byte(input))
	workspace, err := workspaceContext(ctx, t.agent)
	if err != nil {
		return "", err
	}
	for i := range arc.Files {
		filename, err := resolveCapturedWorkspacePath(workspace, arc.Files[i].Name)
		if err != nil {
			result += fmt.Sprintf("ERROR '%s': %s\n", arc.Files[i].Name, err)
			continue
		}

		t.agent.Renderer().DisplayNotification(types.NOTIFY_INFO, t.agent.ServiceName()+" writing file: "+filename)
		if err := workspace.Filesystem.MkdirAll(workspaceDirName(workspace, filename)); err != nil {
			t.agent.Renderer().DisplayNotification(types.NOTIFY_ERROR, err.Error())
			result += fmt.Sprintf("ERROR '%s': %s\n", filename, err)
			continue
		}

		f, err := workspace.Filesystem.OpenFile(filename, os.O_CREATE|os.O_WRONLY|os.O_TRUNC)
		if err != nil {
			t.agent.Renderer().DisplayNotification(types.NOTIFY_ERROR, err.Error())
			result += fmt.Sprintf("ERROR '%s': %s\n", filename, err)
			continue
		}
		n, writeErr := f.Write(arc.Files[i].Data)
		if writeErr == nil && n != len(arc.Files[i].Data) {
			writeErr = io.ErrShortWrite
		}
		err = errors.Join(writeErr, f.Close())
		if err != nil {
			t.agent.Renderer().DisplayNotification(types.NOTIFY_ERROR, err.Error())
			result += fmt.Sprintf("ERROR '%s' (file may be incomplete): %s\n", filename, err)
			continue
		}
		if err == nil && !workspace.Remote {
			notes.NotifyFileChanges(filename)
		}

		result += fmt.Sprintf("INFO '%s': file written successfully\n", filename)
	}

	debug.Log(result)
	return result, nil
}

type writeFileAuthDescriptionInput struct {
	Files []writeFileAuthDescriptionEntry
}

type writeFileAuthDescriptionEntry struct {
	Name               string
	Content            string
	CreatesDirectories bool
	PathError          string
}

func (t *Write) Observation(input, output string, err error) aitypes.ToolObservation {
	return t.observation(input, output, err)
}

func (t *Write) observation(input, output string, err error) aitypes.ToolObservation {
	observation := aitypes.ToolObservation{Tool: t.Name(), Status: "ok"}
	if err != nil {
		observation.Status = "error"
		observation.Error = err.Error()
		return observation
	}
	arc := txtar.Parse([]byte(input))
	files := make([]string, 0, len(arc.Files))
	for _, file := range arc.Files {
		files = append(files, file.Name)
	}
	observation.FilesModified = files
	observation.Counts = map[string]int{"files": len(files), "bytes": len(input)}
	return observation
}
