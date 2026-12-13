package rendererwebkit

import (
	"testing"

	"github.com/lmorg/ttyphoon/types"
	"github.com/lmorg/ttyphoon/utils/notes"
)

type notesContextTestTile struct {
	types.Tile
	pwd   string
	group string
	term  types.Term
}

func (tile *notesContextTestTile) Pwd() string         { return tile.pwd }
func (tile *notesContextTestTile) GroupName() string   { return tile.group }
func (tile *notesContextTestTile) GetTerm() types.Term { return tile.term }

type notesContextTestTerm struct {
	types.Term
	host string
}

func (term *notesContextTestTerm) CurrentHost() string { return term.host }

type notesContextTestApp struct {
	updates []notes.FileContext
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

func (app *notesContextTestApp) SyncNotesContext(roots notes.FileContext) {
	app.updates = append(app.updates, roots)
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
