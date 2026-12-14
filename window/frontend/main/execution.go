package mainwindow

import (
	"context"
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"strings"

	"github.com/lmorg/ttyphoon/utils/jupyter"
	"github.com/lmorg/ttyphoon/utils/notes"
	"github.com/lmorg/ttyphoon/utils/syntaxcompletion"
	runtime "github.com/lmorg/ttyphoon/utils/wailsruntime"
)

type notesRun struct {
	windowID notesWindowID
	cancel   context.CancelFunc
}

func (a *WApp) GetLanguageDescriptions(language string) []string {
	return jupyter.GetLanguageDescriptions(language)
}

func (a *WApp) GetAllLanguageDescriptions() []string {
	return jupyter.GetAllLanguageDescriptions()
}

// RunNote runs a code block in the main window's current project.
func (a *WApp) RunNote(docPath, id, runID string, code, language string) {
	roots := a.currentNotesContext()
	if err := a.runNote("main", roots, docPath, id, runID, code, language); err != nil {
		log.Printf("[error] notes: unable to start run %s: %v", runID, err)
	}
}

func (a *WApp) RunNoteForWindow(windowID, docPath, id, runID string, code, language string) error {
	a.notesWindowRunMu.Lock()
	defer a.notesWindowRunMu.Unlock()
	if _, closing := a.notesWindowRunClosing[notesWindowID(windowID)]; closing {
		return fmt.Errorf("Notes window %q is closing", windowID)
	}
	roots, ok := a.notesWindowContext(windowID)
	if !ok {
		return fmt.Errorf("Notes window %q is unavailable", windowID)
	}
	return a.runNote(notesWindowID(windowID), roots, docPath, id, runID, code, language)
}

func (a *WApp) runNote(windowID notesWindowID, roots notes.FileContext, docPath, id, runID, code, language string) error {
	if roots.RemoteLocation != "" {
		return errors.New("code execution is unavailable in remote Notes")
	}
	if runID == "" {
		return errors.New("run ID is empty")
	}
	filePath := a.filePathForContext(docPath, roots, "")
	ch := make(chan *jupyter.OutputT)
	projectRoot := roots.PathProjectRoot
	bookID := jupyter.BookId(projectRoot, filePath)
	ctx, kill := context.WithCancel(context.Background())
	a.notesMu.Lock()
	if a.notesKills == nil {
		a.notesKills = make(map[string]notesRun)
	}
	if _, exists := a.notesKills[runID]; exists {
		a.notesMu.Unlock()
		kill()
		return fmt.Errorf("run ID %q is already active", runID)
	}
	a.notesKills[runID] = notesRun{windowID: windowID, cancel: kill}
	a.notesMu.Unlock()

	go jupyter.RunNote(ctx, bookID, id, projectRoot, code, language, ch)

	go func() {
		for output := range ch {
			runtime.EventsEmit(a.ctx, "noteRun", map[string]string{
				"windowID": string(windowID),
				"runId":    runID,
				"blockId":  id,
				"output":   output.Output,
				"isError":  fmt.Sprintf("%v", output.IsErr),
			})
		}
		// Emit completion event when channel closes
		runtime.EventsEmit(a.ctx, "noteComplete", map[string]string{
			"windowID": string(windowID),
			"runId":    runID,
			"blockId":  id,
		})
		a.notesMu.Lock()
		delete(a.notesKills, runID)
		a.notesMu.Unlock()
	}()
	return nil
}

func (a *WApp) stopNotesWindowRuns(windowID notesWindowID) {
	a.notesMu.Lock()
	defer a.notesMu.Unlock()
	for _, run := range a.notesKills {
		if run.windowID == windowID {
			run.cancel()
		}
	}
}

type RunFunctionReturnT struct {
	Output  string
	IsError bool
	CellId  string
}

type CompleteSyntaxReturnT struct {
	Applied bool   `json:"applied"`
	Start   int    `json:"start"`
	End     int    `json:"end"`
	Text    string `json:"text"`
	Cursor  int    `json:"cursor"`
	Error   string `json:"error"`
}

func (a *WApp) CompleteSyntax(docPath, language, source string, cursor, selectionStart, selectionEnd int, trigger string) CompleteSyntaxReturnT {
	if a.syntaxEngine == nil {
		engine, err := syntaxcompletion.NewDefaultEngine()
		if err != nil {
			return CompleteSyntaxReturnT{Error: err.Error()}
		}
		a.syntaxEngine = engine
	}

	resolvedLanguage := jupyter.ResolveLanguageAlias(language, docPath)
	if resolvedLanguage == "" && docPath != "" {
		ext := strings.TrimPrefix(filepath.Ext(a.filePath(docPath)), ".")
		resolvedLanguage = jupyter.ResolveLanguageAlias(ext, docPath)
	}
	if resolvedLanguage == "" {
		resolvedLanguage = strings.TrimSpace(strings.ToLower(language))
	}

	result, err := a.syntaxEngine.Complete(syntaxcompletion.Request{
		Language:       resolvedLanguage,
		Source:         source,
		Cursor:         cursor,
		SelectionStart: selectionStart,
		SelectionEnd:   selectionEnd,
		Trigger:        trigger,
	})
	if err != nil {
		return CompleteSyntaxReturnT{Error: err.Error()}
	}

	return CompleteSyntaxReturnT{
		Applied: result.Applied,
		Start:   result.Start,
		End:     result.End,
		Text:    result.Text,
		Cursor:  result.Cursor,
	}
}

func (a *WApp) RunFunction(docPath, functionName, cellId, code string, parameters []string, language string) RunFunctionReturnT {
	roots := a.currentNotesContext()
	return a.runFunction(roots, docPath, functionName, cellId, code, parameters, language)
}

func (a *WApp) RunFunctionForWindow(windowID, docPath, functionName, cellId, code string, parameters []string, language string) RunFunctionReturnT {
	roots, ok := a.notesWindowContext(windowID)
	if !ok {
		return RunFunctionReturnT{Output: fmt.Sprintf("Notes window %q is unavailable", windowID), IsError: true, CellId: cellId}
	}
	return a.runFunction(roots, docPath, functionName, cellId, code, parameters, language)
}

func (a *WApp) runFunction(roots notes.FileContext, docPath, functionName, cellId, code string, parameters []string, language string) RunFunctionReturnT {
	if roots.RemoteLocation != "" {
		return RunFunctionReturnT{Output: "code execution is unavailable in remote Notes", IsError: true, CellId: cellId}
	}
	projectRoot := roots.PathProjectRoot
	bookID := jupyter.BookId(projectRoot, a.filePathForContext(docPath, roots, ""))
	output, err := jupyter.RunFunction(context.Background(), projectRoot, bookID, functionName, code, parameters, language)
	if err != nil {
		return RunFunctionReturnT{
			Output:  err.Error(),
			IsError: true,
			CellId:  cellId,
		}
	}

	return RunFunctionReturnT{
		Output:  output,
		IsError: false,
		CellId:  cellId,
	}
}

func (a *WApp) FormatCodeBlock(docPath, codeId, code, language string) *jupyter.FormatCodeReturnT {
	roots := a.currentNotesContext()
	return a.formatCodeBlock(roots, docPath, codeId, code, language)
}

func (a *WApp) FormatCodeBlockForWindow(windowID, docPath, codeId, code, language string) *jupyter.FormatCodeReturnT {
	roots, ok := a.notesWindowContext(windowID)
	if !ok {
		return &jupyter.FormatCodeReturnT{Err: fmt.Sprintf("Notes window %q is unavailable", windowID)}
	}
	return a.formatCodeBlock(roots, docPath, codeId, code, language)
}

func (a *WApp) formatCodeBlock(roots notes.FileContext, docPath, codeId, code, language string) *jupyter.FormatCodeReturnT {
	if roots.RemoteLocation != "" {
		return &jupyter.FormatCodeReturnT{Err: "formatting is unavailable in remote Notes", HasFormatter: true}
	}
	projectRoot := roots.PathProjectRoot
	bookId := jupyter.BookId(projectRoot, a.filePathForContext(docPath, roots, ""))
	return jupyter.FormatCode(context.Background(), bookId, "lsp_"+codeId, projectRoot, code, language)
}

// FormatNotesContent formats a whole document's content (no snippet template
// wrapping) using the configured FormatCommand for the language. When no
// FormatCommand is configured, HasFormatter is false and the frontend falls
// back to LSP formatting.
func (a *WApp) FormatNotesContent(docPath, content, language string) *jupyter.FormatCodeReturnT {
	roots := a.currentNotesContext()
	return a.formatNotesContent(roots, docPath, content, language)
}

func (a *WApp) FormatNotesContentForWindow(windowID, docPath, content, language string) *jupyter.FormatCodeReturnT {
	roots, ok := a.notesWindowContext(windowID)
	if !ok {
		return &jupyter.FormatCodeReturnT{Err: fmt.Sprintf("Notes window %q is unavailable", windowID)}
	}
	return a.formatNotesContent(roots, docPath, content, language)
}

func (a *WApp) formatNotesContent(roots notes.FileContext, docPath, content, language string) *jupyter.FormatCodeReturnT {
	if roots.RemoteLocation != "" {
		return &jupyter.FormatCodeReturnT{Err: "formatting is unavailable in remote Notes", HasFormatter: true}
	}
	projectRoot := roots.PathProjectRoot
	bookId := jupyter.BookId(projectRoot, a.filePathForContext(docPath, roots, ""))
	return jupyter.FormatNotesContent(context.Background(), bookId, "editor", projectRoot, content, language)
}

func (a *WApp) FormatCodeFile(docPath, language string) {
	if a.currentNotesContext().RemoteLocation != "" {
		log.Printf("[warn] notes: formatting is unavailable in remote Notes")
		return
	}
	filePath := a.filePathWithProject(docPath, a.GetCurrentProject())
	log.Printf(`[debug] FormatCodeFile: pwd="%s" docPath="%s" language="%s"`, a.GetCurrentProject(), filePath, language)
	jupyter.FormatFile(context.Background(), a.GetCurrentProject(), filePath, language)
}

func (a *WApp) StopNote(runID string) {
	a.notesMu.Lock()
	run, ok := a.notesKills[runID]
	a.notesMu.Unlock()
	if !ok {
		log.Printf("[warn] notes: cannot stop run %s because no kill function exists", runID)
		return
	}

	run.cancel()

	runtime.EventsEmit(a.ctx, "noteRun", map[string]string{
		"windowID": string(run.windowID),
		"runId":    runID,
		"output":   "[process killed]",
		"isError":  fmt.Sprintf("%v", true),
	})
}
