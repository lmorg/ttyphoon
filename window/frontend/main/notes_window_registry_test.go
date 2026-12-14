package mainwindow

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/lmorg/ttyphoon/utils/notes"
	"github.com/wailsapp/wails/v3/pkg/application"
)

func TestNotesWindowRegistryKeepsContextAndSingleDocumentOwner(t *testing.T) {
	first := notes.FileContext{
		PathProjectRoot: t.TempDir(),
		PathGlobalNotes: t.TempDir(),
		PathUserNotes:   t.TempDir(),
		GroupName:       "first",
	}

	second := notes.FileContext{
		PathProjectRoot: t.TempDir(),
		PathGlobalNotes: first.PathGlobalNotes,
		PathUserNotes:   t.TempDir(),
		GroupName:       "second",
	}
	registry := newNotesWindowRegistry()
	if err := registry.register("main", first); err != nil {
		t.Fatal(err)
	}
	if err := registry.register("detached", second); err != nil {
		t.Fatal(err)
	}
	registry.setHost("detached", "remote.example")
	if got := registry.host("detached"); got != "remote.example" {
		t.Fatalf("detached host = %q", got)
	}

	if got, ok := registry.context("main"); !ok || got != first {
		t.Fatalf("main context = %+v, %t; want %+v", got, ok, first)
	}
	if got, ok := registry.context("detached"); !ok || got != second {
		t.Fatalf("detached context = %+v, %t; want %+v", got, ok, second)
	}

	app := &WApp{}
	firstID := app.notesDocumentIdentity("$PROJECT/shared.md", first)
	secondID := app.notesDocumentIdentity("$PROJECT/shared.md", second)
	if firstID == "" || secondID == "" || firstID == secondID {
		t.Fatalf("project document IDs = %q and %q; want distinct non-empty IDs", firstID, secondID)
	}
	if want := notesDocumentID(filepath.Join(first.PathUserNotes, "shared.md")); app.notesDocumentIdentity("shared.md", first) != want {
		t.Fatalf("Notes document ID = %q, want %q", app.notesDocumentIdentity("shared.md", first), want)
	}

	owner, claimed, err := registry.claim("main", firstID)
	if err != nil || !claimed || owner != "main" {
		t.Fatalf("claim main = %q, %t, %v; want main, true, nil", owner, claimed, err)
	}
	owner, claimed, err = registry.claim("detached", firstID)
	if err != nil || claimed || owner != "main" {
		t.Fatalf("duplicate claim = %q, %t, %v; want existing owner main, false, nil", owner, claimed, err)
	}

	if err := registry.transfer(firstID, "main", "detached"); err != nil {
		t.Fatal(err)
	}
	if owner, ok := registry.owner(firstID); !ok || owner != "detached" {
		t.Fatalf("owner after transfer = %q, %t; want detached", owner, ok)
	}
	registry.releaseWindow("detached")
	if got := registry.host("detached"); got != "" {
		t.Fatalf("released window retained host %q", got)
	}
	if _, ok := registry.owner(firstID); ok {
		t.Fatal("released window still owns document")
	}
	if _, ok := registry.context("detached"); ok {
		t.Fatal("released window retained its context")
	}
	if got, ok := registry.context("main"); !ok || got != first {
		t.Fatalf("releasing detached window changed main context: %+v, %t", got, ok)
	}
}

func TestNotesDocumentMoveTransfersOwnershipAfterDestinationWatch(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "README.md")
	if err := os.WriteFile(path, []byte("# Notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	roots := notes.FileContext{PathProjectRoot: root}
	registry := newNotesWindowRegistry()
	if err := registry.register("main", roots); err != nil {
		t.Fatal(err)
	}
	if err := registry.register("destination", roots); err != nil {
		t.Fatal(err)
	}
	app := &WApp{
		homeDir:              t.TempDir(),
		notesWindows:         registry,
		notesMoves:           map[notesWindowID]notesDocumentMove{},
		notesWatchGeneration: map[notesWindowID]int{},
		notesWatchKeys:       map[notesWindowID]map[string][]string{},
	}
	documentID := app.notesDocumentIdentity("$PROJECT/README.md", roots)
	if _, claimed, err := registry.claim("main", documentID); err != nil || !claimed {
		t.Fatalf("claim source document = %t, %v", claimed, err)
	}
	app.notesMoves["destination"] = notesDocumentMove{
		token:       "move-token",
		source:      "main",
		destination: "destination",
		documentID:  documentID,
		path:        "$PROJECT/README.md",
		roots:       roots,
	}

	files := []NotesWatchedFileT{{Key: path, Path: "$PROJECT/README.md"}}
	if err := app.WatchNotesFilesForWindow("destination", 1, files); err != nil {
		t.Fatalf("register destination watch while source owns document: %v", err)
	}
	if owner, ok := registry.owner(documentID); !ok || owner != "main" {
		t.Fatalf("pending move owner = %q, %t; want main", owner, ok)
	}

	if err := app.CompleteNotesDocumentMove("destination", "move-token"); err != nil {
		t.Fatalf("complete move: %v", err)
	}
	if owner, ok := registry.owner(documentID); !ok || owner != "destination" {
		t.Fatalf("owner after move = %q, %t; want destination", owner, ok)
	}
	if err := app.WatchNotesFilesForWindow("main", 2, nil); err != nil {
		t.Fatalf("remove source watch after move: %v", err)
	}
	if owner, ok := registry.owner(documentID); !ok || owner != "destination" {
		t.Fatalf("source watch removal changed owner = %q, %t; want destination", owner, ok)
	}
}

func TestCapturedRemoteMoveRemainsBoundAfterMainContextChanges(t *testing.T) {
	roots := notes.FileContext{RemoteLocation: "remote", RemoteHome: "/home/user", PathProjectRoot: "/project"}
	registry := newNotesWindowRegistry()
	if err := registry.register("main", roots); err != nil {
		t.Fatal(err)
	}
	if err := registry.register("destination", roots); err != nil {
		t.Fatal(err)
	}
	app := &WApp{notesWindows: registry, notesMoves: map[notesWindowID]notesDocumentMove{}}
	app.remoteNotesLocations.byID = map[string]*remoteNotesLocation{
		"remote": {id: "remote", files: &remoteNotesFiles{filesystem: &trackedNotesFilesystem{}}},
	}
	documentID := app.notesDocumentIdentity("$PROJECT/README.md", roots)
	if _, claimed, err := registry.claim("main", documentID); err != nil || !claimed {
		t.Fatalf("claim source document = %t, %v", claimed, err)
	}
	app.notesMoves["destination"] = notesDocumentMove{
		token: "move-token", source: "main", destination: "destination",
		documentID: documentID, roots: roots, captured: true,
	}
	if err := registry.setContext("main", notes.FileContext{PathProjectRoot: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	files := []NotesWatchedFileT{{Key: "remote-key", Path: "$PROJECT/README.md", Context: &roots}}
	if err := app.WatchNotesFilesForWindow("destination", 1, files); err != nil {
		t.Fatal(err)
	}
	if len(app.notesWatchKeys["destination"]) != 0 {
		t.Fatal("remote document registered a local file watch")
	}
	if err := app.CompleteNotesDocumentMove("destination", "move-token"); err != nil {
		t.Fatal(err)
	}
	if owner, ok := registry.owner(documentID); !ok || owner != "destination" {
		t.Fatalf("owner after move = %q, %t; want destination", owner, ok)
	}
}

func TestDetachedWatchRejectsDifferentCapturedContext(t *testing.T) {
	roots := notes.FileContext{PathProjectRoot: t.TempDir()}
	registry := newNotesWindowRegistry()
	if err := registry.register("detached", roots); err != nil {
		t.Fatal(err)
	}
	app := &WApp{notesWindows: registry}
	other := notes.FileContext{PathProjectRoot: t.TempDir()}
	err := app.WatchNotesFilesForWindow("detached", 1, []NotesWatchedFileT{
		{Key: "file", Path: "$PROJECT/file.md", Context: &other},
	})
	if err == nil {
		t.Fatal("accepted a document context from another window")
	}
}

func TestCancelNotesDocumentMoveLeavesSourceOwner(t *testing.T) {
	roots := notes.FileContext{PathProjectRoot: t.TempDir()}
	registry := newNotesWindowRegistry()
	if err := registry.register("main", roots); err != nil {
		t.Fatal(err)
	}
	if err := registry.register("destination", roots); err != nil {
		t.Fatal(err)
	}
	app := &WApp{
		notesWindows: registry,
		notesMoves:   map[notesWindowID]notesDocumentMove{},
	}
	documentID := notesDocumentID(filepath.Join(roots.PathProjectRoot, "README.md"))
	if _, claimed, err := registry.claim("main", documentID); err != nil || !claimed {
		t.Fatalf("claim source document = %t, %v", claimed, err)
	}
	app.notesMoves["destination"] = notesDocumentMove{
		token:       "move-token",
		source:      "main",
		destination: "destination",
		documentID:  documentID,
		roots:       roots,
	}

	if err := app.CancelNotesDocumentMove("destination", "move-token", "load failed"); err != nil {
		t.Fatalf("cancel move: %v", err)
	}
	if owner, ok := registry.owner(documentID); !ok || owner != "main" {
		t.Fatalf("owner after cancellation = %q, %t; want main", owner, ok)
	}
	if _, ok := registry.context("destination"); ok {
		t.Fatal("cancelled destination remains registered")
	}
	if len(app.notesMoves) != 0 {
		t.Fatal("cancelled move remains pending")
	}
}

func TestOpenNotesDocumentWindowForWindowRejectsUnknownSource(t *testing.T) {
	app := &WApp{
		wailsApp:     &application.App{},
		mainWindow:   &application.WebviewWindow{},
		notesWindows: newNotesWindowRegistry(),
	}
	if _, err := app.OpenNotesDocumentWindowForWindow("$NOTES/readme.md", "missing"); err == nil {
		t.Fatal("OpenNotesDocumentWindowForWindow accepted an unknown source")
	}
}

func TestSaveCodeDialogForWindowRejectsUnknownWindow(t *testing.T) {
	app := NewWailsApp()
	if _, err := app.SaveCodeDialogForWindow("missing", "code.go"); err == nil {
		t.Fatal("SaveCodeDialogForWindow accepted an unknown window")
	}
}

func TestWindowPrintForWindowRejectsUnknownWindow(t *testing.T) {
	app := NewWailsApp()
	if err := app.WindowPrintForWindow("missing"); err == nil {
		t.Fatal("WindowPrintForWindow accepted an unknown window")
	}
}

func TestRunNoteForWindowRejectsUnknownWindow(t *testing.T) {
	app := NewWailsApp()
	if err := app.RunNoteForWindow("missing", "$PROJECT/run.md", "block", "run-id", "print(1)", "python"); err == nil {
		t.Fatal("RunNoteForWindow accepted an unknown window")
	}
}

func TestStopNotesWindowRunsCancelsOnlyOwnedRuns(t *testing.T) {
	app := NewWailsApp()
	firstContext, cancelFirst := context.WithCancel(context.Background())
	secondContext, cancelSecond := context.WithCancel(context.Background())
	defer cancelFirst()
	defer cancelSecond()
	app.notesKills["first-run"] = notesRun{windowID: "first", cancel: cancelFirst}
	app.notesKills["second-run"] = notesRun{windowID: "second", cancel: cancelSecond}

	app.stopNotesWindowRuns("first")
	select {
	case <-firstContext.Done():
	default:
		t.Fatal("closing a window did not cancel its run")
	}
	select {
	case <-secondContext.Done():
		t.Fatal("closing one window cancelled another window's run")
	default:
	}
}

func TestStopNotesWindowGrepCancelsOnlyOwnedRequests(t *testing.T) {
	app := NewWailsApp()
	firstContext, cancelFirst := context.WithCancel(context.Background())
	secondContext, cancelSecond := context.WithCancel(context.Background())
	defer cancelFirst()
	defer cancelSecond()
	app.notesGrepRequests["first"] = map[string]notesGrepRun{
		"first-search": {sequence: 1, cancel: cancelFirst},
	}
	app.notesGrepRequests["second"] = map[string]notesGrepRun{
		"second-search": {sequence: 2, cancel: cancelSecond},
	}

	app.stopNotesWindowGrep("first")
	select {
	case <-firstContext.Done():
	default:
		t.Fatal("closing a window did not cancel its search")
	}
	select {
	case <-secondContext.Done():
		t.Fatal("closing one window cancelled another window's search")
	default:
	}
	if _, closing := app.notesGrepClosing["first"]; !closing {
		t.Fatal("closing window was not marked as unavailable for new searches")
	}
}
