package mainwindow

import (
	"encoding/base64"
	"fmt"
	"path"
	"strings"

	"github.com/lmorg/ttyphoon/types"
	"github.com/lmorg/ttyphoon/utils/notes"
	renderwebkit "github.com/lmorg/ttyphoon/window/backend/renderer_webkit"
)

func remoteNotesHistoryWorkspace(roots notes.FileContext) (string, error) {
	if roots.RemoteLocation == "" {
		return "", fmt.Errorf("remote Notes history requires a remote context")
	}
	key, err := notesCacheProjectKey(roots)
	if err != nil {
		return "", err
	}
	return key + ":" + base64.RawURLEncoding.EncodeToString([]byte(roots.GroupName)), nil
}

func remoteNotesHistoryPosition(entry notes.HistoryEntryT) (NotesHistoryPosition, error) {
	if entry.Filename == "" {
		return NotesHistoryPosition{Line: 1}, nil
	}
	if !strings.HasPrefix(entry.Filename, "remote-note:") {
		return NotesHistoryPosition{}, fmt.Errorf("invalid remote Notes history entry")
	}
	path, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(entry.Filename, "remote-note:"))
	if err != nil {
		return NotesHistoryPosition{}, fmt.Errorf("invalid remote Notes history entry: %w", err)
	}
	return NotesHistoryPosition{File: string(path), Line: max(1, entry.Line)}, nil
}

func (a *WApp) reconcileRemoteNotesHistory(roots notes.FileContext, oldPath, newPath string) error {
	workspace, err := remoteNotesHistoryWorkspace(roots)
	if err != nil {
		return err
	}
	err = notes.HistoryListRewrite(workspace, func(encoded string) (string, error) {
		position, err := remoteNotesHistoryPosition(notes.HistoryEntryT{Filename: encoded})
		if err != nil {
			return "", err
		}
		files, absolute, err := a.remoteNotesPathForContext(position.File, roots, "")
		if err != nil {
			return "", err
		}
		if files == nil {
			return encoded, nil
		}
		absolute = path.Clean(absolute)
		if absolute != oldPath && !strings.HasPrefix(absolute, strings.TrimRight(oldPath, "/")+"/") {
			return encoded, nil
		}
		if newPath == "" {
			return "", nil
		}
		renamed := newPath + strings.TrimPrefix(absolute, oldPath)
		name := renamed
		for _, variable := range []struct{ token, root string }{
			{"$PROJECT", roots.PathProjectRoot}, {"$HOME", roots.RemoteHome},
		} {
			root := path.Clean(variable.root)
			if strings.HasPrefix(position.File, variable.token) &&
				(renamed == root || strings.HasPrefix(renamed, strings.TrimRight(root, "/")+"/")) {
				name = variable.token + strings.TrimPrefix(renamed, strings.TrimRight(root, "/"))
				break
			}
		}
		return "remote-note:" + base64.RawURLEncoding.EncodeToString([]byte(name)), nil
	})
	if err != nil {
		return fmt.Errorf("remote file changed, but history reconciliation failed: %w", err)
	}
	return nil
}

func (a *WApp) NotesHistoryAddPositionForContext(roots notes.FileContext, filename string, line int) error {
	if roots.RemoteLocation == "" {
		return a.addNotesHistoryPosition(roots, filename, line)
	}
	if strings.TrimSpace(filename) == "" {
		return fmt.Errorf("Notes history filename is empty")
	}
	workspace, err := remoteNotesHistoryWorkspace(roots)
	if err != nil {
		return err
	}
	encoded := "remote-note:" + base64.RawURLEncoding.EncodeToString([]byte(filename))
	return notes.HistoryListAddAt(workspace, encoded, line)
}

func (a *WApp) NotesHistoryCurrentPositionForContext(roots notes.FileContext) (NotesHistoryPosition, error) {
	if roots.RemoteLocation == "" {
		return a.notesHistoryPosition(notes.HistoryListCurrentEntry(a.notesHistoryWorkspaceForContext(roots)), roots), nil
	}
	workspace, err := remoteNotesHistoryWorkspace(roots)
	if err != nil {
		return NotesHistoryPosition{}, err
	}
	return remoteNotesHistoryPosition(notes.HistoryListCurrentEntry(workspace))
}

func (a *WApp) NotesHistoryPreviousPositionForContext(roots notes.FileContext) (NotesHistoryPosition, error) {
	if roots.RemoteLocation == "" {
		return a.notesHistoryPreviousPosition(roots)
	}
	workspace, err := remoteNotesHistoryWorkspace(roots)
	if err != nil {
		return NotesHistoryPosition{}, err
	}
	entry, err := notes.HistoryListPreviousEntry(workspace)
	if err != nil {
		return NotesHistoryPosition{}, err
	}
	return remoteNotesHistoryPosition(entry)
}

func (a *WApp) NotesHistoryNextPositionForContext(roots notes.FileContext) (NotesHistoryPosition, error) {
	if roots.RemoteLocation == "" {
		return a.notesHistoryNextPosition(roots)
	}
	workspace, err := remoteNotesHistoryWorkspace(roots)
	if err != nil {
		return NotesHistoryPosition{}, err
	}
	entry, err := notes.HistoryListNextEntry(workspace)
	if err != nil {
		return NotesHistoryPosition{}, err
	}
	return remoteNotesHistoryPosition(entry)
}

func (a *WApp) NotesRecentFilesForContext(roots notes.FileContext) ([]string, error) {
	if roots.RemoteLocation == "" {
		return a.notesRecentFiles(roots), nil
	}
	workspace, err := remoteNotesHistoryWorkspace(roots)
	if err != nil {
		return nil, err
	}
	entries := notes.HistoryRecentFiles(workspace)
	files := make([]string, 0, len(entries))
	for _, entry := range entries {
		position, err := remoteNotesHistoryPosition(notes.HistoryEntryT{Filename: entry})
		if err != nil {
			return nil, err
		}
		files = append(files, position.File)
	}
	return files, nil
}

func (a *WApp) NotesRecentFiles() []string {
	return a.notesRecentFiles(a.currentNotesContext())
}

func (a *WApp) NotesRecentFilesForWindow(windowID string) ([]string, error) {
	roots, ok := a.notesWindowContext(windowID)
	if !ok {
		return nil, fmt.Errorf("Notes window %q is unavailable", windowID)
	}
	if roots.RemoteLocation != "" {
		return a.NotesRecentFilesForContext(roots)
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
	if roots.RemoteLocation != "" {
		return a.NotesHistoryAddPositionForContext(roots, filename, line)
	}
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
	if roots.RemoteLocation != "" {
		return a.NotesHistoryCurrentPositionForContext(roots)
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
	if roots.RemoteLocation != "" {
		return a.NotesHistoryPreviousPositionForContext(roots)
	}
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
	if roots.RemoteLocation != "" {
		return a.NotesHistoryNextPositionForContext(roots)
	}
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
