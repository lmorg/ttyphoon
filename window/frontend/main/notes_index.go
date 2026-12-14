package mainwindow

import (
	"context"
	"errors"
	"path"
	"path/filepath"
	"strings"

	"github.com/lmorg/ttyphoon/utils/notes"
	runtime "github.com/lmorg/ttyphoon/utils/wailsruntime"
	renderwebkit "github.com/lmorg/ttyphoon/window/backend/renderer_webkit"
)

type NotesFilesSnapshot struct {
	Context   notes.FileContext         `json:"context"`
	Roots     []notes.FileIndexSnapshot `json:"roots"`
	Files     []string                  `json:"files"`
	State     string                    `json:"state"`
	Truncated bool                      `json:"truncated"`
	Error     string                    `json:"error"`
}

func (a *WApp) notesFileIndexLocked() *notes.FileIndex {
	if a.notesFileIndex == nil {
		a.notesFileIndex = notes.NewFileIndex(a.ctx, 16, 2, notes.ScanIndexRoot, func(event notes.FileIndexEvent) {
			if a.ctx != nil {
				runtime.EventsEmit(a.ctx, "notesFileIndexChanged", event)
			}
			if event.Progress == nil {
				a.refreshGitStatusForFileIndex(event.Root, event)
			}
		})
		a.notesIndexUnsubscribe = notes.SubscribeFileChanges(a.notesFileIndex.NotifyPaths)
		a.notesFileIndex.EnableWatching()
	}
	return a.notesFileIndex
}

func (a *WApp) remoteNotesIndexLocked(location string) (*notes.FileIndex, error) {
	if index := a.remoteNotesIndexes[location]; index != nil {
		return index, nil
	}
	remote, ok := a.remoteNotesLocations.get(location)
	if !ok {
		return nil, errors.New("remote Notes location is unavailable")
	}
	index := notes.NewFileIndexWithRootNormalizer(a.ctx, 16, 2, remote.files.scanProject, func(event notes.FileIndexEvent) {
		event.Location = location
		if a.ctx != nil {
			runtime.EventsEmit(a.ctx, "notesFileIndexChanged", event)
		}
	}, func(root string) string {
		if root == "" {
			return ""
		}
		return path.Clean(root)
	})
	if a.remoteNotesIndexes == nil {
		a.remoteNotesIndexes = make(map[string]*notes.FileIndex)
	}
	a.remoteNotesIndexes[location] = index
	return index, nil
}

func (a *WApp) refreshRemoteNotesIndex(roots notes.FileContext) {
	if roots.RemoteLocation == "" || roots.PathProjectRoot == "" {
		return
	}
	a.notesListMu.Lock()
	defer a.notesListMu.Unlock()
	if index := a.remoteNotesIndexes[roots.RemoteLocation]; index != nil && !a.notesIndexClosed {
		index.Refresh([]string{roots.PathProjectRoot})
	}
}

func (a *WApp) GetNotesFilesSnapshot(roots notes.FileContext, refresh bool) (NotesFilesSnapshot, error) {
	a.notesListMu.Lock()
	defer a.notesListMu.Unlock()
	if a.notesIndexClosed {
		return NotesFilesSnapshot{}, context.Canceled
	}
	if a.notesWindows == nil || !a.notesWindows.hasContext(roots) {
		return NotesFilesSnapshot{}, context.Canceled
	}
	index := a.notesFileIndexLocked()
	paths := notes.FileContextRoots(roots)
	if refresh {
		index.Refresh(paths)
	}
	snapshots := index.Snapshots(paths)
	if roots.RemoteLocation != "" && roots.PathProjectRoot != "" {
		if err := remoteNotesPath(roots.PathProjectRoot); err != nil {
			return NotesFilesSnapshot{}, err
		}
		remoteIndex, err := a.remoteNotesIndexLocked(roots.RemoteLocation)
		if err != nil {
			return NotesFilesSnapshot{}, err
		}
		a.activateNotesFileIndexContextsLocked(index)
		if refresh {
			remoteIndex.Refresh([]string{roots.PathProjectRoot})
		}
		a.notesWatchMu.Lock()
		if a.remoteNotesPollRoots == nil {
			a.remoteNotesPollRoots = map[string][]string{}
		}
		found := false
		for _, root := range a.remoteNotesPollRoots[roots.RemoteLocation] {
			if root == roots.PathProjectRoot {
				found = true
				break
			}
		}
		if !found {
			a.remoteNotesPollRoots[roots.RemoteLocation] = append(a.remoteNotesPollRoots[roots.RemoteLocation], roots.PathProjectRoot)
		}
		a.notesWatchMu.Unlock()
		for _, snapshot := range remoteIndex.Snapshots([]string{roots.PathProjectRoot}) {
			snapshot.Location = roots.RemoteLocation
			snapshots = append(snapshots, snapshot)
		}
	}
	return composeNotesFilesSnapshot(roots, snapshots), nil
}

func (a *WApp) PrioritizeNotesDirectory(roots notes.FileContext, category, relative string) error {
	a.notesListMu.Lock()
	defer a.notesListMu.Unlock()
	if a.notesIndexClosed || a.notesWindows == nil || !a.notesWindows.hasContext(roots) {
		return context.Canceled
	}
	root := ""
	switch category {
	case "$PROJECT":
		root = roots.PathProjectRoot
	case "$NOTES":
		root = roots.PathUserNotes
	case "$GLOBAL":
		root = roots.PathGlobalNotes
	default:
		return errors.New("unknown Notes directory category")
	}
	if root == "" {
		return errors.New("Notes directory root is unavailable")
	}
	index := a.notesFileIndexLocked()
	if category == "$PROJECT" && roots.RemoteLocation != "" {
		var err error
		index, err = a.remoteNotesIndexLocked(roots.RemoteLocation)
		if err != nil {
			return err
		}
		return index.PrioritizeDirectory(root, relative)
	}
	return index.PrioritizeDirectory(root, filepath.FromSlash(relative))
}

func composeNotesFilesSnapshot(roots notes.FileContext, snapshots []notes.FileIndexSnapshot) NotesFilesSnapshot {
	result := NotesFilesSnapshot{Context: roots, Roots: snapshots, Files: []string{}, State: "ready"}
	type indexKey struct{ location, root string }
	byRoot := make(map[indexKey]notes.FileIndexSnapshot)
	busy := false
	errors := []string{}
	for _, snapshot := range snapshots {
		byRoot[indexKey{snapshot.Location, snapshot.Root}] = snapshot
		busy = busy || snapshot.State == "scanning" || snapshot.State == "refreshing"
		result.Truncated = result.Truncated || snapshot.Truncated
		if snapshot.Error != "" {
			errors = append(errors, snapshot.Root+": "+snapshot.Error)
		}
	}
	for _, section := range []struct {
		path      string
		prefix    string
		recursive bool
	}{
		{roots.PathGlobalNotes, "$GLOBAL", false},
		{roots.PathUserNotes, "$NOTES", false},
		{roots.PathProjectRoot, "$PROJECT", true},
	} {
		if section.path == "" {
			continue
		}
		if section.prefix == "$PROJECT" && roots.RemoteLocation != "" {
			for _, file := range byRoot[indexKey{roots.RemoteLocation, path.Clean(section.path)}].Files {
				result.Files = append(result.Files, "$PROJECT/"+file)
			}
			continue
		}
		root, err := filepath.Abs(section.path)
		if err != nil {
			continue
		}
		for _, file := range byRoot[indexKey{"", filepath.Clean(root)}].Files {
			if !section.recursive && strings.ContainsAny(file, `/\`) {
				continue
			}
			result.Files = append(result.Files, section.prefix+string(filepath.Separator)+file)
		}
	}
	result.Error = strings.Join(errors, "\n")
	switch {
	case busy && len(result.Files) > 0:
		result.State = "refreshing"
	case busy:
		result.State = "scanning"
	case result.Error != "":
		result.State = "error"
	case result.Truncated:
		result.State = "truncated"
	}
	return result
}

func (a *WApp) prewarmNotesFiles(renderer interface{ NotesWorkspaceContexts() []notes.FileContext }) {
	if current, ok := renderwebkit.CurrentRenderer(); ok {
		current.NotesFileContext()
	}
	paths := []string{}
	for _, roots := range renderer.NotesWorkspaceContexts() {
		paths = append(paths, notes.FileContextRoots(roots)...)
	}
	a.notesListMu.Lock()
	defer a.notesListMu.Unlock()
	if a.notesIndexClosed {
		return
	}
	a.notesFileIndexLocked().Prewarm(paths)
}
