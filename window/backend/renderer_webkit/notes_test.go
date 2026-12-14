package rendererwebkit

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/lmorg/ttyphoon/types"
	"github.com/lmorg/ttyphoon/utils/notes"
)

type notesContextTestTile struct {
	types.Tile
	pwd   string
	group string
	term  types.Term
	id    string
}

func (tile *notesContextTestTile) Pwd() string         { return tile.pwd }
func (tile *notesContextTestTile) GroupName() string   { return tile.group }
func (tile *notesContextTestTile) GetTerm() types.Term { return tile.term }
func (tile *notesContextTestTile) Id() string          { return tile.id }

type notesContextTestTerm struct {
	types.Term
	host string
	env  map[string]string
}

func (term *notesContextTestTerm) CurrentHost() string           { return term.host }
func (term *notesContextTestTerm) GetEnvVars() map[string]string { return term.env }

func TestCaptureNotesPanePreservesSnapshotAndDetectsChanges(t *testing.T) {
	term := &notesContextTestTerm{host: "remote.example", env: map[string]string{"SECRET": "test-secret"}}
	tile := &notesContextTestTile{id: "pane-one", pwd: "/project", group: "Workspace", term: term}
	renderer := &webkitRender{termWin: &types.AppWindowTerms{Active: tile}}
	snapshot, err := renderer.CaptureNotesPane()
	if err != nil {
		t.Fatal(err)
	}
	term.env["SECRET"] = "changed"
	if snapshot.Environment["SECRET"] != "test-secret" || !renderer.NotesPaneSnapshotCurrent(snapshot) {
		t.Fatal("snapshot did not retain the originating environment")
	}
	encoded, err := json.Marshal(snapshot)
	if err != nil || strings.Contains(string(encoded), "test-secret") {
		t.Fatalf("snapshot JSON contains environment data: %s, %v", encoded, err)
	}
	tile.pwd = "/other"
	if renderer.NotesPaneSnapshotCurrent(snapshot) {
		t.Fatal("changed directory remained current")
	}
	tile.pwd = "/project"
	renderer.termWin.Active = &notesContextTestTile{id: "pane-two", pwd: "/project", group: "Workspace", term: term}
	if renderer.NotesPaneSnapshotCurrent(snapshot) {
		t.Fatal("another pane remained current")
	}
}

type notesContextTestApp struct {
	updates  []notes.FileContext
	captures int
	cancels  int
}

func TestNotesHostFollowsActiveTerminalWithoutChangingFileContext(t *testing.T) {
	first := &notesContextTestTerm{host: "first.example"}
	second := &notesContextTestTerm{host: "second.example"}
	tile := &notesContextTestTile{pwd: t.TempDir(), group: "Workspace", term: first}
	roots := notes.FileContext{
		PathProjectRoot: tile.pwd,
		PathGlobalNotes: "/global/",
		PathUserNotes:   "/global/Workspace/",
		GroupName:       tile.group,
	}
	app := &notesContextTestApp{}
	renderer := &webkitRender{
		termWin: &types.AppWindowTerms{Active: tile}, app: app,
		notesResolved: roots, notesPwd: tile.pwd, notesGroup: tile.group,
	}
	renderer.NotesFileContext()
	if renderer.NotesHost() != "first.example" || renderer.notesHost != "first.example" {
		t.Fatalf("initial Notes host = %q", renderer.notesHost)
	}
	tile.term = second
	renderer.NotesFileContext()
	if renderer.NotesHost() != "second.example" || renderer.notesHost != "second.example" {
		t.Fatalf("switched Notes host = %q", renderer.notesHost)
	}
	if len(app.updates) != 1 {
		t.Fatalf("host change caused %d file context updates, want 1", len(app.updates))
	}
	second.host = ""
	renderer.NotesFileContext()
	if renderer.notesHost != "" {
		t.Fatalf("empty host was not propagated: %q", renderer.notesHost)
	}
}

func TestNotesRemoteHostStartsCaptureAndLocalHostCancelsIt(t *testing.T) {
	tile := &notesContextTestTile{
		pwd: "/home/user/project", group: "Workspace",
		term: &notesContextTestTerm{host: "remote.example"},
		id:   "pane-one",
	}
	app := &notesContextTestApp{}
	renderer := &webkitRender{termWin: &types.AppWindowTerms{Active: tile}, app: app}

	renderer.NotesFileContext()
	if app.captures != 1 {
		t.Fatalf("remote captures = %d, want 1", app.captures)
	}
	if renderer.notesResolved.PathProjectRoot != "" {
		t.Fatalf("remote pane published local project root: %+v", renderer.notesResolved)
	}

	tile.term = &notesContextTestTerm{host: "localhost"}
	renderer.NotesFileContext()
	if app.cancels != 1 {
		t.Fatalf("local cancels = %d, want 1", app.cancels)
	}
	if renderer.notesResolved.PathProjectRoot != "/home/user/project" {
		t.Fatalf("local project root was not restored: %+v", renderer.notesResolved)
	}
}

func (app *notesContextTestApp) SyncNotesContext(roots notes.FileContext) {
	app.updates = append(app.updates, roots)
}

func (app *notesContextTestApp) CaptureRemoteNotesContextForCurrentPane() {
	app.captures++
}

func (app *notesContextTestApp) CancelRemoteNotesContextCapture() {
	app.cancels++
}

func TestNotesFileContextReusesResolutionAndPublishesOnlyChanges(t *testing.T) {
	tile := &notesContextTestTile{pwd: t.TempDir(), group: "Workspace"}
	roots := notes.FileContext{
		PathProjectRoot: tile.pwd,
		PathGlobalNotes: "/global/",
		PathUserNotes:   "/global/Workspace/",
		GroupName:       tile.group,
	}
	app := &notesContextTestApp{}
	renderer := &webkitRender{
		termWin:       &types.AppWindowTerms{Active: tile},
		app:           app,
		notesResolved: roots,
		notesPwd:      tile.pwd,
		notesGroup:    tile.group,
	}
	for range 3 {
		if got := renderer.NotesFileContext(); got != roots {
			t.Fatalf("context = %+v, want cached %+v", got, roots)
		}
	}
	if len(app.updates) != 1 {
		t.Fatalf("context updates = %d, want 1", len(app.updates))
	}
	newRoots := roots
	newRoots.GroupName = "Other"
	renderer.notesResolved = newRoots
	renderer.NotesFileContext()
	if len(app.updates) != 2 || app.updates[1] != newRoots {
		t.Fatalf("changed context was not published: %+v", app.updates)
	}
}
