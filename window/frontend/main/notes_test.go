package mainwindow

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/lmorg/ttyphoon/config"
	"github.com/lmorg/ttyphoon/utils/cache"
	"github.com/lmorg/ttyphoon/utils/copy_format"
	"github.com/lmorg/ttyphoon/utils/file/watcher"
	"github.com/lmorg/ttyphoon/utils/notes"
	"golang.design/x/clipboard"
)

func TestNotesHistoryUsesWindowNameAcrossProjectRoots(t *testing.T) {
	firstRoot, secondRoot := t.TempDir(), t.TempDir()
	workspace := t.Name() + firstRoot
	app := &WApp{projRoot: firstRoot, groupName: workspace, homeDir: t.TempDir()}
	app.NotesHistoryAddPosition("$PROJECT/README.md", 4)
	app.projRoot = secondRoot
	app.NotesHistoryAddPosition("$PROJECT/README.md", 30)
	firstFile := filepath.Join(firstRoot, "README.md")
	if got, err := app.NotesHistoryPreviousPosition(); err != nil || got != (NotesHistoryPosition{File: firstFile, Line: 4}) {
		t.Fatalf("cross-root previous = %+v, %v", got, err)
	}
	if got := app.NotesRecentFiles(); !reflect.DeepEqual(got, []string{"$PROJECT/README.md", firstFile}) {
		t.Fatalf("cross-root recent files = %v", got)
	}
	app.groupName = workspace + "-other"
	if got := app.NotesHistoryCurrentPosition(); got.File != "" {
		t.Fatalf("another window inherited history: %+v", got)
	}
	if _, err := app.NotesHistoryNextPosition(); err == nil {
		t.Fatal("empty workspace accepted Next navigation")
	}
	app.NotesHistoryAddPosition("$PROJECT/other.md", 8)
	app.groupName = workspace
	if got := app.NotesHistoryCurrentPosition(); got != (NotesHistoryPosition{File: firstFile, Line: 4}) {
		t.Fatalf("switching windows changed the original history: %+v", got)
	}
}

func TestDetachedNotesHistoryAndLocationUseCapturedContext(t *testing.T) {
	detached := notes.FileContext{
		PathProjectRoot: t.TempDir(),
		PathGlobalNotes: t.TempDir(),
		PathUserNotes:   t.TempDir(),
		GroupName:       t.Name() + "-detached",
	}
	main := notes.FileContext{
		PathProjectRoot: t.TempDir(),
		PathGlobalNotes: detached.PathGlobalNotes,
		PathUserNotes:   t.TempDir(),
		GroupName:       t.Name() + "-main",
	}
	app := NewWailsApp()
	app.projRoot = main.PathProjectRoot
	app.globalNotes = main.PathGlobalNotes
	app.usrNotesDir = main.PathUserNotes
	app.groupName = main.GroupName
	if err := app.notesWindows.register("detached", detached); err != nil {
		t.Fatal(err)
	}

	if err := app.NotesHistoryAddPositionForWindow("detached", "$PROJECT/README.md", 12); err != nil {
		t.Fatal(err)
	}
	if got, err := app.NotesHistoryCurrentPositionForWindow("detached"); err != nil ||
		got != (NotesHistoryPosition{File: "$PROJECT/README.md", Line: 12}) {
		t.Fatalf("detached history current = %+v, %v", got, err)
	}
	if got := app.NotesHistoryCurrentPosition(); got.File != "" {
		t.Fatalf("detached history changed main-window history: %+v", got)
	}
	if got, err := app.NotesRecentFilesForWindow("detached"); err != nil ||
		!reflect.DeepEqual(got, []string{"$PROJECT/README.md"}) {
		t.Fatalf("detached recent files = %v, %v", got, err)
	}
	if got, err := app.ResolveNoteLocationForWindow("detached", "$PROJECT/README.md"); err != nil ||
		got != "$PROJECT/README.md" {
		t.Fatalf("detached note location = %q, %v", got, err)
	}

}

func TestNotesGrepContextUsesCapturedWindowProject(t *testing.T) {
	mainProject := t.TempDir()
	detached := notes.FileContext{
		PathProjectRoot: t.TempDir(),
		PathGlobalNotes: t.TempDir(),
		PathUserNotes:   t.TempDir(),
		GroupName:       t.Name(),
	}
	app := NewWailsApp()
	app.projRoot = mainProject
	if err := app.notesWindows.register("detached", detached); err != nil {
		t.Fatal(err)
	}

	roots, err := app.notesGrepContext("detached")
	if err != nil {
		t.Fatal(err)
	}
	if roots.PathProjectRoot != detached.PathProjectRoot {
		t.Fatalf("detached grep root = %q, want %q", roots.PathProjectRoot, detached.PathProjectRoot)
	}
	if roots.PathProjectRoot == mainProject {
		t.Fatal("detached grep resolved to the main project")
	}
}

func TestNotesFilePathForContextUsesCapturedRoots(t *testing.T) {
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
	app := &WApp{
		projRoot:    second.PathProjectRoot,
		globalNotes: second.PathGlobalNotes,
		usrNotesDir: second.PathUserNotes,
		groupName:   second.GroupName,
		homeDir:     t.TempDir(),
	}

	for _, test := range []struct {
		roots notes.FileContext
		path  string
		want  string
	}{
		{first, "$PROJECT/shared.md", filepath.Join(first.PathProjectRoot, "shared.md")},
		{second, "$PROJECT/shared.md", filepath.Join(second.PathProjectRoot, "shared.md")},
		{first, "$NOTES/shared.md", filepath.Join(first.PathUserNotes, "shared.md")},
		{second, "$NOTES/shared.md", filepath.Join(second.PathUserNotes, "shared.md")},
		{first, "$GLOBAL/shared.md", filepath.Join(first.PathGlobalNotes, "shared.md")},
		{first, "shared.md", filepath.Join(first.PathUserNotes, "shared.md")},
	} {
		if got := app.filePathForContext(test.path, test.roots, ""); got != test.want {
			t.Errorf("filePathForContext(%q, roots %+v) = %q, want %q", test.path, test.roots, got, test.want)
		}
	}

	firstProjectFile := app.filePathForContext("$PROJECT/shared.md", first, "")
	secondProjectFile := app.filePath("$PROJECT/shared.md")
	if firstProjectFile == secondProjectFile {
		t.Fatalf("captured and current project paths unexpectedly match: %q", firstProjectFile)
	}
	if secondProjectFile != filepath.Join(second.PathProjectRoot, "shared.md") {
		t.Fatalf("main-window path = %q, want current project path %q", secondProjectFile, filepath.Join(second.PathProjectRoot, "shared.md"))
	}
}

func TestNotesWindowFileOperationsUseCapturedProjectContext(t *testing.T) {
	firstRoot, secondRoot := t.TempDir(), t.TempDir()
	first := notes.FileContext{PathProjectRoot: firstRoot, PathGlobalNotes: t.TempDir(), PathUserNotes: t.TempDir(), GroupName: "first"}
	second := notes.FileContext{PathProjectRoot: secondRoot, PathGlobalNotes: t.TempDir(), PathUserNotes: t.TempDir(), GroupName: "second"}
	app := &WApp{
		projRoot:     secondRoot,
		globalNotes:  second.PathGlobalNotes,
		usrNotesDir:  second.PathUserNotes,
		groupName:    second.GroupName,
		homeDir:      t.TempDir(),
		notesWindows: newNotesWindowRegistry(),
	}
	if err := app.notesWindows.register("main", second); err != nil {
		t.Fatal(err)
	}
	if err := app.notesWindows.register("detached", first); err != nil {
		t.Fatal(err)
	}
	firstFile := filepath.Join(firstRoot, "shared.md")
	secondFile := filepath.Join(secondRoot, "shared.md")
	if err := os.WriteFile(firstFile, []byte("project A"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secondFile, []byte("project B"), 0o644); err != nil {
		t.Fatal(err)
	}

	if got := app.GetFileForWindow("detached", "$PROJECT/shared.md"); got.Error != "" || got.Contents != "project A" {
		t.Fatalf("read from detached context = %+v, want project A", got)
	}
	if err := app.SaveFileForWindow("detached", "$PROJECT/shared.md", "updated A"); err != nil {
		t.Fatal(err)
	}
	firstContents, err := os.ReadFile(firstFile)
	if err != nil {
		t.Fatal(err)
	}
	secondContents, err := os.ReadFile(secondFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(firstContents) != "updated A" || string(secondContents) != "project B" {
		t.Fatalf("writes crossed project contexts: first=%q second=%q", firstContents, secondContents)
	}
	if got := app.GetFileForWindow("unknown", "$PROJECT/shared.md"); got.Error == "" {
		t.Fatal("reading from an unregistered window did not return an error")
	}
}

func TestNotesReservedWordsResolveFenceAliasesAndRuntimeDescriptions(t *testing.T) {
	app := &WApp{}
	for _, test := range []struct{ language, word string }{
		{"docker", "FROM"}, {"dockerfile", "FROM"}, {" DOCKERFILE ", "FROM"},
		{"Dockerfile (build and run)", "FROM"}, {"node", "function"},
		{"Javascript (node.js)", "function"}, {"py", "def"},
	} {
		words := app.GetNotesLanguageReservedWords(test.language)
		found := false
		for _, word := range words {
			found = found || strings.EqualFold(word, test.word)
		}
		if !found {
			t.Errorf("reserved words for %q omit %q", test.language, test.word)
		}
	}
	if words := app.GetNotesLanguageReservedWords("unknown-synthetic-language"); len(words) != 0 {
		t.Fatalf("unknown language returned words: %v", words)
	}
}

func TestNotesReservedWordsPreferExactConfiguredLanguage(t *testing.T) {
	previous, existed := config.Config.Notes.Languages["dockerfile"]
	t.Cleanup(func() {
		if existed {
			config.Config.Notes.Languages["dockerfile"] = previous
		} else {
			delete(config.Config.Notes.Languages, "dockerfile")
		}
	})
	config.Config.Notes.Languages["dockerfile"] = &config.LanguageOptionsT{ReservedWords: []string{"custom-direct-word"}}
	if got := (&WApp{}).GetNotesLanguageReservedWords("dockerfile"); !reflect.DeepEqual(got, []string{"custom-direct-word"}) {
		t.Fatalf("exact configured words were overridden: %v", got)
	}
}

func TestNotesContextChangesBeforeScanAndCancelsOldScan(t *testing.T) {
	app := &WApp{}
	oldContext := notes.FileContext{PathProjectRoot: t.TempDir(), GroupName: "Old"}
	newContext := notes.FileContext{PathProjectRoot: t.TempDir(), GroupName: "New"}
	app.SyncNotesContext(oldContext)
	t.Cleanup(func() { app.notesIndexUnsubscribe(); app.notesFileIndex.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	app.notesListCancel = cancel
	sequence := app.notesListSeq

	app.SyncNotesContext(newContext)
	if ctx.Err() != context.Canceled {
		t.Fatal("workspace change did not cancel the previous scan")
	}
	if app.GetCurrentProject() != newContext.PathProjectRoot || app.GetCurrentGroupName() != "New" {
		t.Fatal("workspace context was not updated before scanning")
	}
	if app.notesListSeq <= sequence {
		t.Fatal("workspace change did not invalidate the old scan generation")
	}
	if files, err := app.ListFilesForContext(oldContext); !errors.Is(err, context.Canceled) || files != nil {
		t.Fatalf("stale context listing = %v, %v; want cancellation", files, err)
	}
	sequence = app.notesListSeq
	app.SyncNotesContext(newContext)
	if app.notesListSeq != sequence {
		t.Fatal("unchanged context invalidated the scan generation")
	}
}

func TestNotesFilesSnapshotIsNonblockingAndDoesNotRescan(t *testing.T) {
	started := make(chan struct{}, 1)
	finish := make(chan struct{})
	events := make(chan notes.FileIndexEvent, 4)
	index := notes.NewFileIndex(context.Background(), 4, 1, func(ctx context.Context, root string) notes.RootScanResult {
		started <- struct{}{}
		select {
		case <-finish:
			return notes.RootScanResult{Files: []string{"ready.md"}}
		case <-ctx.Done():
			return notes.RootScanResult{Err: ctx.Err()}
		}
	}, func(event notes.FileIndexEvent) { events <- event })
	t.Cleanup(index.Close)
	app := &WApp{notesFileIndex: index}
	roots := notes.FileContext{PathProjectRoot: t.TempDir(), GroupName: "Workspace"}
	app.SyncNotesContext(roots)
	<-started
	snapshot, err := app.GetNotesFilesSnapshot(roots, false)
	if err != nil || snapshot.State != "scanning" {
		t.Fatalf("initial snapshot = %+v, %v", snapshot, err)
	}
	close(finish)
	select {
	case <-events:
	case <-time.After(3 * time.Second):
		t.Fatal("snapshot was not published")
	}
	snapshot, err = app.GetNotesFilesSnapshot(roots, false)
	if err != nil || !reflect.DeepEqual(snapshot.Files, []string{"$PROJECT/ready.md"}) || snapshot.State != "ready" {
		t.Fatalf("published snapshot = %+v, %v", snapshot, err)
	}
	select {
	case <-started:
		t.Fatal("reading a cached snapshot started another scan")
	default:
	}
}

func TestNotesFilesSnapshotCanReadRegisteredDetachedContextAfterMainSwitch(t *testing.T) {
	first := notes.FileContext{PathProjectRoot: t.TempDir(), GroupName: "first"}
	second := notes.FileContext{PathProjectRoot: t.TempDir(), GroupName: "second"}
	index := notes.NewFileIndex(context.Background(), 4, 1, func(context.Context, string) notes.RootScanResult {
		return notes.RootScanResult{Files: []string{"note.md"}}
	}, func(notes.FileIndexEvent) {})
	t.Cleanup(index.Close)
	app := &WApp{
		notesFileIndex:      index,
		notesIndexActivated: true,
		notesContext:        second,
		notesWindows:        newNotesWindowRegistry(),
	}
	if err := app.notesWindows.register("main", second); err != nil {
		t.Fatal(err)
	}
	if err := app.notesWindows.register("detached", first); err != nil {
		t.Fatal(err)
	}
	index.Activate(append(notes.FileContextRoots(first), notes.FileContextRoots(second)...))

	snapshot, err := app.GetNotesFilesSnapshot(first, false)
	if err != nil {
		t.Fatalf("snapshot for detached context after main switch: %v", err)
	}
	if snapshot.Context != first {
		t.Fatalf("snapshot context = %+v, want %+v", snapshot.Context, first)
	}
}

func TestComposeNotesFilesSnapshotMapsSectionsAndReportsTruncation(t *testing.T) {
	roots := notes.FileContext{PathProjectRoot: t.TempDir(), PathGlobalNotes: t.TempDir(), PathUserNotes: t.TempDir()}
	result := composeNotesFilesSnapshot(roots, []notes.FileIndexSnapshot{
		{Root: roots.PathProjectRoot, Files: []string{"src/main.go"}, State: "truncated", Truncated: true},
		{Root: roots.PathGlobalNotes, Files: []string{"global.md", "group/note.md"}, State: "ready"},
		{Root: roots.PathUserNotes, Files: []string{"todo.md", "nested/note.md"}, State: "ready"},
	})
	want := []string{"$GLOBAL/global.md", "$NOTES/todo.md", "$PROJECT/src/main.go"}
	if !reflect.DeepEqual(result.Files, want) || result.State != "truncated" || !result.Truncated {
		t.Fatalf("snapshot = %+v, want sections %v with truncation", result, want)
	}
}

func TestSaveBinaryFilePublishesWriteThroughHint(t *testing.T) {
	app := &WApp{}
	path := filepath.Join(t.TempDir(), "clipboard.png")
	var changed []string
	unsubscribe := notes.SubscribeFileChanges(func(paths ...string) { changed = append(changed, paths...) })
	defer unsubscribe()
	if err := app.SaveBinaryFile(path, "aW1hZ2U="); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(changed, []string{path}) {
		t.Fatalf("file change hints = %v, want %s", changed, path)
	}
}

func TestFormattedClipboardItemsIncludeRTFHTMLAndText(t *testing.T) {
	items := formattedClipboardItems("<table></table>", `{\rtf1 table}`, "table")
	if len(items) != 3 {
		t.Fatalf("clipboard representations = %d, want 3", len(items))
	}

	wantFormats := []clipboard.Format{clipboard.Register("text/rtf"), clipboard.Register("text/html"), clipboard.FmtText}
	wantBytes := []string{`{\rtf1 table}`, "<table></table>", "table"}
	for position, item := range items {
		if item.Format != wantFormats[position] || string(item.Bytes) != wantBytes[position] {
			t.Fatalf("clipboard item %d = %+v, want format %v and %q", position, item, wantFormats[position], wantBytes[position])
		}
	}
	if legacy := formattedClipboardItems("html", "", "text"); len(legacy) != 2 {
		t.Fatalf("HTML-only compatibility representations = %d, want 2", len(legacy))
	}
}

func TestCopyFormattedSelectionRejectsInvalidImagesBeforeClipboardWrite(t *testing.T) {
	app := &WApp{}
	if _, err := app.CopyFormattedSelection(`<img src="https://example.com/image.png">`); err == nil {
		t.Fatal("expected an error for an image that was not inlined")
	}
	if _, err := app.CopyFormattedTable(`<img src="https://example.com/image.png">`); err == nil {
		t.Fatal("expected table copy to reject an image that was not inlined")
	}
}

func TestRenderedClipboardTextDependsOnCopyAction(t *testing.T) {
	source := "<h2>Title</h2><p><u>underlined</u> and *literal*</p><table><tr><th>Name</th><th>Value</th></tr><tr><td>Example</td><td>42</td></tr></table>"
	formats, err := copy_format.Convert(source)
	if err != nil {
		t.Fatal(err)
	}
	selection, err := renderedClipboardItems(source, false)
	if err != nil {
		t.Fatal(err)
	}
	table, err := renderedClipboardItems(source, true)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(selection[2].Bytes); selection[2].Format != clipboard.FmtText || got != formats.Markdown ||
		!strings.Contains(got, "| Name | Value |\n| --- | --- |") ||
		!strings.Contains(got, `<u>underlined</u> and \*literal\*`) {
		t.Fatalf("selection plain text is not Markdown: %q", got)
	}
	if got := string(table[2].Bytes); table[2].Format != clipboard.FmtText || got != formats.PlainText ||
		!strings.Contains(got, "Name\tValue\nExample\t42") {
		t.Fatalf("formatted table plain text lost tab-delimited values: %q", got)
	}
	for _, index := range []int{0, 1, 3} {
		if !reflect.DeepEqual(selection[index], table[index]) {
			t.Errorf("rich representation %d differs between copy actions", index)
		}
	}
}

func TestSelectionClipboardItemsIncludeChromiumData(t *testing.T) {
	formats, err := copy_format.Convert("<p>Hello 😀</p><table><tr><th>Name</th></tr><tr><td>Value</td></tr></table>")
	if err != nil {
		t.Fatal(err)
	}
	items := selectionClipboardItems(formats)
	if len(items) != 4 {
		t.Fatalf("selection representations = %d, want 4", len(items))
	}
	standard := formattedClipboardItems(formats.HTML, formats.RTF, formats.PlainText)
	if !reflect.DeepEqual(items[:3], standard) {
		t.Fatal("standard clipboard representations changed")
	}
	custom := items[3]
	if custom.Format != clipboard.Register(chromiumClipboardType(runtime.GOOS)) ||
		!reflect.DeepEqual(custom.Bytes, copy_format.ChromiumData(formats)) {
		t.Fatal("selection did not publish Chromium custom data")
	}
	for goos, want := range map[string]string{
		"darwin":  "org.chromium.web-custom-data",
		"windows": "Chromium Web Custom MIME Data Format",
		"linux":   "chromium/x-web-custom-data",
	} {
		if got := chromiumClipboardType(goos); got != want {
			t.Errorf("%s clipboard type = %q, want %q", goos, got, want)
		}
	}
}

func TestWatchNotesFilesMapsChangesToDocumentsAndIgnoresStaleCalls(t *testing.T) {
	root := t.TempDir()
	app := &WApp{projRoot: root, homeDir: t.TempDir()}
	t.Cleanup(func() { watcher.SetFiles(nil) })
	readme := watcher.CleanPath(filepath.Join(root, "README.md"))
	other := watcher.CleanPath(filepath.Join(root, "other.md"))

	app.WatchNotesFiles(2, []NotesWatchedFileT{{Key: root + "/README.md", Path: "$PROJECT/README.md"}})
	app.WatchNotesFiles(1, []NotesWatchedFileT{{Key: "$PROJECT/other.md", Path: "$PROJECT/other.md"}})

	if got := app.notesFileChangedEvent(readme); !reflect.DeepEqual(got.Keys, []string{root + "/README.md"}) {
		t.Fatalf("README.md change = %+v", got)
	}
	if got := app.notesFileChangedEvent(other); len(got.Keys) != 0 {
		t.Fatalf("a stale call's file is watched: %+v", got)
	}
}

func TestWatchNotesFilesKeepsEachWindowRegistrationIndependent(t *testing.T) {
	firstRoot, secondRoot := t.TempDir(), t.TempDir()
	first := notes.FileContext{PathProjectRoot: firstRoot, GroupName: "first"}
	second := notes.FileContext{PathProjectRoot: secondRoot, GroupName: "second"}
	app := &WApp{homeDir: t.TempDir(), notesWindows: newNotesWindowRegistry()}
	t.Cleanup(func() { watcher.SetFiles(nil) })
	if err := app.notesWindows.register("main", first); err != nil {
		t.Fatal(err)
	}
	if err := app.notesWindows.register("detached", second); err != nil {
		t.Fatal(err)
	}

	firstKey := filepath.Join(firstRoot, "README.md")
	secondKey := filepath.Join(secondRoot, "README.md")
	app.WatchNotesFilesForWindow("main", 2, []NotesWatchedFileT{
		{Key: firstKey, Path: "$PROJECT/README.md"},
	})
	app.WatchNotesFilesForWindow("detached", 1, []NotesWatchedFileT{
		{Key: secondKey, Path: "$PROJECT/README.md"},
	})
	app.WatchNotesFilesForWindow("main", 1, nil)

	for path, want := range map[string]string{
		watcher.CleanPath(firstKey):  firstKey,
		watcher.CleanPath(secondKey): secondKey,
	} {
		if got := app.notesFileChangedEvent(path); !reflect.DeepEqual(got.Keys, []string{want}) {
			t.Errorf("change at %q = %+v, want key %q", path, got, want)
		}
	}
	app.removeNotesWindowWatches("detached")
	if got := app.notesFileChangedEvent(watcher.CleanPath(secondKey)); len(got.Keys) != 0 {
		t.Fatalf("closed detached window retained a file watch: %+v", got)
	}
	if got := app.notesFileChangedEvent(watcher.CleanPath(firstKey)); !reflect.DeepEqual(got.Keys, []string{firstKey}) {
		t.Fatalf("closing detached window removed main watch: %+v", got)
	}
}

func TestNotifyNotesFileChangedReportsOnlyFilesThatStayDeleted(t *testing.T) {
	root := t.TempDir()
	app := &WApp{projRoot: root, homeDir: t.TempDir()}
	t.Cleanup(func() { watcher.SetFiles(nil) })
	app.WatchNotesFiles(1, []NotesWatchedFileT{
		{Key: "$PROJECT/kept.md", Path: "$PROJECT/kept.md"},
		{Key: "$PROJECT/gone.md", Path: "$PROJECT/gone.md"},
	})
	kept := watcher.CleanPath(filepath.Join(root, "kept.md"))
	gone := watcher.CleanPath(filepath.Join(root, "gone.md"))
	if err := os.WriteFile(kept, []byte("kept"), 0o644); err != nil {
		t.Fatal(err)
	}

	events := make(chan NotesFileChangedT, 4)
	emit := func(event NotesFileChangedT) { events <- event }
	app.notifyNotesFileChanged(kept, emit)
	if got := <-events; got.Deleted || !reflect.DeepEqual(got.Keys, []string{"$PROJECT/kept.md"}) {
		t.Fatalf("change to an existing file = %+v", got)
	}

	app.notifyNotesFileChanged(gone, emit)
	// Missing, then recreated before the delay ends, as when an editor replaces it.
	if err := os.Remove(kept); err != nil {
		t.Fatal(err)
	}
	app.notifyNotesFileChanged(kept, emit)
	if err := os.WriteFile(kept, []byte("replaced"), 0o644); err != nil {
		t.Fatal(err)
	}

	select {
	case got := <-events:
		if !got.Deleted || got.Path != gone || !reflect.DeepEqual(got.Keys, []string{"$PROJECT/gone.md"}) {
			t.Fatalf("deleted file event = %+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no event for the deleted file")
	}
	select {
	case got := <-events:
		t.Fatalf("a replaced file was reported: %+v", got)
	case <-time.After(notesDeletedFileDelay + 200*time.Millisecond):
	}
}

func TestNotesOpenTabsAreRememberedPerWorkspace(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	workspace := t.Name() + root
	app := &WApp{projRoot: root, groupName: workspace, homeDir: t.TempDir()}
	external := filepath.Join(outside, "external.md")
	layout := `{"type":"split","direction":"row","children":[{"type":"view","id":"a"},{"type":"view","id":"b"}],"sizes":[0.5,0.5]}`
	if !app.SetNotesOpenTabs(workspace, NotesOpenLayoutT{
		Views: []NotesOpenViewT{
			{ID: "a", Tabs: []NotesOpenTabT{{Path: "$PROJECT/a.md", Project: root}, {Path: external}}, Active: 1},
			{ID: "b", Tabs: []NotesOpenTabT{{Path: external}}},
			{ID: "empty"},
		},
		Layout:  layout,
		Focused: "b",
	}) {
		t.Fatal("tabs of the current workspace were not saved")
	}
	want := NotesOpenTabsT{
		Workspace: workspace,
		Views: []NotesSavedViewT{
			{ID: "a", Files: []string{"$PROJECT/a.md", external}, Active: 1},
			{ID: "b", Files: []string{external}},
		},
		Layout:  layout,
		Focused: "b",
	}
	if got := app.GetNotesOpenTabs(); !reflect.DeepEqual(got, want) {
		t.Fatalf("restored tabs = %+v, want %+v", got, want)
	}

	app.groupName = workspace + "-other"
	if got := app.GetNotesOpenTabs(); len(got.Views) != 0 {
		t.Fatalf("another workspace inherited tabs: %+v", got)
	}
	// A save sent before the switch to this workspace is ignored.
	if app.SetNotesOpenTabs(workspace, NotesOpenLayoutT{}) {
		t.Fatal("a save for a previous workspace was accepted")
	}
	app.groupName = workspace
	if got := app.GetNotesOpenTabs(); !reflect.DeepEqual(got, want) {
		t.Fatalf("tabs after a stale save = %+v, want %+v", got, want)
	}
}

// Tabs saved before views could be split are restored as one view.
func TestNotesOpenTabsReadsSingleViewTabs(t *testing.T) {
	root := t.TempDir()
	workspace := t.Name() + root
	app := &WApp{projRoot: root, groupName: workspace, homeDir: t.TempDir()}
	cache.Write(cache.NS_NOTESW_HISTORY, "tabs:workspace:"+workspace, &struct {
		Files  []string `json:"files"`
		Active int      `json:"active"`
	}{Files: []string{filepath.Join(root, "a.md"), filepath.Join(root, "b.md")}, Active: 1}, cache.Days(1))
	want := NotesOpenTabsT{
		Workspace: workspace,
		Views:     []NotesSavedViewT{{Files: []string{"$PROJECT/a.md", "$PROJECT/b.md"}, Active: 1}},
	}
	if got := app.GetNotesOpenTabs(); !reflect.DeepEqual(got, want) {
		t.Fatalf("restored tabs = %+v, want %+v", got, want)
	}
}

func TestNotesOpenTabsPreservesRemoteLocationsWithoutSessionIDs(t *testing.T) {
	root := t.TempDir()
	workspace := t.Name() + root
	app := &WApp{projRoot: root, groupName: workspace, homeDir: t.TempDir()}
	first := notes.FileContext{
		PathProjectRoot: "/project", RemoteLocation: "secret-session-one",
		RemoteHost: "first.example", RemoteHome: "/home/user", RemoteIdentity: "destination-one",
	}
	second := first
	second.RemoteHost = "second.example"
	second.RemoteLocation = "secret-session-two"
	second.RemoteIdentity = "destination-two"
	layout := NotesOpenLayoutT{Views: []NotesOpenViewT{{
		ID: "view", Active: 1, Tabs: []NotesOpenTabT{
			{Path: "$PROJECT/a.md", Project: "/project", Context: &first},
			{Path: "$PROJECT/a.md", Project: "/project", Context: &second},
			{Path: filepath.Join(root, "local.md")},
		},
	}}}
	if !app.SetNotesOpenTabs(workspace, layout) {
		t.Fatal("could not save tabs")
	}
	saved := notes.GetOpenTabs(workspace)
	if len(saved.Views) != 1 || len(saved.Views[0].Tabs) != 3 {
		t.Fatalf("saved views = %+v", saved.Views)
	}
	if got := saved.Views[0].Tabs; got[0].RemoteHost != first.RemoteHost ||
		got[1].RemoteHost != second.RemoteHost || got[2].RemoteHost != "" ||
		got[0].Project != "/project" || got[0].RemoteHome != first.RemoteHome ||
		got[0].RemoteIdentity != first.RemoteIdentity {
		t.Fatalf("saved tabs = %+v", got)
	}
	encoded, err := json.Marshal(saved)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "secret-session") {
		t.Fatalf("persisted an ephemeral connection ID: %s", encoded)
	}
	got := app.GetNotesOpenTabs()
	if len(got.Views) != 1 || len(got.Views[0].Tabs) != 3 ||
		got.Views[0].Tabs[0].RemoteHost != first.RemoteHost ||
		got.Views[0].Tabs[1].RemoteHost != second.RemoteHost ||
		got.Views[0].Active != 1 {
		t.Fatalf("restored tabs = %+v", got)
	}
}
