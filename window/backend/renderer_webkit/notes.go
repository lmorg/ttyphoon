package rendererwebkit

import (
	"errors"
	"maps"

	"github.com/lmorg/ttyphoon/types"
	"github.com/lmorg/ttyphoon/utils/notes"
	"github.com/lmorg/ttyphoon/utils/remote"
	runtime "github.com/lmorg/ttyphoon/utils/wailsruntime"
)

// NotesPaneSnapshot is backend-only; the environment must not be sent to a
// renderer or logged.
type NotesPaneSnapshot struct {
	Host        string
	Directory   string
	Group       string
	Environment map[string]string `json:"-"`
	paneID      string
}

func (wr *webkitRender) CaptureNotesPane() (NotesPaneSnapshot, error) {
	if wr == nil {
		return NotesPaneSnapshot{}, errors.New("Notes renderer is unavailable")
	}
	tile := wr.notesActiveTile()
	if tile == nil || tile.Id() == "" {
		return NotesPaneSnapshot{}, errors.New("Notes terminal pane is unavailable")
	}
	term := tile.GetTerm()
	if term == nil {
		return NotesPaneSnapshot{}, errors.New("Notes terminal pane is unavailable")
	}
	snapshot := NotesPaneSnapshot{
		Host: notesTileHost(tile), Directory: tile.Pwd(), Group: tile.GroupName(),
		paneID: tile.Id(), Environment: maps.Clone(term.GetEnvVars()),
	}
	if !wr.NotesPaneSnapshotCurrent(snapshot) {
		return NotesPaneSnapshot{}, errors.New("Notes terminal pane changed while capturing its context")
	}
	return snapshot, nil
}

func (wr *webkitRender) NotesPaneSnapshotCurrent(snapshot NotesPaneSnapshot) bool {
	if wr == nil || snapshot.paneID == "" {
		return false
	}
	tile := wr.notesActiveTile()
	return tile != nil && tile.Id() == snapshot.paneID && notesTileHost(tile) == snapshot.Host &&
		tile.Pwd() == snapshot.Directory && tile.GroupName() == snapshot.Group
}

func (wr *webkitRender) RefreshNotes() {
	if wr == nil || wr.wapp == nil {
		return
	}
	wr.NotesFileContext()
}

func (wr *webkitRender) notesActiveTile() types.Tile {
	tile := wr.ActiveTile()
	if wr.tmux != nil {
		if pane, err := wr.tmux.ActivePane(); err == nil && pane != nil {
			tile = pane
		}
	}
	return tile
}

func notesTileHost(tile types.Tile) string {
	if tile == nil || tile.GetTerm() == nil {
		return ""
	}
	if term, ok := tile.GetTerm().(interface{ CurrentHost() string }); ok {
		return term.CurrentHost()
	}
	return ""
}

func (wr *webkitRender) NotesHost() string {
	if wr == nil {
		return ""
	}
	return notesTileHost(wr.notesActiveTile())
}

func (wr *webkitRender) NotesFileContext() notes.FileContext {
	if wr == nil {
		return notes.FileContext{}
	}
	wr.notesContextMu.Lock()
	defer wr.notesContextMu.Unlock()
	tile := wr.notesActiveTile()
	host := notesTileHost(tile)
	oldHost := wr.notesHost
	if host != wr.notesHost {
		wr.notesHost = host
		if wr.wapp != nil {
			runtime.EventsEmit(wr.wapp, "notesHostChanged", host)
		}
	}
	if tile == nil {
		return notes.FileContext{}
	}
	pwd, group := tile.Pwd(), tile.GroupName()
	_, isRemote, classifyErr := remote.ClassifyHost(host)
	if wr.notesResolved.PathGlobalNotes == "" || pwd != wr.notesPwd || group != wr.notesGroup || host != oldHost {
		wr.notesPwd, wr.notesGroup = pwd, group
		if classifyErr != nil || isRemote {
			wr.notesResolved = notes.ResolveDirectoryContext("", group)
		} else {
			wr.notesResolved = notes.ResolveFileContext(tile)
		}
	}
	if classifyErr == nil && isRemote {
		wr.notesResolved.PathProjectRoot = ""
		captureKey := host + "\x00" + tile.Id() + "\x00" + pwd + "\x00" + group
		if captureKey != wr.notesCaptureKey {
			wr.notesCaptureKey = captureKey
			if app, ok := wr.app.(interface{ CaptureRemoteNotesContextForCurrentPane() }); ok {
				app.CaptureRemoteNotesContextForCurrentPane()
			}
		}
	} else {
		wr.notesCaptureKey = ""
		if app, ok := wr.app.(interface{ CancelRemoteNotesContextCapture() }); ok {
			app.CancelRemoteNotesContextCapture()
		}
	}
	roots := wr.notesResolved
	if roots != wr.notesContext {
		wr.notesContext = roots
		if app, ok := wr.app.(interface{ SyncNotesContext(notes.FileContext) }); ok {
			app.SyncNotesContext(roots)
		}
		if wr.wapp != nil {
			runtime.EventsEmit(wr.wapp, "notesContextChanged", roots)
		}
	}
	return roots
}

func (wr *webkitRender) NotesWorkspaceContexts() []notes.FileContext {
	if wr == nil || wr.tmux == nil {
		return nil
	}
	contexts := []notes.FileContext{}
	for _, directory := range wr.tmux.WorkspaceDirectories() {
		contexts = append(contexts, notes.ResolveDirectoryContext(directory.Pwd, directory.GroupName))
	}
	return contexts
}

func (wr *webkitRender) NotesEditFile(filename string) {
	/*for _, tab := range wr.TerminalPaneTabs() {
		if tab.ID == "notes" {
			wr.ActivateTerminalPaneTab("notes")
			break
		}
	}*/
	runtime.EventsEmit(wr.wapp, "viewFileInNotesEdit", map[string]string{
		"windowID": "main",
		"file":     filename,
	})
}

func (wr *webkitRender) NotesCreateAndOpen(filename, content string) {
	runtime.EventsEmit(wr.wapp, "notesCreateAndOpen", map[string]string{
		"filename": filename,
		"contents": content,
	})
}

func (wr *webkitRender) NotesRecentFiles() {
	context := wr.NotesFileContext()
	notes.MigrateWorkspaceHistory(context.GroupName, context.PathProjectRoot)
	recent := notes.HistoryRecentFiles(context.GroupName)

	okFn := func(i int) {
		runtime.EventsEmit(wr.wapp, "viewFileInNotesOpen", map[string]string{
			"windowID": "main",
			"file":     recent[i],
		})
	}

	wr.openMenu("Recent files", recent, nil, nil, okFn, nil, false)
}

func (wr *webkitRender) NotesLspOptions() {
	if wr == nil || wr.wapp == nil {
		return
	}

	runtime.EventsEmit(wr.wapp, "notesShowLspOptions", map[string]string{"windowID": "main"})
}

func (wr *webkitRender) NotesLspFormatDocument() {
	if wr == nil || wr.wapp == nil {
		return
	}

	runtime.EventsEmit(wr.wapp, "notesRunLspFormatDocument", map[string]string{"windowID": "main"})
}

func (wr *webkitRender) NotesLspGoToSymbol() {
	if wr == nil || wr.wapp == nil {
		return
	}

	runtime.EventsEmit(wr.wapp, "notesRunLspGoToSymbol", map[string]string{"windowID": "main"})
}

func (wr *webkitRender) NotesLspGoToWorkspaceSymbol() {
	if wr == nil || wr.wapp == nil {
		return
	}

	runtime.EventsEmit(wr.wapp, "notesRunLspGoToWorkspaceSymbol", map[string]string{"windowID": "main"})
}
