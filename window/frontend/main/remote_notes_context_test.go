package mainwindow

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/adrg/xdg"
	appMetadata "github.com/lmorg/ttyphoon/app"
	"github.com/lmorg/ttyphoon/config"
	"github.com/lmorg/ttyphoon/utils/filesystem"
	"github.com/lmorg/ttyphoon/utils/notes"
	"github.com/lmorg/ttyphoon/utils/remote"
)

func loadRemoteNotesTestConfig(t *testing.T, contents string) {
	t.Helper()
	previousDirs := xdg.ConfigDirs
	xdg.ConfigDirs = []string{t.TempDir()}
	t.Cleanup(func() {
		xdg.ConfigDirs = previousDirs
		if err := config.LoadConfig(); err != nil {
			t.Errorf("restore configuration: %v", err)
		}
	})
	dir := filepath.Join(xdg.ConfigDirs[0], appMetadata.DirName)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "test.yaml"), []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	if err := config.LoadConfig(); err != nil {
		t.Fatal(err)
	}
}

func TestRemoteNotesPollingRotatesPastDocumentLimit(t *testing.T) {
	loadRemoteNotesTestConfig(t, "Remote:\n  Notes:\n    PollDocumentLimit: 3\n    MaxPollFileSizeMB: 1\n")
	documentLimit := config.RemoteSettings().Notes.PollDocumentLimit
	files := &remoteNotesFiles{filesystem: mappedRemoteNotesFS{filesystem.Local(), t.TempDir()}}
	app := &WApp{
		remoteNotesWatchKeys: map[notesWindowID]map[string][]remoteNotesDocumentWatch{"main": {"remote": {}}},
	}
	for i := 0; i < documentLimit+2; i++ {
		name := fmt.Sprintf("/project/%02d.md", i)
		if err := files.write(name, []byte("before")); err != nil {
			t.Fatal(err)
		}
		app.remoteNotesWatchKeys["main"]["remote"] = append(app.remoteNotesWatchKeys["main"]["remote"],
			remoteNotesDocumentWatch{Location: "remote", Path: name, Key: name})
	}
	app.remoteNotesLocations.byID = map[string]*remoteNotesLocation{"remote": {id: "remote", files: files}}
	app.pollRemoteNotesOnce(context.Background())
	if len(app.remoteNotesPollState) != documentLimit {
		t.Fatalf("first pass checked %d files", len(app.remoteNotesPollState))
	}
	app.pollRemoteNotesOnce(context.Background())
	if len(app.remoteNotesPollState) != documentLimit+2 {
		t.Fatal("files beyond the first batch were starved")
	}
	last := fmt.Sprintf("/project/%02d.md", documentLimit+1)
	if err := files.write(last, []byte("after")); err != nil {
		t.Fatal(err)
	}
	var changes []NotesFileChangedT
	for range 2 {
		changes = append(changes, app.pollRemoteNotesOnce(context.Background())...)
	}
	if len(changes) != 1 || changes[0].Path != last {
		t.Fatalf("later-batch change was not detected: %+v", changes)
	}
	if err := files.write(last, []byte(strings.Repeat("x", (1<<20)+1))); err != nil {
		t.Fatal(err)
	}
	if _, err := remoteNotesReadBounded(context.Background(), files, last); err == nil {
		t.Fatal("polling ignored configured file size limit")
	}
}

func TestRemoteNotesRenameAndDeleteReconcileHistory(t *testing.T) {
	files := &remoteNotesFiles{filesystem: mappedRemoteNotesFS{filesystem.Local(), t.TempDir()}}
	roots := notes.FileContext{
		RemoteLocation: "remote", RemoteIdentity: t.TempDir(), PathProjectRoot: "/project", RemoteHome: "/home/user",
	}
	app := &WApp{}
	app.remoteNotesLocations.byID = map[string]*remoteNotesLocation{"remote": {id: "remote", files: files}}
	for _, name := range []string{"keep.md", "old/a.md", "old/b.md"} {
		if err := files.write("/project/"+name, []byte("text")); err != nil {
			t.Fatal(err)
		}
		if err := app.NotesHistoryAddPositionForContext(roots, "$PROJECT/"+name, 27); err != nil {
			t.Fatal(err)
		}
	}
	other := roots
	other.RemoteIdentity = roots.RemoteIdentity + "-other"
	if err := app.NotesHistoryAddPositionForContext(other, "$PROJECT/old/b.md", 9); err != nil {
		t.Fatal(err)
	}
	if err := app.RenameFileForContext("$PROJECT/old", "$PROJECT/new", roots); err != nil {
		t.Fatal(err)
	}
	current, err := app.NotesHistoryCurrentPositionForContext(roots)
	if err != nil || current.File != "$PROJECT/new/b.md" || current.Line != 27 {
		t.Fatalf("renamed history = %+v, %v", current, err)
	}
	if err := app.DeleteFileForContext("$PROJECT/new/b.md", roots); err != nil {
		t.Fatal(err)
	}
	current, err = app.NotesHistoryCurrentPositionForContext(roots)
	if err != nil || current.File != "$PROJECT/new/a.md" {
		t.Fatalf("surviving history = %+v, %v", current, err)
	}
	current, err = app.NotesHistoryCurrentPositionForContext(other)
	if err != nil || current.File != "$PROJECT/old/b.md" || current.Line != 9 {
		t.Fatalf("other destination history was changed: %+v, %v", current, err)
	}
}

type trackedNotesFilesystem struct {
	filesystem.Filesystem
	closes atomic.Int32
}

func TestRemoteNotesHistoryFailureReportsCompletedMutation(t *testing.T) {
	files := &remoteNotesFiles{filesystem: mappedRemoteNotesFS{filesystem.Local(), t.TempDir()}}
	roots := notes.FileContext{RemoteLocation: "remote", RemoteIdentity: t.TempDir(), PathProjectRoot: "/project"}
	app := &WApp{}
	app.remoteNotesLocations.byID = map[string]*remoteNotesLocation{"remote": {id: "remote", files: files}}
	if err := files.write("/project/old.md", []byte("text")); err != nil {
		t.Fatal(err)
	}
	workspace, err := remoteNotesHistoryWorkspace(roots)
	if err != nil {
		t.Fatal(err)
	}
	if err := notes.HistoryListAddAt(workspace, "remote-note:!", 27); err != nil {
		t.Fatal(err)
	}
	err = app.RenameFileForContext("$PROJECT/old.md", "$PROJECT/new.md", roots)
	if err == nil || !strings.Contains(err.Error(), "remote file changed, but history reconciliation failed") {
		t.Fatalf("mutation/history failure = %v", err)
	}
	if _, err := files.filesystem.Stat("/project/new.md"); err != nil {
		t.Fatalf("successful mutation was not preserved: %v", err)
	}
	if got := notes.HistoryListCurrentEntry(workspace); got.Filename != "remote-note:!" || got.Line != 27 {
		t.Fatalf("failed reconciliation changed history: %+v", got)
	}
}

func TestRemoteNotesDestinationIdentityDistinguishesSSHAccounts(t *testing.T) {
	first := remote.Destination{Host: "alias", User: "first", Address: "host.example", Port: 22}
	second := first
	second.User = "second"
	firstID, err := remoteNotesDestinationIdentity(first)
	if err != nil {
		t.Fatal(err)
	}
	again, err := remoteNotesDestinationIdentity(first)
	if err != nil {
		t.Fatal(err)
	}
	secondID, err := remoteNotesDestinationIdentity(second)
	if err != nil {
		t.Fatal(err)
	}
	if firstID != again || firstID == secondID {
		t.Fatal("destination identities do not preserve SSH account distinctions")
	}
}

func TestRemoteNotesLocalServicesFailClosed(t *testing.T) {
	root := t.TempDir()
	roots := notes.FileContext{PathProjectRoot: root, RemoteLocation: "remote", RemoteIdentity: "destination"}
	a := &WApp{notesContext: roots, notesWindows: newNotesWindowRegistry()}
	if err := a.notesWindows.register("detached", roots); err != nil {
		t.Fatal(err)
	}
	if err := a.runNote("main", roots, "$PROJECT/test.py", "id", "run", "print(1)", "python"); err == nil {
		t.Fatal("remote run was accepted")
	}
	if result := a.runFunction(roots, "$PROJECT/test.py", "f", "cell", "print(1)", nil, "python"); !result.IsError {
		t.Fatal("remote function was accepted")
	}
	if result := a.formatCodeBlock(roots, "$PROJECT/test.py", "id", "print(1)", "python"); result.Err == "" {
		t.Fatal("remote block formatter was accepted")
	}
	if result := a.formatNotesContent(roots, "$PROJECT/test.py", "print(1)", "python"); result.Err == "" {
		t.Fatal("remote document formatter was accepted")
	}
	if err := a.NotesGrepStreamForWindow("main", "request", "test", NotesGrepOptionsT{}); err == nil {
		t.Fatal("remote search was accepted")
	}
	if _, _, err := a.notesWindowLspPath("detached", "$PROJECT/test.py"); err == nil {
		t.Fatal("remote language service path was accepted")
	}
}

func TestRemoteNotesPersistenceIsScopedByDestination(t *testing.T) {
	root := t.TempDir()
	first := notes.FileContext{PathProjectRoot: root, GroupName: "workspace", RemoteLocation: "one", RemoteIdentity: "destination-one"}
	second := first
	second.RemoteLocation, second.RemoteIdentity = "two", "destination-two"
	a := &WApp{}
	if _, err := a.GetDocumentCacheForContext(first, "$PROJECT/test.md"); err != nil {
		t.Fatal(err)
	}
	if err := a.SetDocumentCacheForContext(first, "$PROJECT/test.md", &notes.DocumentCacheT{DocumentTab: "editor"}); err != nil {
		t.Fatal(err)
	}
	other, err := a.GetDocumentCacheForContext(second, "$PROJECT/test.md")
	if err != nil || other.DocumentTab != "" {
		t.Fatalf("other destination cache = %+v, %v", other, err)
	}
	local, err := a.GetDocumentCacheForContext(notes.FileContext{PathProjectRoot: root}, "$PROJECT/test.md")
	if err != nil || local.DocumentTab != "" {
		t.Fatalf("local cache = %+v, %v", local, err)
	}
	if err := a.NotesHistoryAddPositionForContext(first, "$PROJECT/test.md", 7); err != nil {
		t.Fatal(err)
	}
	position, err := a.NotesHistoryCurrentPositionForContext(first)
	if err != nil || position.File != "$PROJECT/test.md" || position.Line != 7 {
		t.Fatalf("remote history = %+v, %v", position, err)
	}
	position, err = a.NotesHistoryCurrentPositionForContext(second)
	if err != nil || position.File != "" {
		t.Fatalf("other destination history = %+v, %v", position, err)
	}
	first.RemoteIdentity = ""
	if _, err := a.GetDocumentCacheForContext(first, "$PROJECT/test.md"); err == nil {
		t.Fatal("cache accepted a remote context without identity")
	}
	if err := a.NotesHistoryAddPositionForContext(first, "$PROJECT/test.md", 1); err == nil {
		t.Fatal("history accepted a remote context without identity")
	}
}

func TestRemoteContextLocalNoteMutationsDoNotChangeLocalHistory(t *testing.T) {
	dir := t.TempDir()
	filename := filepath.Join(dir, "note.md")
	if err := os.WriteFile(filename, []byte("note"), 0600); err != nil {
		t.Fatal(err)
	}
	group := "remote-local-note-" + dir
	if err := notes.HistoryListAddAt(group, filename, 1); err != nil {
		t.Fatal(err)
	}
	roots := notes.FileContext{PathUserNotes: dir, PathProjectRoot: dir, GroupName: group, RemoteLocation: "remote", RemoteIdentity: "destination"}
	a := &WApp{}
	if err := a.RenameFileForContext("$NOTES/note.md", "$NOTES/renamed.md", roots); err != nil {
		t.Fatal(err)
	}
	if got := notes.HistoryListCurrentEntry(group).Filename; got != filename {
		t.Fatalf("local history was modified: %q", got)
	}
	if err := a.DeleteFileForContext("$NOTES/renamed.md", roots); err != nil {
		t.Fatal(err)
	}
	if got := notes.HistoryListCurrentEntry(group).Filename; got != filename {
		t.Fatalf("local history was modified: %q", got)
	}
}

func (f *trackedNotesFilesystem) Close() error {
	f.closes.Add(1)
	return nil
}

func TestRemoteNotesLocationsRetainSessionIdentity(t *testing.T) {
	var locations remoteNotesLocations
	firstSession := &remote.Session{Destination: remote.Destination{Host: "one", User: "user", Address: "one", Port: 22}}
	secondSession := &remote.Session{Destination: remote.Destination{Host: "two", User: "user", Address: "two", Port: 22}}
	firstFS := &trackedNotesFilesystem{}
	first, err := locations.retain(context.Background(), firstSession, &remoteNotesFiles{filesystem: firstFS})
	if err != nil {
		t.Fatal(err)
	}
	duplicateFS := &trackedNotesFilesystem{}
	duplicate, err := locations.retain(context.Background(), firstSession, &remoteNotesFiles{filesystem: duplicateFS})
	if err != nil || duplicate != first || duplicateFS.closes.Load() != 1 {
		t.Fatalf("same session was not reused: %v, %v", duplicate, err)
	}
	secondFS := &trackedNotesFilesystem{}
	second, err := locations.retain(context.Background(), secondSession, &remoteNotesFiles{filesystem: secondFS})
	if err != nil || second.id == first.id {
		t.Fatalf("different session identity = %v, %v", second, err)
	}
	if first.identity == "" || first.identity == second.identity {
		t.Fatal("different destinations did not receive distinct persistent identities")
	}
	if got, ok := locations.get(first.id); !ok || got != first {
		t.Fatal("retained location could not be retrieved")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cancelledFS := &trackedNotesFilesystem{}
	if _, err := locations.retain(ctx, &remote.Session{}, &remoteNotesFiles{filesystem: cancelledFS}); !errors.Is(err, context.Canceled) || cancelledFS.closes.Load() != 1 {
		t.Fatalf("cancelled capture was not closed: %v", err)
	}
	if err := locations.close(); err != nil {
		t.Fatal(err)
	}
	if firstFS.closes.Load() != 1 || secondFS.closes.Load() != 1 {
		t.Fatal("retained channels were not closed")
	}
	if _, ok := locations.get(first.id); ok {
		t.Fatal("closed location was returned")
	}
	afterClose := &trackedNotesFilesystem{}
	if _, err := locations.retain(context.Background(), firstSession, &remoteNotesFiles{filesystem: afterClose}); err == nil || afterClose.closes.Load() != 1 {
		t.Fatalf("closed store retained a channel: %v", err)
	}
}

type stalledNotesFilesystem struct {
	filesystem.Filesystem
	started chan struct{}
	closed  chan struct{}
	once    sync.Once
}

func (f *stalledNotesFilesystem) Stat(string) (fs.FileInfo, error) {
	close(f.started)
	<-f.closed
	return nil, errors.New("SFTP channel closed")
}

func (f *stalledNotesFilesystem) Close() error {
	f.once.Do(func() { close(f.closed) })
	return nil
}

func TestRemoteNotesDiscoveryCancelsStalledFilesystem(t *testing.T) {
	filesystem := &stalledNotesFilesystem{started: make(chan struct{}), closed: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() {
		_, err := discoverRemoteNotesProject(ctx, &remoteNotesFiles{filesystem: filesystem}, "/project", "/home/user")
		result <- err
	}()
	<-filesystem.started
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled discovery = %v", err)
		}

	case <-time.After(5 * time.Second):
		t.Fatal("stalled discovery did not cancel")
	}
}

func TestRemoteNotesDiscoveryUsesRemoteFilesystem(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "home", "user", "project", ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	f := mappedRemoteNotesFS{filesystem.Local(), root}
	project, err := discoverRemoteNotesProject(context.Background(), &remoteNotesFiles{filesystem: f}, "/home/user/project/src", "/home/user")
	if err != nil || project != "/home/user/project" {
		t.Fatalf("remote project = %q, %v", project, err)
	}
}

func TestRemoteNotesCaptureRejectsInvalidDirectory(t *testing.T) {
	a := &WApp{}
	if _, err := a.captureRemoteNotesContext(context.Background(), "remote.example", "relative", nil); err == nil {
		t.Fatal("accepted a relative remote working directory")
	}
}

func TestRemoteNotesContextIsAccepted(t *testing.T) {
	a := &WApp{projRoot: "/local", groupName: "local"}
	a.SyncNotesContext(notes.FileContext{RemoteLocation: "remote", PathProjectRoot: "/remote"})
	if got := a.currentNotesContext(); got.PathProjectRoot != "/remote" || got.RemoteLocation != "remote" {
		t.Fatalf("remote context was not enabled: %+v", got)
	}
}

func TestCancelRemoteNotesContextCaptureInvalidatesStaleCapture(t *testing.T) {
	app := &WApp{}
	app.remoteCaptureMu.Lock()
	app.remoteCaptureSeq = 4
	app.remoteCaptureMu.Unlock()
	app.CancelRemoteNotesContextCapture()
	app.remoteCaptureMu.Lock()
	got := app.remoteCaptureSeq
	app.remoteCaptureMu.Unlock()
	if got != 5 {
		t.Fatalf("capture sequence = %d, want 5", got)
	}
}

func TestRemoteNotesPollingDetectsExternalChangeAndDeletion(t *testing.T) {
	root := t.TempDir()
	filesystem := mappedRemoteNotesFS{Filesystem: filesystem.Local(), root: root}
	files := &remoteNotesFiles{filesystem: filesystem}
	if err := files.write("/project/a.md", []byte("before")); err != nil {
		t.Fatal(err)
	}
	app := &WApp{
		ctx: context.Background(),
		remoteNotesWatchKeys: map[notesWindowID]map[string][]remoteNotesDocumentWatch{
			"main": {
				"first": {{
					Location: "first", Path: "/project/a.md", Key: "doc-a",
					Keys: []string{"doc-a"},
				}},
			},
		},
	}
	app.remoteNotesLocations.byID = map[string]*remoteNotesLocation{
		"first": {id: "first", files: files},
	}

	if changes := app.pollRemoteNotesOnce(context.Background()); len(changes) != 0 {
		t.Fatalf("baseline emitted changes: %+v", changes)
	}
	if err := files.write("/project/a.md", []byte("after")); err != nil {
		t.Fatal(err)
	}
	changes := app.pollRemoteNotesOnce(context.Background())
	if len(changes) != 1 || changes[0].Deleted || changes[0].Keys[0] != "doc-a" {
		t.Fatalf("external change = %+v", changes)
	}
	if err := files.remove("/project/a.md"); err != nil {
		t.Fatal(err)
	}
	changes = app.pollRemoteNotesOnce(context.Background())
	if len(changes) != 1 || !changes[0].Deleted {
		t.Fatalf("deletion = %+v", changes)
	}
	if changes := app.pollRemoteNotesOnce(context.Background()); len(changes) != 0 {
		t.Fatalf("repeat deletion emitted: %+v", changes)
	}
}

func TestRemoteNotesPollingReconnectionHasNoMutationRetry(t *testing.T) {
	location := &remoteNotesLocation{id: "first"}
	app := &WApp{}
	err := app.reconnectRemoteNotesLocation(context.Background(), location)
	if err == nil {
		t.Fatal("reconnection succeeded without a session")
	}
}

func TestRemoteNotesSnapshotSeparatesRemoteAndLocalRootsAndRefreshesWrites(t *testing.T) {
	local := t.TempDir()
	if err := os.WriteFile(filepath.Join(local, "local.md"), []byte("local"), 0600); err != nil {
		t.Fatal(err)
	}
	files := &remoteNotesFiles{filesystem: mappedRemoteNotesFS{filesystem.Local(), t.TempDir()}}
	if err := files.write(local+"/remote.md", []byte("remote")); err != nil {
		t.Fatal(err)
	}
	roots := notes.FileContext{RemoteLocation: "first", PathProjectRoot: local, PathUserNotes: local + string(filepath.Separator)}
	app := &WApp{notesWindows: newNotesWindowRegistry(), notesContext: roots}
	if err := app.notesWindows.register("main", roots); err != nil {
		t.Fatal(err)
	}
	app.remoteNotesLocations.byID = map[string]*remoteNotesLocation{"first": {id: "first", files: files}}
	t.Cleanup(func() {
		app.notesFileIndex.Close()
		for _, index := range app.remoteNotesIndexes {
			index.Close()
		}
		app.notesIndexUnsubscribe()
	})
	awaitFiles := func(want string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			snapshot, err := app.GetNotesFilesSnapshot(roots, false)
			if err != nil {
				t.Fatal(err)
			}
			if snapshot.State == "ready" && slices.Contains(snapshot.Files, want) {
				if slices.Contains(snapshot.Files, "$PROJECT/local.md") || slices.Contains(snapshot.Files, "$NOTES/remote.md") {
					t.Fatalf("local and remote indexes collided: %+v", snapshot)
				}
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s", want)
	}
	awaitFiles("$PROJECT/remote.md")
	legacyFiles, err := app.ListFilesForContext(roots)
	if err != nil || !slices.Contains(legacyFiles, "$PROJECT/remote.md") || !slices.Contains(legacyFiles, "$NOTES/local.md") {
		t.Fatalf("legacy remote listing = %v, %v", legacyFiles, err)
	}
	if err := app.SaveFileForContext("$PROJECT/new.md", "new", "", roots); err != nil {
		t.Fatal(err)
	}
	awaitFiles("$PROJECT/new.md")
}

func TestRemoteNotesWindowRoutesCapturedLocations(t *testing.T) {
	firstFS := &remoteNotesFiles{filesystem: mappedRemoteNotesFS{filesystem.Local(), t.TempDir()}}
	secondFS := &remoteNotesFiles{filesystem: mappedRemoteNotesFS{filesystem.Local(), t.TempDir()}}
	first := notes.FileContext{
		RemoteLocation: "first", RemoteIdentity: "destination-first", RemoteHome: "/home/user", PathProjectRoot: "/project",
		PathGlobalNotes: t.TempDir(), PathUserNotes: t.TempDir(), GroupName: "first",
	}
	second := first
	second.RemoteLocation = "second"
	second.RemoteIdentity = "destination-second"
	a := &WApp{notesWindows: newNotesWindowRegistry()}
	a.remoteNotesLocations.byID = map[string]*remoteNotesLocation{
		"first":  {id: "first", files: firstFS},
		"second": {id: "second", files: secondFS},
	}
	if err := a.notesWindows.register("one", first); err != nil {
		t.Fatal(err)
	}
	if err := a.notesWindows.register("two", second); err != nil {
		t.Fatal(err)
	}
	if err := a.SaveFileForWindow("one", "$PROJECT/same.md", "first"); err != nil {
		t.Fatal(err)
	}
	if err := a.SaveFileForWindow("two", "$PROJECT/same.md", "second"); err != nil {
		t.Fatal(err)
	}
	if got := a.GetFileForWindow("one", "$PROJECT/same.md"); got.Error != "" || got.Contents != "first" {
		t.Fatalf("first remote read = %+v", got)
	}
	if got := a.GetFileForWindow("two", "$PROJECT/same.md"); got.Error != "" || got.Contents != "second" {
		t.Fatalf("second remote read = %+v", got)
	}
	if a.notesDocumentIdentity("$PROJECT/same.md", first) == a.notesDocumentIdentity("$PROJECT/same.md", second) {
		t.Fatal("document identities collided across locations")
	}
	if err := a.SaveBinaryFileForWindow("one", "$HOME/image.bin", base64.StdEncoding.EncodeToString([]byte{0, 1, 255})); err != nil {
		t.Fatal(err)
	}
	if got := a.GetFileForWindow("one", "$HOME/image.bin"); got.Error != "" || !got.Binary || got.Contents != "AAH/" {
		t.Fatalf("remote binary read = %+v", got)
	}
	if err := a.SaveBinaryFileForContext("$HOME/context.bin", "AAH/", first); err != nil {
		t.Fatal(err)
	}
	if exists, err := a.NotesFileExistsForContext("$HOME/context.bin", first); err != nil || !exists {
		t.Fatalf("remote binary existence = %t, %v", exists, err)
	}
	if exists, err := a.NotesFileExistsForContext("$HOME/context.bin", second); err != nil || exists {
		t.Fatalf("other location existence = %t, %v", exists, err)
	}
	if err := a.RenameFileForContext("$HOME/context.bin", "$HOME/renamed.bin", first); err != nil {
		t.Fatal(err)
	}
	if err := a.DeleteFileForContext("$HOME/renamed.bin", first); err != nil {
		t.Fatal(err)
	}
	if err := a.RenameFileForWindow("one", "$PROJECT/same.md", "$GLOBAL/same.md"); err == nil {
		t.Fatal("accepted a cross-location rename")
	}
	if err := a.SaveFileForWindow("one", "relative/$PROJECT/escape.md", "unsafe"); err == nil {
		t.Fatal("accepted a remote variable embedded in a local path")
	}
	if err := a.RenameFileForWindow("one", "$PROJECT/same.md", "$PROJECT/moved.md"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.notesFileStatForContext("$PROJECT/moved.md", first, ""); err != nil {
		t.Fatal(err)
	}
	if err := a.DeleteFileForWindow("one", "$PROJECT/moved.md"); err != nil {
		t.Fatal(err)
	}
	if got := a.GetFileForWindow("two", "$PROJECT/same.md"); got.Error != "" || got.Contents != "second" {
		t.Fatalf("other location was changed: %+v", got)
	}
	if err := a.SaveFileForWindow("one", "$NOTES/local.md", "local"); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(first.PathUserNotes, "local.md")); err != nil || string(data) != "local" {
		t.Fatalf("local notes = %q, %v", data, err)
	}
	missing := first
	missing.RemoteLocation = "missing"
	localPath := filepath.Join(t.TempDir(), "local.md")
	if err := os.WriteFile(localPath, []byte("safe"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := a.saveFileForContext(localPath, "unsafe", missing, ""); err == nil {
		t.Fatal("missing remote location fell back to the local path")
	}
	if err := a.SaveBinaryFileForContext(localPath, "dW5zYWZl", missing); err == nil {
		t.Fatal("binary save fell back to the local path")
	}
	if _, err := a.NotesFileExistsForContext(localPath, missing); err == nil {
		t.Fatal("existence check fell back to the local path")
	}
	if err := a.RenameFileForContext(localPath, localPath+".moved", missing); err == nil {
		t.Fatal("rename fell back to the local path")
	}
	if err := a.DeleteFileForContext(localPath, missing); err == nil {
		t.Fatal("delete fell back to the local path")
	}
	if data, err := os.ReadFile(localPath); err != nil || string(data) != "safe" {
		t.Fatalf("local file changed: %q, %v", data, err)
	}
}
