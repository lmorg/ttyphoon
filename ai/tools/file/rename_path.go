package filetools

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/lmorg/ttyphoon/ai/agent"
	"github.com/lmorg/ttyphoon/ai/agent/aitypes"
	"github.com/lmorg/ttyphoon/types"
	"github.com/lmorg/ttyphoon/utils/markdownutil"
	"github.com/lmorg/ttyphoon/utils/notes"
)

type RenamePath struct {
	agent   aitypes.Agent
	enabled bool
}

func init() {
	agent.ToolsAdd(&RenamePath{})
}

func (t *RenamePath) New(agt aitypes.Agent) (aitypes.Tool, error) {
	return &RenamePath{agent: agt, enabled: true}, nil
}

func (t *RenamePath) Enabled() bool      { return t.enabled }
func (t *RenamePath) Toggle()            { t.enabled = !t.enabled }
func (t *RenamePath) Name() string       { return "renamePath" }
func (t *RenamePath) RequiresWorkspace() {}
func (t *RenamePath) Path() string       { return "internal" }
func (t *RenamePath) Description() string {
	return "Rename or move a regular file or directory inside the active project. Missing destination parents are created. Existing destinations, symlinks, and project-root renames are refused."
}
func (t *RenamePath) DefaultPermissions() aitypes.DefaultPermissions {
	return aitypes.DefaultPermissions{Invocation: "askPermission", Subagents: "deny"}
}

type renamePathInputT struct {
	Source      string `json:"source"`
	Destination string `json:"destination"`
}

func (t *RenamePath) InputType() reflect.Type { return reflect.TypeOf(renamePathInputT{}) }

func (t *RenamePath) CallStructured(ctx context.Context, input any) (string, error) {
	request, ok := input.(*renamePathInputT)
	if !ok || request == nil {
		return "", fmt.Errorf("renamePath received an invalid structured input %T", input)
	}
	return t.renameContext(ctx, request.Source, request.Destination)
}

func (t *RenamePath) CallDescription(ctx context.Context, input any) string {
	request, ok := input.(*renamePathInputT)
	if !ok || request == nil {
		return "Tool received an invalid structured input"
	}
	workspace, err := workspaceContext(ctx, t.agent)
	if err != nil {
		return "Rename path: workspace resolution failed: " + markdownutil.EscapeMarkdownText(err.Error())
	}
	source, sourceErr := resolveCapturedWorkspacePath(workspace, request.Source)
	destination, destinationErr := resolveCapturedWorkspacePath(workspace, request.Destination)
	if sourceErr != nil || destinationErr != nil {
		return fmt.Sprintf("Rename path\nSource: %s\nDestination: %s\nPath resolution failed: %s",
			markdownutil.EscapeMarkdownText(request.Source),
			markdownutil.EscapeMarkdownText(request.Destination),
			markdownutil.EscapeMarkdownText(errorsJoin(sourceErr, destinationErr)))
	}
	if workspace.Remote {
		return fmt.Sprintf("Rename/move remote path\nSource: %s\nDestination: %s\nRemote destination must not exist; execution is read-only until approval",
			markdownutil.EscapeMarkdownText(request.Source),
			markdownutil.EscapeMarkdownText(request.Destination))
	}
	status := "Destination does not exist"
	if _, err := workspace.Filesystem.Lstat(destination); err == nil {
		status = "Destination already exists; rename will be refused"
	} else if os.IsNotExist(err) {
		parent := workspaceDirName(workspace, destination)
		if _, parentErr := workspace.Filesystem.Stat(parent); os.IsNotExist(parentErr) {
			status = "Destination and missing parent directories will be created"
		} else {
			status = "Destination parent already exists; destination will be created"
		}
	} else {
		status = "Cannot inspect destination: " + err.Error()
	}
	return fmt.Sprintf("Rename/move path\nSource: %s\nDestination: %s\n%s",
		markdownutil.EscapeMarkdownText(source),
		markdownutil.EscapeMarkdownText(destination),
		markdownutil.EscapeMarkdownText(status))
}

func (t *RenamePath) rename(sourcePath, destinationPath string) (string, error) {
	return t.renameContext(context.Background(), sourcePath, destinationPath)
}

func (t *RenamePath) renameContext(ctx context.Context, sourcePath, destinationPath string) (string, error) {
	source, sourceWorkspace, err := resolveWorkspacePathContext(ctx, t.agent, sourcePath)
	if err != nil {
		return "ERROR resolving source: " + err.Error(), nil
	}
	destinationWorkspace := sourceWorkspace
	destination, err := resolveCapturedWorkspacePath(sourceWorkspace, destinationPath)
	if err != nil {
		return "ERROR resolving destination: " + err.Error(), nil
	}
	if source == destination {
		return "INFO: source and destination are the same; no changes made", nil
	}
	if isCapturedProjectRoot(sourceWorkspace, source) {
		return "ERROR: refusing to rename the project root", nil
	}
	sourceInfo, err := sourceWorkspace.Filesystem.Lstat(source)
	if err != nil {
		return fmt.Sprintf("ERROR inspecting source %q: %v", source, err), nil
	}
	if sourceInfo.Mode()&os.ModeSymlink != 0 {
		return "ERROR: refusing to rename a symlink", nil
	}
	if !sourceInfo.Mode().IsRegular() && !sourceInfo.IsDir() {
		return "ERROR: source must be a regular file or directory", nil
	}
	if _, err := destinationWorkspace.Filesystem.Lstat(destination); err == nil {
		return fmt.Sprintf("ERROR: destination already exists: %s", destination), nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Sprintf("ERROR inspecting destination %q: %v", destination, err), nil
	}
	if sourceInfo.IsDir() && !sourceWorkspace.Remote {
		if err := destinationInsideDirectory(source, filepath.Dir(destination)); err != nil {
			return "ERROR: " + err.Error(), nil
		}
	} else if sourceInfo.IsDir() && strings.HasPrefix(destination, strings.TrimRight(source, "/")+"/") {
		return "ERROR: cannot move a directory into itself", nil
	}
	if err := destinationWorkspace.Filesystem.MkdirAll(workspaceDirName(destinationWorkspace, destination)); err != nil {
		return fmt.Sprintf("ERROR creating destination parent directory: %v", err), nil
	}
	if _, err := destinationWorkspace.Filesystem.Lstat(destination); err == nil {
		return fmt.Sprintf("ERROR: destination already exists: %s", destination), nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Sprintf("ERROR inspecting destination %q: %v", destination, err), nil
	}
	if err := sourceWorkspace.Filesystem.Rename(source, destination); err != nil {
		return fmt.Sprintf("ERROR renaming %q to %q (outcome may be unknown): %v", source, destination, err), nil
	}
	if !sourceWorkspace.Remote {
		notes.NotifyFileChanges(source, destination)
	}
	t.agent.Renderer().DisplayNotification(types.NOTIFY_INFO, t.agent.ServiceName()+" renamed path: "+source+" -> "+destination)
	return fmt.Sprintf("INFO: renamed %s to %s", source, destination), nil
}

func destinationInsideDirectory(sourceDirectory, destinationParent string) error {
	sourceRoot, err := filepath.EvalSymlinks(sourceDirectory)
	if err != nil {
		return fmt.Errorf("resolve source directory: %w", err)
	}
	resolvedParent, err := resolveExistingPrefix(destinationParent)
	if err != nil {
		return fmt.Errorf("resolve destination parent: %w", err)
	}
	relative, err := filepath.Rel(sourceRoot, resolvedParent)
	if err != nil {
		return fmt.Errorf("compare source and destination paths: %w", err)
	}
	if relative == "." || (relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))) {
		return fmt.Errorf("cannot move a directory into itself")
	}
	return nil
}

func errorsJoin(first, second error) string {
	if first != nil && second != nil {
		return first.Error() + "; " + second.Error()
	}
	if first != nil {
		return first.Error()
	}
	if second != nil {
		return second.Error()
	}
	return "unknown path error"
}

func (t *RenamePath) ObservationStructured(input any, output string, err error) aitypes.ToolObservation {
	request, ok := input.(*renamePathInputT)
	if !ok || request == nil {
		return aitypes.ToolObservation{Tool: t.Name(), Status: "error", Error: fmt.Sprintf("invalid input %T", input)}
	}
	observation := aitypes.ToolObservation{Tool: t.Name(), Status: "ok", FilesModified: []string{request.Source, request.Destination}}
	if err != nil {
		observation.Status = "error"
		observation.Error = err.Error()
	} else if strings.HasPrefix(output, "ERROR:") {
		observation.Status = "error"
		observation.Error = output
	}
	return observation
}
