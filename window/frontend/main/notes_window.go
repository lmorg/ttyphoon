package mainwindow

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"

	"github.com/lmorg/ttyphoon/config"
	"github.com/lmorg/ttyphoon/utils/notes"
	runtime "github.com/lmorg/ttyphoon/utils/wailsruntime"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

type notesWindowBootstrap struct {
	ID        string            `json:"id"`
	Path      string            `json:"path"`
	Context   notes.FileContext `json:"context"`
	Host      string            `json:"host"`
	MoveToken string            `json:"moveToken,omitempty"`
	Project   string            `json:"project,omitempty"`
	ViewState json.RawMessage   `json:"viewState,omitempty"`
}

// OpenNotesDocumentWindow opens a document in a Notes-only window bound to the
// current main-window context. The caller must pass the context it observed
// when the user requested the operation.
func (a *WApp) OpenNotesDocumentWindow(path string, roots notes.FileContext) (string, error) {
	if a.wailsApp == nil || a.mainWindow == nil || a.notesWindows == nil {
		return "", errors.New("Notes window runtime is not ready")
	}
	mainContext, ok := a.notesWindows.context("main")
	if !ok || mainContext != roots {
		return "", errors.New("Notes context changed before the new window could open")
	}
	return a.openNotesDocumentWindow(path, roots, a.GetNotesHost())
}

// OpenNotesDocumentWindowForWindow opens a document using the immutable
// context captured by its source Notes window.
func (a *WApp) OpenNotesDocumentWindowForWindow(path, sourceWindowID string) (string, error) {
	if a.wailsApp == nil || a.mainWindow == nil || a.notesWindows == nil {
		return "", errors.New("Notes window runtime is not ready")
	}
	if sourceWindowID == "" {
		return "", errors.New("source Notes window ID is empty")
	}
	roots, ok := a.notesWindows.context(notesWindowID(sourceWindowID))
	if !ok {
		return "", errors.New("source Notes window is not registered")
	}
	return a.openNotesDocumentWindow(path, roots, a.notesWindowHost(notesWindowID(sourceWindowID)))
}

func (a *WApp) notesWindowHost(id notesWindowID) string {
	if id == "main" {
		return a.GetNotesHost()
	}
	return a.notesWindows.host(id)
}

func (a *WApp) openNotesDocumentWindow(path string, roots notes.FileContext, host string) (string, error) {
	resolvedPath := a.filePathForContext(path, roots, "")
	info, err := os.Stat(resolvedPath)
	if err != nil {
		return "", fmt.Errorf("open Notes document %q: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("Notes path %q is not a regular file", path)
	}

	documentID := a.notesDocumentIdentity(path, roots)
	if documentID == "" {
		return "", errors.New("Notes document path is invalid")
	}
	if owner, exists := a.notesWindows.owner(documentID); exists {
		if !a.focusNotesDocumentWindow(owner, path) {
			return "", fmt.Errorf("Notes document is already owned by unavailable window %q", owner)
		}
		return string(owner), nil
	}

	id, err := newNotesWindowID()
	if err != nil {
		return "", fmt.Errorf("create Notes window ID: %w", err)
	}
	if err := a.notesWindows.register(id, roots); err != nil {
		return "", err
	}
	a.notesWindows.setHost(id, host)
	a.refreshNotesFileIndexContexts()
	if owner, claimed, err := a.notesWindows.claim(id, documentID); err != nil || !claimed {
		a.notesWindows.releaseWindow(id)
		a.refreshNotesFileIndexContexts()
		if err != nil {
			return "", err
		}
		if !a.focusNotesDocumentWindow(owner, path) {
			return "", fmt.Errorf("Notes document is already owned by unavailable window %q", owner)
		}
		return string(owner), nil
	}

	bootstrap, err := json.Marshal(notesWindowBootstrap{ID: string(id), Path: path, Context: roots, Host: host})
	if err != nil {
		a.notesWindows.releaseWindow(id)
		a.refreshNotesFileIndexContexts()
		return "", fmt.Errorf("encode Notes window context: %w", err)
	}
	query := url.Values{"bootstrap": []string{string(bootstrap)}}
	windowName := "notes-" + string(id)
	window := a.wailsApp.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:          windowName,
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
	window.Focus()
	return string(id), nil
}

func (a *WApp) releaseNotesWindow(id notesWindowID) {
	a.cancelNotesMovesForWindow(id)
	a.notesWindowRunMu.Lock()
	if a.notesWindowRunClosing == nil {
		a.notesWindowRunClosing = make(map[notesWindowID]struct{})
	}
	a.notesWindowRunClosing[id] = struct{}{}
	a.stopNotesWindowRuns(id)
	a.notesWindowRunMu.Unlock()
	a.stopNotesWindowGrep(id)
	a.releaseNotesWindowLspDocuments(id)
	if a.notesWindows != nil {
		a.notesWindows.releaseWindow(id)
	}
	a.removeNotesWindowWatches(id)
	a.mdBaseDirMu.Lock()
	delete(a.mdBaseDirs, id)
	a.mdBaseDirMu.Unlock()
	a.refreshNotesFileIndexContexts()
}

func (a *WApp) notesWindowContext(windowID string) (notes.FileContext, bool) {
	if a.notesWindows == nil || windowID == "" {
		return notes.FileContext{}, false
	}
	return a.notesWindows.context(notesWindowID(windowID))
}

func newNotesWindowID() (notesWindowID, error) {
	var bytes [16]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		return "", err
	}
	return notesWindowID(hex.EncodeToString(bytes[:])), nil
}

func (a *WApp) focusNotesWindow(id notesWindowID) bool {
	if id == "main" {
		a.mainWindow.Focus()
		return true
	}
	window, exists := a.wailsApp.Window.GetByName("notes-" + string(id))
	if !exists {
		return false
	}
	window.Focus()
	return true
}

func (a *WApp) focusNotesDocumentWindow(id notesWindowID, path string) bool {
	if !a.focusNotesWindow(id) {
		return false
	}
	if a.ctx != nil {
		runtime.EventsEmit(a.ctx, "viewFileInNotesOpen", map[string]string{
			"windowID": string(id),
			"file":     path,
		})
	}
	return true
}
