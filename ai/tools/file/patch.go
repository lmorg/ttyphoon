package filetools

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"text/template"

	"github.com/lmorg/ttyphoon/ai/agent"
	"github.com/lmorg/ttyphoon/ai/agent/aitypes"
	"github.com/lmorg/ttyphoon/debug"
	"github.com/lmorg/ttyphoon/types"
	"github.com/lmorg/ttyphoon/utils/markdownutil"
	"github.com/lmorg/ttyphoon/utils/notes"
)

type PatchFile struct {
	agent   aitypes.Agent
	enabled bool
}

func init() {
	agent.ToolsAdd(&PatchFile{})
}

//go:embed patch_description.md
var patchFileDescription string

//go:embed patch_auth_desc.md
var patchFileAuthDescription string

var patchFileAuthDescriptionTemplate = template.Must(template.New("patch-file-auth-description").Funcs(markdownutil.TemplateFuncMap()).Parse(patchFileAuthDescription))

func (t *PatchFile) New(agent aitypes.Agent) (aitypes.Tool, error) {
	return &PatchFile{agent: agent, enabled: true}, nil
}

func (t *PatchFile) Enabled() bool { return t.enabled }
func (t *PatchFile) Toggle()       { t.enabled = !t.enabled }

func (t *PatchFile) Name() string            { return "patchFile" }
func (t *PatchFile) RequiresWorkspace()      {}
func (t *PatchFile) Path() string            { return "internal" }
func (t *PatchFile) Description() string     { return patchFileDescription }
func (t *PatchFile) InputType() reflect.Type { return reflect.TypeOf(patchInputT{}) }
func (t *PatchFile) DefaultPermissions() aitypes.DefaultPermissions {
	return aitypes.DefaultPermissions{Invocation: "askPermission", Subagents: "deny"}
}

type patchEditT struct {
	Old string `json:"old"`
	New string `json:"new"`
}

type patchInputT struct {
	File  string       `json:"file"`
	Edits []patchEditT `json:"edits"`
}

func (t *PatchFile) CallStructured(ctx context.Context, input any) (string, error) {
	patch, ok := input.(*patchInputT)
	if !ok || patch == nil {
		return "", fmt.Errorf("patchFile received an invalid structured input %T", input)
	}
	return t.apply(ctx, patch)
}

func (t *PatchFile) CallDescription(_ context.Context, input any) string {
	patch, ok := input.(*patchInputT)
	if !ok || patch == nil {
		return "Tool received an invalid structured input"
	}

	var description bytes.Buffer
	if err := patchFileAuthDescriptionTemplate.Execute(&description, patch); err != nil {
		return fmt.Sprintf("Unable to render description: %v", err)
	}
	return description.String()
}

func (t *PatchFile) apply(ctx context.Context, patch *patchInputT) (string, error) {
	debug.Log(patch)
	if strings.TrimSpace(patch.File) == "" {
		return "ERROR: 'file' is required", nil
	}
	if len(patch.Edits) == 0 {
		return "ERROR: 'edits' must contain at least one edit", nil
	}

	filename, workspace, err := resolveWorkspacePathContext(ctx, t.agent, patch.File)
	if err != nil {
		return t.fail(fmt.Sprintf("ERROR '%s': %s", patch.File, err)), nil
	}

	t.agent.Renderer().DisplayNotification(types.NOTIFY_INFO, t.agent.ServiceName()+" patching file: "+patch.File)

	info, err := workspace.Filesystem.Stat(filename)
	if err != nil {
		return t.fail(fmt.Sprintf("ERROR '%s': cannot open file for patching, use writeFile to create new files: %s", patch.File, err)), nil
	}
	if info.IsDir() {
		return t.fail(fmt.Sprintf("ERROR '%s': path is a directory", patch.File)), nil
	}

	b, err := workspaceReadFile(ctx, workspace, filename)
	if err != nil {
		return t.fail(fmt.Sprintf("ERROR '%s': %s", patch.File, err)), nil
	}

	patched, err := applyPatchEdits(string(b), patch.Edits)
	if err != nil {
		return t.fail(fmt.Sprintf("ERROR '%s': %s", patch.File, err)), nil
	}

	if workspace.Remote {
		err = workspaceWriteFile(workspace, filename, []byte(patched))
	} else {
		err = writeFileAtomic(filename, []byte(patched), info.Mode().Perm())
	}
	if err != nil {
		if workspace.Remote {
			message := fmt.Sprintf("ERROR '%s': remote save failed (file may be incomplete): %s", patch.File, err)
			t.agent.Renderer().DisplayNotification(types.NOTIFY_ERROR, message)
			return message, nil
		}
		return t.fail(fmt.Sprintf("ERROR '%s': %s", patch.File, err)), nil
	}

	result := fmt.Sprintf("INFO '%s': %d edit(s) applied successfully\n", patch.File, len(patch.Edits))
	debug.Log(result)
	return result, nil
}

func (t *PatchFile) fail(message string) string {
	t.agent.Renderer().DisplayNotification(types.NOTIFY_ERROR, message)
	debug.Log(message)
	return message + "\nNo changes were written to disk.\n"
}

func (t *PatchFile) Observation(input, output string, err error) aitypes.ToolObservation {
	var patch patchInputT
	if json.Unmarshal([]byte(input), &patch) != nil {
		return aitypes.ToolObservation{Tool: t.Name(), Status: "ok", Inputs: []string{input}}
	}
	return t.observation(&patch, output, err)
}

func (t *PatchFile) ObservationStructured(input any, output string, err error) aitypes.ToolObservation {
	patch, ok := input.(*patchInputT)
	if !ok || patch == nil {
		return aitypes.ToolObservation{Tool: t.Name(), Status: "error", Error: fmt.Sprintf("invalid structured input %T", input)}
	}
	return t.observation(patch, output, err)
}

func (t *PatchFile) observation(patch *patchInputT, output string, err error) aitypes.ToolObservation {
	observation := aitypes.ToolObservation{Tool: t.Name(), Status: "ok"}
	if err != nil {
		observation.Status = "error"
		observation.Error = err.Error()
	}
	if patch.File != "" {
		observation.FilesModified = []string{patch.File}
	}
	observation.Counts = map[string]int{"edits": len(patch.Edits)}
	if strings.Contains(output, "ERROR") {
		observation.Status = "error"
		observation.Error = output
	}
	return observation
}

// applyPatchEdits applies every edit or none: each `old` must match exactly
// once against the result of the preceding edits.
func applyPatchEdits(content string, edits []patchEditT) (string, error) {
	for i, edit := range edits {
		if edit.Old == "" {
			return "", fmt.Errorf("edit %d: 'old' cannot be empty", i+1)
		}

		switch count := strings.Count(content, edit.Old); count {
		case 1:
			content = strings.Replace(content, edit.Old, edit.New, 1)
		case 0:
			return "", fmt.Errorf("edit %d: 'old' text was not found; it must match the file exactly, including whitespace and indentation", i+1)
		default:
			return "", fmt.Errorf("edit %d: 'old' text matched %d locations; include more surrounding context to make it unique", i+1, count)
		}
	}

	return content, nil
}

func writeFileAtomic(filename string, data []byte, perm os.FileMode) error {
	dir, base := filepath.Split(filename)

	f, err := os.CreateTemp(dir, "."+base+".patch-*")
	if err != nil {
		return err
	}
	tmpName := f.Name()

	defer func() {
		_ = f.Close()
		_ = os.Remove(tmpName)
	}()

	if _, err = f.Write(data); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Chmod(tmpName, perm); err != nil {
		return err
	}

	if err := os.Rename(tmpName, filename); err != nil {
		return err
	}
	notes.NotifyFileChanges(filename)
	return nil
}
