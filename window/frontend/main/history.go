package mainwindow

import (
	"fmt"

	"github.com/lmorg/ttyphoon/types"
	"github.com/lmorg/ttyphoon/utils/notes"
	renderwebkit "github.com/lmorg/ttyphoon/window/backend/renderer_webkit"
)

func (a *WApp) NotesRecentFiles() []string {
	return a.notesRecentFiles(a.currentNotesContext())
}

func (a *WApp) NotesRecentFilesForWindow(windowID string) ([]string, error) {
	roots, ok := a.notesWindowContext(windowID)
	if !ok {
		return nil, fmt.Errorf("Notes window %q is unavailable", windowID)
	}
	return a.notesRecentFiles(roots), nil
}

func (a *WApp) notesRecentFiles(roots notes.FileContext) []string {
	files := notes.HistoryRecentFiles(a.notesHistoryWorkspaceForContext(roots))
	for index, filename := range files {
		files[index] = a.notesPathForHistoryForContext(filename, roots)
	}
	return files
}

func (a *WApp) notesHistoryWorkspace() string {
	return a.notesHistoryWorkspaceForContext(a.currentNotesContext())
}

func (a *WApp) notesHistoryWorkspaceForContext(roots notes.FileContext) string {
	notes.MigrateWorkspaceHistory(roots.GroupName, roots.PathProjectRoot)
	return roots.GroupName
}

func (a *WApp) GetNotesFindFieldValues(fieldName string) []string {
	return notes.GetFindFieldValues(fieldName)
}

func (a *WApp) AddNotesFindFieldValue(fieldName, value string) []string {
	return notes.AddFindFieldValue(fieldName, value)
}

func (a *WApp) NotesHistoryAdd(filename string) {
	a.NotesHistoryAddPosition(filename, 1)
}

func (a *WApp) NotesHistoryAddPosition(filename string, line int) {
	if err := a.addNotesHistoryPosition(a.currentNotesContext(), filename, line); err != nil {
		if renderer, ok := renderwebkit.CurrentRenderer(); ok {
			renderer.DisplayNotification(types.NOTIFY_ERROR, err.Error())
		} else {
			panic(err)
		}
	}
}

func (a *WApp) NotesHistoryAddPositionForWindow(windowID, filename string, line int) error {
	roots, ok := a.notesWindowContext(windowID)
	if !ok {
		return fmt.Errorf("Notes window %q is unavailable", windowID)
	}
	return a.addNotesHistoryPosition(roots, filename, line)
}

func (a *WApp) addNotesHistoryPosition(roots notes.FileContext, filename string, line int) error {
	expanded := a.filePathForContext(filename, roots, "")
	return notes.HistoryListAddAt(a.notesHistoryWorkspaceForContext(roots), expanded, line)
}

func (a *WApp) NotesHistoryCurrent() string {
	return a.NotesHistoryCurrentPosition().File
}

func (a *WApp) NotesHistoryPrevious() (string, error) {
	entry, err := a.NotesHistoryPreviousPosition()
	if err != nil {
		return "", err
	}

	return entry.File, nil
}

func (a *WApp) NotesHistoryNext() (string, error) {
	entry, err := a.NotesHistoryNextPosition()
	if err != nil {
		return "", err
	}

	return entry.File, nil
}

type NotesHistoryPosition struct {
	File string `json:"file"`
	Line int    `json:"line"`
}

func (a *WApp) NotesHistoryCurrentPosition() NotesHistoryPosition {
	roots := a.currentNotesContext()
	return a.notesHistoryPosition(notes.HistoryListCurrentEntry(a.notesHistoryWorkspaceForContext(roots)), roots)
}

func (a *WApp) NotesHistoryCurrentPositionForWindow(windowID string) (NotesHistoryPosition, error) {
	roots, ok := a.notesWindowContext(windowID)
	if !ok {
		return NotesHistoryPosition{}, fmt.Errorf("Notes window %q is unavailable", windowID)
	}
	return a.notesHistoryPosition(notes.HistoryListCurrentEntry(a.notesHistoryWorkspaceForContext(roots)), roots), nil
}

func (a *WApp) NotesHistoryPreviousPosition() (NotesHistoryPosition, error) {
	roots := a.currentNotesContext()
	return a.notesHistoryPreviousPosition(roots)
}

func (a *WApp) NotesHistoryPreviousPositionForWindow(windowID string) (NotesHistoryPosition, error) {
	roots, ok := a.notesWindowContext(windowID)
	if !ok {
		return NotesHistoryPosition{}, fmt.Errorf("Notes window %q is unavailable", windowID)
	}
	return a.notesHistoryPreviousPosition(roots)
}

func (a *WApp) notesHistoryPreviousPosition(roots notes.FileContext) (NotesHistoryPosition, error) {
	entry, err := notes.HistoryListPreviousEntry(a.notesHistoryWorkspaceForContext(roots))
	if err != nil {
		return NotesHistoryPosition{}, err
	}
	return a.notesHistoryPosition(entry, roots), nil
}

func (a *WApp) NotesHistoryNextPosition() (NotesHistoryPosition, error) {
	roots := a.currentNotesContext()
	return a.notesHistoryNextPosition(roots)
}

func (a *WApp) NotesHistoryNextPositionForWindow(windowID string) (NotesHistoryPosition, error) {
	roots, ok := a.notesWindowContext(windowID)
	if !ok {
		return NotesHistoryPosition{}, fmt.Errorf("Notes window %q is unavailable", windowID)
	}
	return a.notesHistoryNextPosition(roots)
}

func (a *WApp) notesHistoryNextPosition(roots notes.FileContext) (NotesHistoryPosition, error) {
	entry, err := notes.HistoryListNextEntry(a.notesHistoryWorkspaceForContext(roots))
	if err != nil {
		return NotesHistoryPosition{}, err
	}
	return a.notesHistoryPosition(entry, roots), nil
}

func (a *WApp) notesHistoryPosition(entry notes.HistoryEntryT, roots notes.FileContext) NotesHistoryPosition {
	if entry.Line < 1 {
		entry.Line = 1
	}
	return NotesHistoryPosition{
		File: a.notesPathForHistoryForContext(entry.Filename, roots),
		Line: entry.Line,
	}
}
