package mainwindow

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"time"

	"github.com/lmorg/ttyphoon/config"
	"github.com/lmorg/ttyphoon/utils/notes"
	runtime "github.com/lmorg/ttyphoon/utils/wailsruntime"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

const notesDocumentMoveTimeout = 30 * time.Second

type notesDocumentMove struct {
	token       string
	source      notesWindowID
	destination notesWindowID
	documentID  notesDocumentID
	path        string
	project     string
	roots       notes.FileContext
	captured    bool
	timeout     *time.Timer
}

type notesDocumentMoveEvent struct {
	SourceWindowID      string `json:"sourceWindowID"`
	DestinationWindowID string `json:"destinationWindowID"`
	Path                string `json:"path"`
	Project             string `json:"project"`
	Location            string `json:"location,omitempty"`
	Error               string `json:"error,omitempty"`
}

// BeginNotesDocumentMove creates a destination Notes window without claiming
// the document. Ownership stays with the source until the destination reports
// that it has loaded and registered its watch.
func (a *WApp) BeginNotesDocumentMove(path, project, sourceWindowID, viewStateJSON string) (string, error) {
	if a.notesWindows == nil {
		return "", errors.New("Notes move runtime is not ready")
	}
	roots, exists := a.notesWindows.context(notesWindowID(sourceWindowID))
	if !exists {
		return "", errors.New("source Notes window is not registered")
	}
	return a.beginNotesDocumentMove(path, project, sourceWindowID, viewStateJSON, roots, false)
}

// BeginNotesDocumentMoveForContext moves a document using its captured context.
func (a *WApp) BeginNotesDocumentMoveForContext(path, project, sourceWindowID, viewStateJSON string, roots notes.FileContext) (string, error) {
	return a.beginNotesDocumentMove(path, project, sourceWindowID, viewStateJSON, roots, true)
}

func (a *WApp) beginNotesDocumentMove(path, project, sourceWindowID, viewStateJSON string, roots notes.FileContext, captured bool) (string, error) {
	if a.wailsApp == nil || a.notesWindows == nil || path == "" || sourceWindowID == "" {
		return "", errors.New("Notes move runtime is not ready")
	}
	var viewState json.RawMessage
	if viewStateJSON != "" {
		if !json.Valid([]byte(viewStateJSON)) {
			return "", errors.New("Notes editor view state is invalid")
		}
		viewState = json.RawMessage(viewStateJSON)
	}

	source := notesWindowID(sourceWindowID)
	currentRoots, exists := a.notesWindows.context(source)
	if !exists {
		return "", errors.New("source Notes window is not registered")
	}
	if (!captured || source != "main") && currentRoots != roots {
		return "", errors.New("source Notes context changed before the move could start")
	}
	documentID := a.notesDocumentIdentityWithProject(path, roots, project)
	if documentID == "" {
		return "", errors.New("Notes document path is invalid")
	}
	if owner, owned := a.notesWindows.owner(documentID); !owned || owner != source {
		return "", errors.New("source Notes window does not own this document")
	}
	info, err := a.notesFileStatForContext(path, roots, project)
	if err != nil {
		return "", fmt.Errorf("open Notes document %q: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("Notes path %q is not a regular file", path)
	}

	id, err := newNotesWindowID()
	if err != nil {
		return "", fmt.Errorf("create Notes window ID: %w", err)
	}
	token, err := newNotesWindowID()
	if err != nil {
		return "", fmt.Errorf("create Notes move token: %w", err)
	}
	if err := a.notesWindows.register(id, roots); err != nil {
		return "", err
	}
	host := a.notesWindowHost(source)
	if captured {
		host = roots.RemoteHost
	}
	a.notesWindows.setHost(id, host)

	a.notesMoveMu.Lock()
	if a.notesMoves == nil {
		a.notesMoves = map[notesWindowID]notesDocumentMove{}
	}
	for _, pending := range a.notesMoves {
		if pending.documentID == documentID {
			a.notesMoveMu.Unlock()
			a.notesWindows.releaseWindow(id)
			return "", errors.New("a move for this Notes document is already in progress")
		}
	}
	if owner, owned := a.notesWindows.owner(documentID); !owned || owner != source {
		a.notesMoveMu.Unlock()
		a.notesWindows.releaseWindow(id)
		return "", errors.New("Notes document ownership changed before the move could start")
	}
	move := notesDocumentMove{
		token:       string(token),
		source:      source,
		destination: id,
		documentID:  documentID,
		path:        path,
		project:     project,
		roots:       roots,
		captured:    captured,
	}
	a.notesMoves[id] = move
	a.notesMoveMu.Unlock()

	bootstrap, err := json.Marshal(notesWindowBootstrap{
		ID:        string(id),
		Path:      path,
		Context:   roots,
		Host:      host,
		MoveToken: string(token),
		Project:   project,
		ViewState: viewState,
	})
	if err != nil {
		a.cancelNotesDocumentMove(id, string(token), "failed to encode Notes move", false)
		return "", fmt.Errorf("encode Notes window context: %w", err)
	}
	query := url.Values{"bootstrap": []string{string(bootstrap)}}
	window := a.wailsApp.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:          "notes-" + string(id),
		Title:         filepath.Base(path),
		Width:         1280,
		Height:        800,
		AlwaysOnTop:   config.Config.Window.AlwaysOnTop,
		URL:           "/notes-window.html?" + query.Encode(),
		DisableResize: false,
	})
	window.RegisterHook(events.Common.WindowClosing, func(*application.WindowEvent) {
		a.releaseNotesWindow(id)
	})
	a.refreshNotesFileIndexContexts()
	a.notesMoveMu.Lock()
	if pending, ok := a.notesMoves[id]; ok && pending.token == string(token) {
		pending.timeout = time.AfterFunc(notesDocumentMoveTimeout, func() {
			a.cancelNotesDocumentMove(id, string(token), "destination Notes window did not become ready in time", true)
		})
		a.notesMoves[id] = pending
	}
	a.notesMoveMu.Unlock()
	window.Focus()
	return string(id), nil
}

// CompleteNotesDocumentMove transfers ownership after the destination has
// loaded the file and registered its watcher.
func (a *WApp) CompleteNotesDocumentMove(windowID, token string) error {
	destination := notesWindowID(windowID)
	a.notesMoveMu.Lock()
	move, exists := a.notesMoves[destination]
	if !exists || move.token != token {
		a.notesMoveMu.Unlock()
		return errors.New("Notes move is no longer pending")
	}
	if roots, ok := a.notesWindows.context(move.source); !ok || (!move.captured && roots != move.roots) {
		a.notesMoveMu.Unlock()
		return errors.New("source Notes context changed before the move completed")
	}
	if !a.notesMoveDestinationReady(move) {
		a.notesMoveMu.Unlock()
		return errors.New("destination Notes document is not ready")
	}
	if err := a.notesWindows.transfer(move.documentID, move.source, move.destination); err != nil {
		a.notesMoveMu.Unlock()
		return err
	}
	delete(a.notesMoves, destination)
	if move.timeout != nil {
		move.timeout.Stop()
	}
	a.notesMoveMu.Unlock()
	a.emitNotesDocumentMove("notesDocumentMoveCommitted", move, "")
	return nil
}

// CancelNotesDocumentMove discards an uncommitted destination and leaves
// document ownership with the source.
func (a *WApp) CancelNotesDocumentMove(windowID, token, reason string) error {
	if reason == "" {
		reason = "destination Notes window failed to load"
	}
	destination := notesWindowID(windowID)
	a.notesMoveMu.Lock()
	move, exists := a.notesMoves[destination]
	a.notesMoveMu.Unlock()
	if !exists || move.token != token {
		return errors.New("Notes move is no longer pending")
	}
	a.cancelNotesDocumentMove(destination, token, reason, true)
	return nil
}

func (a *WApp) notesMoveDestinationReady(move notesDocumentMove) bool {
	a.notesWatchMu.Lock()
	defer a.notesWatchMu.Unlock()
	_, ready := a.notesWatchDocuments[move.destination][move.documentID]
	return ready
}

func (a *WApp) pendingNotesMoveAllowsWatch(windowID notesWindowID, documentIDs []notesDocumentID) bool {
	a.notesMoveMu.Lock()
	move, exists := a.notesMoves[windowID]
	a.notesMoveMu.Unlock()
	if !exists || len(documentIDs) != 1 || documentIDs[0] != move.documentID {
		return false
	}
	owner, owned := a.notesWindows.owner(move.documentID)
	return owned && owner == move.source
}

func (a *WApp) cancelNotesMovesForWindow(windowID notesWindowID) {
	a.notesMoveMu.Lock()
	moves := make([]notesDocumentMove, 0)
	for _, move := range a.notesMoves {
		if move.source == windowID || move.destination == windowID {
			moves = append(moves, move)
		}
	}
	a.notesMoveMu.Unlock()
	for _, move := range moves {
		closeDestination := move.source == windowID && move.destination != windowID
		reason := "source Notes window closed before the move completed"
		if move.destination == windowID {
			reason = "destination Notes window closed before the move completed"
		}
		a.cancelNotesDocumentMove(move.destination, move.token, reason, closeDestination)
	}
}

func (a *WApp) cancelNotesDocumentMove(destination notesWindowID, token, reason string, closeDestination bool) {
	a.notesMoveMu.Lock()
	move, exists := a.notesMoves[destination]
	if !exists || move.token != token {
		a.notesMoveMu.Unlock()
		return
	}
	delete(a.notesMoves, destination)
	if move.timeout != nil {
		move.timeout.Stop()
	}
	a.notesMoveMu.Unlock()
	a.emitNotesDocumentMove("notesDocumentMoveCancelled", move, reason)
	if !closeDestination {
		return
	}
	if a.wailsApp != nil {
		if window, ok := a.wailsApp.Window.GetByName("notes-" + string(destination)); ok {
			window.Close()
			return
		}
	}
	a.releaseNotesWindow(destination)
}

func (a *WApp) emitNotesDocumentMove(name string, move notesDocumentMove, message string) {
	if a.ctx == nil {
		return
	}
	location := ""
	if isRemoteNotesPath(move.path, move.roots) {
		location = move.roots.RemoteLocation
	}
	runtime.EventsEmit(a.ctx, name, notesDocumentMoveEvent{
		SourceWindowID:      string(move.source),
		DestinationWindowID: string(move.destination),
		Path:                move.path,
		Project:             move.project,
		Location:            location,
		Error:               message,
	})
}
