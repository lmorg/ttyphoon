package filetools

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/lmorg/ttyphoon/ai/agent"
	"github.com/lmorg/ttyphoon/ai/agent/aitypes"
	"github.com/lmorg/ttyphoon/config"
	"github.com/lmorg/ttyphoon/types"
	"github.com/lmorg/ttyphoon/utils/find"
)

type Directory struct {
	agent   aitypes.Agent
	enabled bool
	exclude []string
}

func init() {
	agent.ToolsAdd(&Directory{})
}

//go:embed directory_description.md
var directoryDescription string

func (t Directory) New(agent aitypes.Agent) (aitypes.Tool, error) {
	exclude := make([]string, len(config.Config.Notes.ExcludeDirectories))
	i := 0
	for s := range config.Config.Notes.ExcludeDirectories {
		exclude[i] = s
		i++
	}

	return &Directory{
		agent:   agent,
		exclude: exclude,
		enabled: true,
	}, nil
}

func (t *Directory) Enabled() bool { return t.enabled }
func (t *Directory) Toggle()       { t.enabled = !t.enabled }

func (t *Directory) Name() string       { return "readDirectory" }
func (t *Directory) RequiresWorkspace() {}
func (t *Directory) Path() string       { return "internal" }
func (t *Directory) DefaultPermissions() aitypes.DefaultPermissions {
	return aitypes.DefaultPermissions{Invocation: "alwaysAllow", Subagents: "allow"}
}
func (t *Directory) Description() string {
	return directoryDescription
}

func (t *Directory) InputType() reflect.Type { return reflect.TypeOf(directoryInputT{}) }

type file struct {
	Name  string
	IsDir bool
}

type directoryInputT struct {
	Filter string `json:"filter,omitempty"`
}

func (t *Directory) CallStructured(ctx context.Context, input any) (string, error) {
	request, ok := input.(*directoryInputT)
	if !ok || request == nil {
		return "", fmt.Errorf("readDirectory received an invalid structured input %T", input)
	}
	return t.callFilter(ctx, request.Filter)
}

func (t *Directory) callFilter(ctx context.Context, input string) (response string, err error) {
	workspace, workspaceErr := workspaceContext(ctx, t.agent)
	if workspaceErr != nil {
		return "", workspaceErr
	}
	pathname := workspace.ProjectRoot
	if strings.TrimSpace(pathname) == "" {
		return "", fmt.Errorf("project root is unavailable for the active terminal pane")
	}
	if workspace.Remote {
		if err := checkRemoteWorkspacePath(workspace, pathname); err != nil {
			return "", err
		}
	}

	t.agent.Renderer().DisplayNotification(types.NOTIFY_INFO, t.agent.ServiceName()+" is querying directory: "+pathname)

	match, err := find.New(input)
	if err != nil {
		return fmt.Sprintf("ERROR: %v", err), nil
	}

	var files []file
	settings := config.DirectorySettings()
	entriesSeen := 0
	pending := []string{pathname}
	for len(pending) > 0 {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		dir := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		entries, readErr := workspace.Filesystem.ReadDir(dir)
		if readErr != nil {
			return "", fmt.Errorf("read directory %q: %w", dir, readErr)
		}
		for _, entry := range entries {
			if entriesSeen >= settings.MaxEntries {
				return "", fmt.Errorf("directory entry limit reached (%d)", settings.MaxEntries)
			}
			entriesSeen++
			if name := entry.Name(); name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\x00") {
				return "", fmt.Errorf("invalid directory entry %q", name)
			}
			if entry.IsDir() && slices.Contains(t.exclude, entry.Name()) {
				continue
			}
			absolute := workspaceJoin(workspace, dir, entry.Name())
			if match.MatchString(absolute) {
				name := workspaceRelative(workspace, pathname, absolute)
				files = append(files, file{Name: name, IsDir: entry.IsDir()})
			}
			if entry.IsDir() {
				pending = append(pending, absolute)
			}
		}
	}

	b, err := json.Marshal(&files)
	if err != nil {
		return fmt.Sprintf("Error: %v", err), nil
	}
	return string(b), nil
}

func (t *Directory) Observation(input, output string, err error) aitypes.ToolObservation {
	return t.observation(input, output, err)
}

func (t *Directory) ObservationStructured(input any, output string, err error) aitypes.ToolObservation {
	filter, ok := input.(*string)
	if !ok || filter == nil {
		return aitypes.ToolObservation{Tool: t.Name(), Status: "error", Error: fmt.Sprintf("invalid structured input %T", input)}
	}
	return t.observation(*filter, output, err)
}

func (t *Directory) observation(input, output string, err error) aitypes.ToolObservation {
	observation := aitypes.ToolObservation{Tool: t.Name(), Status: "ok", DirectoriesListed: []string{t.agent.ProjectRoot()}}
	if input != "" {
		observation.Inputs = []string{input}
	}
	if err != nil {
		observation.Status = "error"
		observation.Error = err.Error()
		return observation
	}

	var files []file
	if json.Unmarshal([]byte(output), &files) == nil {
		observation.Counts = map[string]int{"matches": len(files)}
	}
	return observation
}
