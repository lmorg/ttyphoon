package mainwindow

import (
	"errors"
	"os"
	"time"

	"github.com/lmorg/ttyphoon/utils/file/watcher"
	"github.com/lmorg/ttyphoon/utils/notes"
)

// Editors that save by replacing a file remove it briefly, so a missing file
// is only reported deleted if it is still missing after this delay.
var notesDeletedFileDelay = 300 * time.Millisecond

// NotesWatchedFileT is an open Notes document whose file is watched for
// changes made outside Notes. Key is the document's frontend key.
type NotesWatchedFileT struct {
	Key     string `json:"key"`
	Path    string `json:"path"`
	Project string `json:"project"`
}

// NotesFileChangedT is the notesFileChanged event: a watched file changed on
// disk, or was deleted, and Keys are the open documents of that file.
type NotesFileChangedT struct {
	Path    string   `json:"path"`
	Keys    []string `json:"keys"`
	Deleted bool     `json:"deleted"`
}

// WatchNotesFiles replaces the watched files with those of the open documents
// (ADR 0100). Calls may be handled out of order, so a call with an older
// generation than the last one applied is ignored.
func (a *WApp) WatchNotesFiles(generation int, files []NotesWatchedFileT) error {
	return a.watchNotesFiles("main", generation, files)
}

func (a *WApp) WatchNotesFilesForWindow(windowID string, generation int, files []NotesWatchedFileT) error {
	if windowID == "" {
		return errors.New("Notes window ID is empty")
	}
	return a.watchNotesFiles(notesWindowID(windowID), generation, files)
}

func (a *WApp) watchNotesFiles(windowID notesWindowID, generation int, files []NotesWatchedFileT) error {
	var roots notes.FileContext
	hasContext := false
	if a.notesWindows != nil {
		roots, hasContext = a.notesWindows.context(windowID)
	}
	if windowID != "main" && !hasContext {
		return errors.New("Notes window is not registered")
	}
	keys := make(map[string][]string, len(files))
	documentIDs := make([]notesDocumentID, 0, len(files))
	for _, file := range files {
		if file.Path == "" {
			continue
		}
		var resolved string
		var documentID notesDocumentID
		if hasContext {
			resolved = a.filePathForContext(file.Path, roots, file.Project)
			documentID = a.notesDocumentIdentityWithProject(file.Path, roots, file.Project)
		} else {
			resolved = a.filePathWithProject(file.Path, file.Project)
			documentID = a.notesDocumentIdentityWithProject(file.Path, a.currentNotesContext(), file.Project)
		}
		documentIDs = append(documentIDs, documentID)
		path := watcher.CleanPath(resolved)
		keys[path] = append(keys[path], file.Key)
	}
	pendingMoveWatch := a.notesWindows != nil && a.pendingNotesMoveAllowsWatch(windowID, documentIDs)

	a.notesWatchMu.Lock()
	defer a.notesWatchMu.Unlock()
	if a.notesWatchGeneration == nil {
		a.notesWatchGeneration = map[notesWindowID]int{}
	}
	if a.notesWatchKeys == nil {
		a.notesWatchKeys = map[notesWindowID]map[string][]string{}
	}
	if generation < a.notesWatchGeneration[windowID] {
		return nil
	}
	if a.notesWindows != nil {
		if !pendingMoveWatch {
			if err := a.notesWindows.replaceDocuments(windowID, documentIDs); err != nil {
				return err
			}
		}
	}
	a.notesWatchGeneration[windowID] = generation
	a.notesWatchKeys[windowID] = keys
	a.updateWatchedNotesPathsLocked()
	return nil
}

func (a *WApp) removeNotesWindowWatches(windowID notesWindowID) {
	a.notesWatchMu.Lock()
	delete(a.notesWatchGeneration, windowID)
	delete(a.notesWatchKeys, windowID)
	a.updateWatchedNotesPathsLocked()
	a.notesWatchMu.Unlock()
}

func (a *WApp) updateWatchedNotesPathsLocked() {
	uniquePaths := make(map[string]struct{})
	for _, keys := range a.notesWatchKeys {
		for path := range keys {
			uniquePaths[path] = struct{}{}
		}
	}
	paths := make([]string, 0, len(uniquePaths))
	for path := range uniquePaths {
		paths = append(paths, path)
	}
	watcher.SetFiles(paths)
}

func (a *WApp) notesFileChangedEvent(path string) NotesFileChangedT {
	a.notesWatchMu.Lock()
	defer a.notesWatchMu.Unlock()
	keys := []string{}
	seen := map[string]bool{}
	for _, windowKeys := range a.notesWatchKeys {
		for _, key := range windowKeys[path] {
			if seen[key] {
				continue
			}
			seen[key] = true
			keys = append(keys, key)
		}
	}
	return NotesFileChangedT{
		Path: path,
		Keys: keys,
	}
}

// notifyNotesFileChanged emits notesFileChanged for a watched file. A missing
// file is checked again after a delay, and reported deleted if still missing.
func (a *WApp) notifyNotesFileChanged(path string, emit func(NotesFileChangedT)) {
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		emit(a.notesFileChangedEvent(path))
		return
	}
	time.AfterFunc(notesDeletedFileDelay, func() {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			// Recreated: the event for its creation reports the change.
			return
		}
		event := a.notesFileChangedEvent(path)
		event.Deleted = true
		emit(event)
	})
}
