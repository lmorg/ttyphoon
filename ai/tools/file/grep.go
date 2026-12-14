package filetools

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"reflect"
	"regexp"
	"strings"
	"sync"

	"github.com/lmorg/ttyphoon/ai/agent"
	"github.com/lmorg/ttyphoon/ai/agent/aitypes"
	"github.com/lmorg/ttyphoon/config"
	"github.com/lmorg/ttyphoon/utils/find"
	"github.com/lmorg/ttyphoon/utils/grep"
)

type Grep struct {
	agent         aitypes.Agent
	enabled       bool
	cacheMu       sync.RWMutex
	cache         [][]*grep.Result
	cacheRoot     string
	cacheLocation string
	cacheRemote   bool
}

func init() {
	agent.ToolsAdd(&Grep{})
}

//go:embed grep_description.md
var grepDescription string

//If any context line is > 100 characters then that line is cropped to 99 and appended with "…"

func (t *Grep) New(agent aitypes.Agent) (aitypes.Tool, error) {
	return &Grep{agent: agent, enabled: true}, nil
}

func (t *Grep) Enabled() bool { return t.enabled }
func (t *Grep) Toggle()       { t.enabled = !t.enabled }

func (t *Grep) Name() string            { return "grep" }
func (t *Grep) RequiresWorkspace()      {}
func (t *Grep) Path() string            { return "internal" }
func (t *Grep) Description() string     { return grepDescription }
func (t *Grep) InputType() reflect.Type { return reflect.TypeOf(grepInputT{}) }
func (t *Grep) DefaultPermissions() aitypes.DefaultPermissions {
	return aitypes.DefaultPermissions{Invocation: "alwaysAllow", Subagents: "allow"}
}

type grepInputT struct {
	Query   string            `json:"query,omitempty"`
	Options grepOptionsInputT `json:"options,omitempty"`
	Page    int               `json:"page,omitempty"`
}

type grepOptionsInputT struct {
	CaseSensitive bool   `json:"caseSensitive,omitempty"`
	Regex         bool   `json:"regex,omitempty"`
	WholeWord     bool   `json:"wholeWord,omitempty"`
	FileFilter    string `json:"fileFilter,omitempty"`
}

func (o grepOptionsInputT) grepOptions() grep.Options {
	return grep.Options{
		CaseSensitive: o.CaseSensitive,
		Regex:         o.Regex,
		WholeWord:     o.WholeWord,
		FileFilter:    o.FileFilter,
	}
}

type grepReturnT struct {
	Results    []*grep.Result `json:"results"`
	PageCount  int            `json:"pageCount"`
	PageNumber int            `json:"pageNumber"`
	Error      string         `json:"error"`
}

func (t *Grep) CallStructured(ctx context.Context, input any) (string, error) {
	inputT, ok := input.(*grepInputT)
	if !ok || inputT == nil {
		return "", fmt.Errorf("grep received an invalid structured input %T", input)
	}
	return t.callInput(ctx, inputT)
}

func (t *Grep) callInput(ctx context.Context, inputT *grepInputT) (response string, err error) {
	var returnT *grepReturnT

	if inputT.Query != "" {
		returnT = t.newSearch(ctx, inputT)
	} else {
		returnT = t.getPageContext(ctx, inputT)
	}

	b, err := json.Marshal(returnT)
	return string(b), err
}

func (t *Grep) newSearch(ctx context.Context, input *grepInputT) *grepReturnT {
	t.cacheMu.Lock()
	t.cache, t.cacheRoot, t.cacheLocation = nil, "", ""
	t.cacheRemote = false
	t.cacheMu.Unlock()
	workspace, err := workspaceContext(ctx, t.agent)
	if err != nil {
		return &grepReturnT{Error: err.Error()}
	}
	root := workspace.ProjectRoot
	if workspace.Remote {
		if err := checkRemoteWorkspacePath(workspace, root); err != nil {
			return &grepReturnT{Error: err.Error()}
		}
	}
	cache, searchErr := t.filesystemSearch(ctx, workspace, root, input)
	if searchErr != nil {
		return &grepReturnT{Error: searchErr.Error()}
	}
	t.cacheMu.Lock()
	t.cache = cache
	t.cacheRoot = root
	t.cacheLocation = workspace.Location
	t.cacheRemote = workspace.Remote
	t.cacheMu.Unlock()
	if len(cache) == 0 {
		return &grepReturnT{PageNumber: 1, Results: []*grep.Result{}}
	}
	return &grepReturnT{PageCount: len(cache), PageNumber: 1, Results: cache[0]}
}

func (t *Grep) filesystemSearch(ctx context.Context, workspace *aitypes.WorkspaceContext, root string, input *grepInputT) ([][]*grep.Result, error) {
	query := strings.TrimSpace(input.Query)
	if query == "" {
		return nil, nil
	}
	pattern := query
	if !input.Options.Regex {
		pattern = regexp.QuoteMeta(query)
	}
	if input.Options.WholeWord {
		pattern = `\b(?:` + pattern + `)\b`
	}
	flags := ""
	if !input.Options.CaseSensitive {
		flags = "(?i)"
	}
	re, err := regexp.Compile(flags + pattern)
	if err != nil {
		return nil, err
	}
	filter, err := find.New(input.Options.FileFilter)
	if err != nil {
		return nil, fmt.Errorf("invalid file filter: %w", err)
	}
	results := make([]*grep.Result, 0)
	settings := config.SearchSettings()
	maxFileBytes := settings.MaxFileSizeMB * 1024 * 1024
	maxLineBytes := int(settings.MaxLineSizeMB * 1024 * 1024)
	pending := []string{root}
	entriesSeen := 0
	for len(pending) > 0 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		dir := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		entries, err := workspace.Filesystem.ReadDir(dir)
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			if entriesSeen >= settings.MaxEntries {
				return nil, fmt.Errorf("grep entry limit reached (%d)", settings.MaxEntries)
			}
			entriesSeen++
			name := entry.Name()
			if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\x00") {
				return nil, fmt.Errorf("invalid remote directory entry %q", name)
			}
			absolute := workspaceJoin(workspace, dir, name)
			if entry.IsDir() {
				if !config.Config.Notes.ExcludeDirectories[name] {
					pending = append(pending, absolute)
				}
				continue
			}
			if entry.Type()&fs.ModeSymlink != 0 || name == ".DS_Store" {
				continue
			}
			if filter != nil && input.Options.FileFilter != "" && !filter.MatchString(absolute) {
				continue
			}
			f, err := workspace.Filesystem.OpenFile(absolute, os.O_RDONLY)
			if err != nil {
				return nil, fmt.Errorf("open search file %q: %w", absolute, err)
			}
			lines := []string{}
			limited := &io.LimitedReader{R: f, N: maxFileBytes + 1}
			scanner := bufio.NewScanner(limited)
			scanner.Buffer(make([]byte, min(64*1024, maxLineBytes)), maxLineBytes)
			for scanner.Scan() {
				if err := ctx.Err(); err != nil {
					return nil, errors.Join(err, f.Close())
				}
				lines = append(lines, scanner.Text())
			}
			if err := errors.Join(scanner.Err(), f.Close()); err != nil {
				return nil, fmt.Errorf("read search file %q: %w", absolute, err)
			}
			if limited.N <= 1 {
				return nil, fmt.Errorf("search file %q exceeds the %d MiB limit", absolute, settings.MaxFileSizeMB)
			}
			for lineNo, line := range lines {
				if !re.MatchString(line) {
					continue
				}
				start := max(0, lineNo-1)
				end := min(len(lines), lineNo+2)
				contextLines := append([]string{}, lines[start:end]...)
				resultPath := absolute
				if workspace.Remote {
					resultPath = strings.TrimPrefix(absolute, strings.TrimRight(root, "/")+"/")
				}
				result := &grep.Result{
					FileName: name, Path: resultPath,
					Line: lineNo + 1, Context: contextLines,
				}
				results = append(results, result)
			}
		}
	}
	cache := make([][]*grep.Result, 0)
	for len(results) > 0 {
		size := min(50, len(results))
		cache = append(cache, append([]*grep.Result{}, results[:size]...))
		results = results[size:]
	}
	return cache, nil
}

func (t *Grep) getPage(input *grepInputT) *grepReturnT {
	return t.getPageContext(context.Background(), input)
}

func (t *Grep) getPageContext(ctx context.Context, input *grepInputT) *grepReturnT {
	workspace, err := workspaceContext(ctx, t.agent)
	if err != nil {
		return &grepReturnT{PageNumber: input.Page, Error: err.Error()}
	}
	root := workspace.ProjectRoot
	t.cacheMu.RLock()
	defer t.cacheMu.RUnlock()
	if t.cacheRoot != "" && (t.cacheRoot != root || t.cacheLocation != workspace.Location || t.cacheRemote != workspace.Remote) {
		return &grepReturnT{Error: "Project root or location changed; run a new search before requesting pages"}
	}
	if input.Page < 1 {
		return &grepReturnT{PageCount: len(t.cache), Error: "Page numbers cannot be 0 nor negative"}
	}
	if input.Page > len(t.cache) {
		return &grepReturnT{PageCount: len(t.cache), Error: "Page numbers cannot be greater than pageCount"}
	}

	return &grepReturnT{PageCount: len(t.cache), PageNumber: input.Page, Results: t.cache[input.Page-1]}
}

func (t *Grep) Observation(input, output string, err error) aitypes.ToolObservation {
	var request grepInputT
	if json.Unmarshal([]byte(input), &request) != nil {
		return aitypes.ToolObservation{Tool: t.Name(), Status: "ok", Inputs: []string{input}}
	}
	return t.observation(&request, output, err)
}

func (t *Grep) ObservationStructured(input any, output string, err error) aitypes.ToolObservation {
	request, ok := input.(*grepInputT)
	if !ok || request == nil {
		return aitypes.ToolObservation{Tool: t.Name(), Status: "error", Error: fmt.Sprintf("invalid structured input %T", input)}
	}
	return t.observation(request, output, err)
}

func (t *Grep) observation(request *grepInputT, output string, err error) aitypes.ToolObservation {
	observation := aitypes.ToolObservation{Tool: t.Name(), Status: "ok"}
	if err != nil {
		observation.Status = "error"
		observation.Error = err.Error()
		return observation
	}

	if request.Query == "" {
		inputJSON, _ := json.Marshal(request)
		observation.Inputs = []string{string(inputJSON)}
		return observation
	}

	var result grepReturnT
	if json.Unmarshal([]byte(output), &result) != nil {
		observation.SearchesRun = []aitypes.SearchObservation{{Query: request.Query, FileFilter: request.Options.FileFilter}}
		return observation
	}

	paths := make([]string, 0, min(len(result.Results), 5))
	seen := map[string]struct{}{}
	for _, match := range result.Results {
		if match == nil {
			continue
		}
		if _, ok := seen[match.Path]; ok {
			continue
		}
		seen[match.Path] = struct{}{}
		paths = append(paths, match.Path)
		if len(paths) >= 5 {
			break
		}
	}
	observation.SearchesRun = []aitypes.SearchObservation{{
		Query:       request.Query,
		FileFilter:  request.Options.FileFilter,
		ResultCount: len(result.Results),
		TopPaths:    paths,
	}}
	return observation
}
