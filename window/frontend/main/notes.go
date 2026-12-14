package mainwindow

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/lmorg/ttyphoon/config"
	"github.com/lmorg/ttyphoon/utils/find"
	"github.com/lmorg/ttyphoon/utils/grep"
	"github.com/lmorg/ttyphoon/utils/jupyter"
	"github.com/lmorg/ttyphoon/utils/notes"
	runtime "github.com/lmorg/ttyphoon/utils/wailsruntime"
	renderwebkit "github.com/lmorg/ttyphoon/window/backend/renderer_webkit"
)

func (a *WApp) GetNotesMaxLogLines() int {
	return config.Config.Notes.MaxLogLines
}

// GetNotesStructViewMaxSizeKB returns the maximum file size (in kilobytes) for
// which the JSON/YAML structured "View" mode is rendered. Larger files display
// a "file too large" message instead.
func (a *WApp) GetNotesStructViewMaxSizeKB() int64 {
	return config.Config.Notes.StructViewMaxSize
}

// GetNotesLanguageTabIndent returns the number of spaces to use for tab indentation for a given language
func (a *WApp) GetNotesLanguageTabIndent(language string) int {
	return config.Config.Notes.Languages.GetTabIndent(language)
}

// GetNotesLanguageReservedWords returns the reserved words / built-in identifiers for a given language.
func (a *WApp) GetNotesLanguageReservedWords(language string) []string {
	if settings := config.Config.Notes.Languages[strings.ToLower(strings.TrimSpace(language))]; settings != nil && len(settings.ReservedWords) > 0 {
		return settings.ReservedWords
	}
	for _, alias := range jupyter.LanguageAliases(language) {
		if settings := config.Config.Notes.Languages[strings.ToLower(alias)]; settings != nil && len(settings.ReservedWords) > 0 {
			return settings.ReservedWords
		}
	}
	return nil
}

func (a *WApp) NotesKeyPress(key string, ctrl, alt, shift, meta bool) map[string]bool {
	renderer, ok := renderwebkit.CurrentRenderer()
	if !ok {
		return map[string]bool{
			"consume":      false,
			"prefixActive": false,
		}
	}

	consume, prefixActive := renderer.HandleNotesKeyPress(key, ctrl, alt, shift, meta)
	return map[string]bool{
		"consume":      consume,
		"prefixActive": prefixActive,
	}
}

type FilterResultsT struct {
	List  []string
	Error error
}

// FilterStrings uses the find package to filter a list of strings by query.
// Supports: plain words (AND), "or word1 word2" (OR), "! word" (NOT), "rx regexp", "g glob".
// Returns the original list unchanged when query is empty or malformed.
func (a *WApp) FilterStrings(query string, items []string) *FilterResultsT {
	if strings.TrimSpace(query) == "" {
		return &FilterResultsT{List: items}
	}
	f, err := find.New(query)
	if err != nil {
		return &FilterResultsT{Error: err}
	}
	items = f.Filter(items)
	if len(items) == 0 {
		return &FilterResultsT{Error: fmt.Errorf("nothing matched the filter pattern: '%s'", query)}
	}
	return &FilterResultsT{List: items}
}

func (a *WApp) ListFiles() []string {
	files, _ := a.ListFilesForContext(a.GetNotesContext())
	return files
}

func (a *WApp) GetNotesContext() notes.FileContext {
	renderer, ok := renderwebkit.CurrentRenderer()
	if !ok {
		return notes.FileContext{}
	}
	renderer.NotesFileContext()
	return a.currentNotesContext()
}

func (a *WApp) GetNotesHost() string {
	renderer, ok := renderwebkit.CurrentRenderer()
	if !ok {
		return ""
	}
	return renderer.NotesHost()
}

func (a *WApp) SyncNotesContext(roots notes.FileContext) {
	a.notesListMu.Lock()
	defer a.notesListMu.Unlock()
	if a.notesIndexClosed {
		return
	}
	if a.notesWindows == nil {
		a.notesWindows = newNotesWindowRegistry()
	}
	if err := a.notesWindows.setContext("main", roots); err != nil {
		log.Printf("[error] notes: failed to update main window context: %v", err)
		return
	}
	if a.notesContext == roots {
		return
	}
	if a.notesListCancel != nil {
		a.notesListCancel()
		a.notesListCancel = nil
	}
	a.notesListSeq++
	a.notesContext = roots
	a.globalNotes = roots.PathGlobalNotes
	a.usrNotesDir = roots.PathUserNotes
	a.projRoot = roots.PathProjectRoot
	a.groupName = roots.GroupName
	index := a.notesFileIndexLocked()
	paths := notes.FileContextRoots(roots)
	if !a.notesIndexActivated {
		index.Prewarm(paths)
		a.notesIndexActivated = true
	}
	a.activateNotesFileIndexContextsLocked(index)
}

func (a *WApp) activateNotesFileIndexContextsLocked(index *notes.FileIndex) {
	paths := []string{}
	remotePaths := make(map[string][]string)
	for _, roots := range a.notesWindows.allContexts() {
		paths = append(paths, notes.FileContextRoots(roots)...)
		if roots.RemoteLocation != "" && roots.PathProjectRoot != "" {
			remotePaths[roots.RemoteLocation] = append(remotePaths[roots.RemoteLocation], roots.PathProjectRoot)
		}
	}
	index.Activate(paths)
	for location, remoteIndex := range a.remoteNotesIndexes {
		remoteIndex.Activate(remotePaths[location])
	}
}

func (a *WApp) refreshNotesFileIndexContexts() {
	a.notesListMu.Lock()
	defer a.notesListMu.Unlock()
	if a.notesIndexClosed || !a.notesIndexActivated {
		return
	}
	a.activateNotesFileIndexContextsLocked(a.notesFileIndexLocked())
}

func (a *WApp) currentNotesContext() notes.FileContext {
	a.notesListMu.Lock()
	defer a.notesListMu.Unlock()
	return notes.FileContext{
		PathProjectRoot: a.projRoot,
		PathGlobalNotes: a.globalNotes,
		PathUserNotes:   a.usrNotesDir,
		GroupName:       a.groupName,
		RemoteLocation:  a.notesContext.RemoteLocation,
		RemoteHome:      a.notesContext.RemoteHome,
		RemoteHost:      a.notesContext.RemoteHost,
		RemoteIdentity:  a.notesContext.RemoteIdentity,
	}
}

func (a *WApp) ListFilesForContext(roots notes.FileContext) ([]string, error) {
	a.notesListMu.Lock()
	if a.notesContext != roots {
		a.notesListMu.Unlock()
		return nil, context.Canceled
	}
	if a.notesListCancel != nil {
		a.notesListCancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a.notesListCancel = cancel
	a.notesListSeq++
	scanID := a.notesListSeq
	a.notesListMu.Unlock()

	ulf := notes.ScanFiles(ctx, roots)
	if roots.RemoteLocation != "" && ctx.Err() == nil {
		ulf.Err = nil
		if roots.PathProjectRoot != "" {
			remoteFiles, remoteRoot, err := a.remoteNotesPathForContext("$PROJECT", roots, "")
			if err != nil {
				ulf.Err = err
			} else {
				result := remoteFiles.scanProject(ctx, remoteRoot)
				ulf.Err = result.Err
				for _, file := range result.Files {
					ulf.Files = append(ulf.Files, "$PROJECT/"+file)
				}
			}
		}
	}

	a.notesListMu.Lock()
	defer a.notesListMu.Unlock()
	if a.notesListSeq != scanID || a.notesContext != roots || ctx.Err() != nil {
		return nil, context.Canceled
	}
	a.notesListCancel = nil
	return ulf.Files, ulf.Err
}

// NotesGrepStream performs a streaming grep search, sending results via EventsEmit in batches.
// This is non-blocking and suitable for large result sets.
// Events include the owning window and request ID so each renderer can ignore
// results from searches it did not start.
func (a *WApp) NotesGrepStream(query string, opts NotesGrepOptionsT) {
	a.notesGrepMu.Lock()
	a.notesGrepSequence++
	requestID := fmt.Sprintf("legacy-%d", a.notesGrepSequence)
	a.notesGrepMu.Unlock()
	if err := a.NotesGrepStreamForWindow("main", requestID, query, opts); err != nil {
		log.Printf("[error] notes: unable to start search: %v", err)
	}
}

func (a *WApp) NotesGrepStreamForWindow(windowID, requestID, query string, opts NotesGrepOptionsT) error {
	if requestID == "" {
		return errors.New("search request ID is empty")
	}
	roots, err := a.notesGrepContext(windowID)
	if err != nil {
		return err
	}
	if roots.RemoteLocation != "" {
		return errors.New("search is unavailable in remote Notes")
	}
	searchRoot := strings.TrimSpace(roots.PathProjectRoot)
	if searchRoot == "" {
		return errors.New("search root is empty")
	}

	a.notesGrepMu.Lock()
	if windowID != "main" {
		if _, closing := a.notesGrepClosing[notesWindowID(windowID)]; closing {
			a.notesGrepMu.Unlock()
			return fmt.Errorf("Notes window %q is closing", windowID)
		}
	}
	if a.notesGrepRequests == nil {
		a.notesGrepRequests = make(map[notesWindowID]map[string]notesGrepRun)
	}
	windowRequests := a.notesGrepRequests[notesWindowID(windowID)]
	if windowRequests == nil {
		windowRequests = make(map[string]notesGrepRun)
		a.notesGrepRequests[notesWindowID(windowID)] = windowRequests
	}
	if existing, exists := windowRequests[requestID]; exists {
		existing.cancel()
	}
	a.notesGrepSequence++
	sequence := a.notesGrepSequence
	ctx, cancel := context.WithCancel(context.Background())
	windowRequests[requestID] = notesGrepRun{sequence: sequence, cancel: cancel}
	a.notesGrepMu.Unlock()

	go a.notesGrepStream(ctx, notesWindowID(windowID), requestID, sequence, roots, searchRoot, query, opts)
	return nil
}

func (a *WApp) notesGrepContext(windowID string) (notes.FileContext, error) {
	if windowID == "main" {
		return a.currentNotesContext(), nil
	}
	roots, ok := a.notesWindowContext(windowID)
	if !ok {
		return notes.FileContext{}, fmt.Errorf("Notes window %q is unavailable", windowID)
	}
	return roots, nil
}

func (a *WApp) notesGrepStream(ctx context.Context, windowID notesWindowID, requestID string, sequence uint64, roots notes.FileContext, searchRoot, query string, opts NotesGrepOptionsT) {
	defer a.finishNotesGrep(windowID, requestID, sequence)
	timeout, cancelTimeout := context.WithTimeout(ctx, 5*time.Second)
	defer cancelTimeout()
	pathMapper := func(absPath string) string {
		mapped := a.notesPathForHistoryForContext(absPath, roots)
		if mapped != "" {
			return mapped
		}
		return absPath
	}

	resultsChan := make(chan []*grep.Result, 1)
	errChan := make(chan error, 1)
	go func() {
		errChan <- grep.BatchedStreamResults(timeout, searchRoot, query, opts, pathMapper, resultsChan)
	}()

	for batch := range resultsChan {
		if timeout.Err() == nil {
			runtime.EventsEmit(a.ctx, "notesGrepBatch", map[string]any{
				"windowID":  string(windowID),
				"requestID": requestID,
				"results":   batch,
			})
		}
	}

	err := <-errChan
	if err != nil {
		if errors.Is(err, context.Canceled) {
			if ctx.Err() == nil {
				runtime.EventsEmit(a.ctx, "notesGrepError", map[string]string{
					"windowID":  string(windowID),
					"requestID": requestID,
					"error":     err.Error(),
				})
			}
		} else if errors.Is(err, context.DeadlineExceeded) {
			log.Printf("[debug] NotesGrepStream timed out: %v", err)
		} else {
			runtime.EventsEmit(a.ctx, "notesGrepError", map[string]string{
				"windowID":  string(windowID),
				"requestID": requestID,
				"error":     err.Error(),
			})
		}
	}

	if ctx.Err() == nil {
		runtime.EventsEmit(a.ctx, "notesGrepDone", map[string]string{
			"windowID":  string(windowID),
			"requestID": requestID,
		})
	}
}

type notesGrepRun struct {
	sequence uint64
	cancel   context.CancelFunc
}

func (a *WApp) finishNotesGrep(windowID notesWindowID, requestID string, sequence uint64) {
	a.notesGrepMu.Lock()
	defer a.notesGrepMu.Unlock()
	windowRequests := a.notesGrepRequests[windowID]
	if current, exists := windowRequests[requestID]; exists && current.sequence == sequence {
		delete(windowRequests, requestID)
		if len(windowRequests) == 0 {
			delete(a.notesGrepRequests, windowID)
		}
	}
}

func (a *WApp) CancelNotesGrepForWindow(windowID, requestID string) {
	a.notesGrepMu.Lock()
	run, exists := a.notesGrepRequests[notesWindowID(windowID)][requestID]
	a.notesGrepMu.Unlock()
	if exists {
		run.cancel()
	}
}

func (a *WApp) stopNotesWindowGrep(windowID notesWindowID) {
	a.notesGrepMu.Lock()
	defer a.notesGrepMu.Unlock()
	if a.notesGrepClosing == nil {
		a.notesGrepClosing = make(map[notesWindowID]struct{})
	}
	a.notesGrepClosing[windowID] = struct{}{}
	for _, run := range a.notesGrepRequests[windowID] {
		run.cancel()
	}
}

func (a *WApp) CancelNotesListFiles() {
	a.notesListMu.Lock()
	defer a.notesListMu.Unlock()

	if a.notesListCancel != nil {
		a.notesListCancel()
		a.notesListCancel = nil
	}
}

func (a *WApp) GetCurrentGroupName() string {
	return a.currentNotesContext().GroupName
}

func (a *WApp) expandMappingFuncForContext(s, projectPath string, roots notes.FileContext) string {
	switch s {
	case "PROJECT":
		if projectPath != "" {
			return projectPath
		}
		return roots.PathProjectRoot
	case "NOTES":
		return roots.PathUserNotes
	case "HOME":
		if roots.RemoteLocation != "" {
			return roots.RemoteHome
		}
		return a.homeDir
	case "GLOBAL":
		return roots.PathGlobalNotes
	//case "HISTORY":
	//	return a.historyDir
	default:
		return "error"
	}
}

func (a *WApp) notesPathForHistory(filename string) string {
	return a.notesPathForHistoryForContext(filename, a.currentNotesContext())
}

func (a *WApp) notesPathForHistoryForContext(filename string, roots notes.FileContext) string {
	cleanFile := filepath.Clean(strings.TrimSpace(filename))
	if cleanFile == "." || cleanFile == "" {
		return ""
	}

	replacements := []struct {
		prefix   string
		variable string
	}{
		{prefix: filepath.Clean(roots.PathProjectRoot), variable: "$PROJECT"},
		{prefix: filepath.Clean(roots.PathUserNotes), variable: "$NOTES"},
		{prefix: filepath.Clean(roots.PathGlobalNotes), variable: "$GLOBAL"},
		{prefix: filepath.Clean(a.homeDir), variable: "$HOME"},
	}

	for _, replacement := range replacements {
		if replacement.prefix == "." || replacement.prefix == "" {
			continue
		}
		if cleanFile == replacement.prefix {
			return replacement.variable
		}

		prefix := replacement.prefix + string(filepath.Separator)
		if strings.HasPrefix(cleanFile, prefix) {
			return replacement.variable + string(filepath.Separator) + strings.TrimPrefix(cleanFile, prefix)
		}
	}

	return cleanFile
}

func (a *WApp) filePath(filename string) string {
	return a.filePathForContext(filename, a.currentNotesContext(), "")
}

func (a *WApp) filePathForContext(filename string, roots notes.FileContext, projectPath string) string {
	filename = os.Expand(filename, func(s string) string {
		return a.expandMappingFuncForContext(s, projectPath, roots)
	})
	if filepath.IsLocal(filename) {
		filename = roots.PathUserNotes + string(filepath.Separator) + filename
	}
	return filename
}

// filePathWithProject returns the expanded file path using a specific project root.
// This uses the same expansion logic as filePath but allows overriding $PROJECT.
func (a *WApp) filePathWithProject(filename string, projectPath string) string {
	return a.filePathForContext(filename, a.currentNotesContext(), projectPath)
}

func (a *WApp) ResolveFilePath(filename string) string {
	return a.filePath(filename)
}

func (a *WApp) ResolveFilePathForWindow(windowID, filename string) string {
	roots, ok := a.notesWindowContext(windowID)
	if !ok {
		return ""
	}
	return a.filePathForContext(filename, roots, "")
}

// GetCurrentProject returns the absolute path of the current project root.
// This is used by the frontend to track which project a file is associated with,
// preventing issues where a file opened in one project could be overwritten
// if the user switches projects before autosave completes.
func (a *WApp) GetCurrentProject() string {
	return a.currentNotesContext().PathProjectRoot
}

func (a *WApp) GetCurrentProjectForWindow(windowID string) string {
	roots, ok := a.notesWindowContext(windowID)
	if !ok {
		return ""
	}
	return roots.PathProjectRoot
}

// ViewFileInNotes displays a popup menu (in Go) to select a file to view in the Notes pane.
// On selection it emits:
//  1. "viewFileInNotesOpen" — tells the frontend to load the chosen file.
//  2. "terminalActivateAuxTab" with id "notes" — switches to the Notes tab if it is
//     currently registered as an auxiliary terminal pane tab.
func (a *WApp) ViewFileInNotes() {
	files := a.ListFiles()
	if len(files) == 0 || a.ctx == nil {
		return
	}

	renderer, ok := renderwebkit.CurrentRenderer()
	if !ok {
		return
	}

	onSelect := func(i int) {
		if i < 0 || i >= len(files) {
			return
		}
		filename := files[i]

		// If Notes is registered as an auxiliary tab, activate it.
		/*for _, tab := range renderer.TerminalPaneTabs() {
			if tab.ID == "notes" {
				renderer.ActivateTerminalPaneTab("notes")
				break
			}
		}*/

		// Tell the frontend to open the file in the Notes pane.
		runtime.EventsEmit(a.ctx, "viewFileInNotesOpen", map[string]string{
			"windowID": "main",
			"file":     filename,
		})
	}

	renderer.DisplayMenu("Select file to view in Notes", files, nil, onSelect, nil)
}
