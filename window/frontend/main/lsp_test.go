package mainwindow

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/lmorg/ttyphoon/config"
	"github.com/lmorg/ttyphoon/utils/lsp"
	"github.com/lmorg/ttyphoon/utils/notes"
)

func TestLSPReferenceContextIncludesAdjacentLines(t *testing.T) {
	got := lspReferenceContext(2, "file:///main.go", func(string) (string, bool) {
		return "before\nmatch\nafter\nlast", true
	})
	want := []string{"match", "after", "last"}
	if len(got) != len(want) {
		t.Fatalf("context = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("context = %v, want %v", got, want)
		}
	}
}

func TestNotesLSPEnvironmentHelper(t *testing.T) {
	if os.Getenv("TTYPHOON_NOTES_LSP_HELPER") != "1" {
		return
	}
	reader := bufio.NewReader(os.Stdin)
	for {
		msg, err := lsp.ReadMessage(reader)
		if err != nil {
			os.Exit(1)
		}
		var result any
		switch msg.Method {
		case "initialize":
			result = map[string]any{}
		case "test/environment":
			result = os.Getenv("TTYPHOON_NOTES_LSP_SCOPE")
		case "shutdown":
			result = nil
		case "exit":
			os.Exit(0)
		default:
			continue
		}
		raw, err := json.Marshal(result)
		if err != nil || lsp.WriteMessage(os.Stdout, lsp.Message{JSONRPC: "2.0", ID: msg.ID, Result: raw}) != nil {
			os.Exit(2)
		}
	}
}

func TestNotesLanguageAndTyposLSPUseSeparateEnvironmentFiles(t *testing.T) {
	t.Setenv("TTYPHOON_NOTES_LSP_HELPER", "1")
	t.Setenv("TTYPHOON_NOTES_LSP_SCOPE", "host")
	previousLanguages, previousTypos := config.Config.Notes.Languages, config.Config.Notes.SpellCheck.TyposLsp
	t.Cleanup(func() {
		config.Config.Notes.Languages = previousLanguages
		config.Config.Notes.SpellCheck.TyposLsp = previousTypos
	})
	dir := t.TempDir()
	languageFile, typosFile := filepath.Join(dir, "language.vars"), filepath.Join(dir, "typos.vars")
	if err := os.WriteFile(languageFile, []byte("TTYPHOON_NOTES_LSP_SCOPE=language\n"), 0600); err != nil {
		t.Fatal(err)
	}

	argv := []string{os.Args[0], "-test.run=^TestNotesLSPEnvironmentHelper$"}
	config.Config.Notes.Languages = config.LanguagesT{
		"scopedtest": {LSP: config.LspT{Command: argv, EnvFiles: []string{languageFile}}},
	}
	config.Config.Notes.SpellCheck.TyposLsp = config.LspT{Command: argv, EnvFiles: []string{typosFile}}
	ctx, cancel := context.WithCancel(context.Background())
	a := NewWailsApp()
	a.ctx = ctx
	t.Cleanup(func() {
		a.lspManager.StopAll()
		cancel()
	})
	language := a.notesLspServerFor(filepath.Join(dir, "file.scopedtest"), "scopedtest")
	if language == nil {
		t.Fatal("language server did not start")
	}
	if a.notesTyposServer() != nil {
		t.Fatal("typos server started with a missing environment file")
	}
	if err := os.WriteFile(typosFile, []byte("TTYPHOON_NOTES_LSP_SCOPE=typos\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if a.notesTyposServer() != nil {
		t.Fatal("typos server unexpectedly retried before a configuration reload")
	}
	a.typosMu.Lock()
	a.typosUnavailRevision = 0
	a.typosMu.Unlock()
	typos := a.notesTyposServer()
	if typos == nil {
		t.Fatal("typos server did not retry after configuration changed")
	}
	for _, test := range []struct {
		server *lsp.ServerProcess
		want   string
	}{{language, "language"}, {typos, "typos"}} {
		response, err := test.server.Transport().Call(ctx, "test/environment", nil, 2*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		var value string
		if err := json.Unmarshal(response.Result, &value); err != nil || value != test.want {
			t.Fatal("language server received the wrong environment scope")
		}
	}
}

func TestNotesLSPAndTyposUseDetachedWindowProject(t *testing.T) {
	t.Setenv("TTYPHOON_NOTES_LSP_HELPER", "1")
	previousLanguages := config.Config.Notes.Languages
	previousTypos := config.Config.Notes.SpellCheck.TyposLsp
	t.Cleanup(func() {
		config.Config.Notes.Languages = previousLanguages
		config.Config.Notes.SpellCheck.TyposLsp = previousTypos
	})
	argv := []string{os.Args[0], "-test.run=^TestNotesLSPEnvironmentHelper$"}
	config.Config.Notes.Languages = config.LanguagesT{
		"scopedtest": {LSP: config.LspT{Command: argv}},
	}

	config.Config.Notes.SpellCheck.TyposLsp = config.LspT{Command: argv}

	projectA, projectB := t.TempDir(), t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	a := NewWailsApp()
	a.ctx = ctx
	t.Cleanup(func() {
		a.lspManager.StopAll()
		cancel()
	})
	if err := a.notesWindows.register("main", notes.FileContext{
		PathProjectRoot: projectB,
		PathUserNotes:   projectB,
	}); err != nil {
		t.Fatal(err)
	}
	if err := a.notesWindows.register("detached", notes.FileContext{
		PathProjectRoot: projectA,
		PathUserNotes:   projectA,
	}); err != nil {
		t.Fatal(err)
	}

	lspPath := "$PROJECT/file.scopedtest"
	if err := a.NotesLspOpenDocumentForWindow("detached", lspPath, "scopedtest", "content"); err != nil {
		t.Fatal(err)
	}
	if !a.lspManager.Has(projectA, "scopedtest") || a.lspManager.Has(projectB, "scopedtest") {
		t.Fatal("language server did not use the detached window's project")
	}

	typosPath := "$PROJECT/file.md"
	opened, err := a.NotesTyposOpenDocumentForWindow("detached", typosPath, "markdown", "content")
	if err != nil {
		t.Fatal(err)
	}
	if !opened {
		t.Fatal("typos document did not open")
	}
	if !a.lspManager.Has(projectA, typosLspLanguageID) || a.lspManager.Has(projectB, typosLspLanguageID) {
		t.Fatal("typos server did not use the detached window's project")
	}

	if err := a.NotesLspCloseDocumentForWindow("detached", lspPath); err != nil {
		t.Fatal(err)
	}
	if err := a.NotesTyposCloseDocumentForWindow("detached", typosPath); err != nil {
		t.Fatal(err)
	}

	if err := a.NotesLspOpenDocumentForWindow("detached", lspPath, "scopedtest", "content"); err != nil {
		t.Fatal(err)
	}
	if opened, err := a.NotesTyposOpenDocumentForWindow("detached", typosPath, "markdown", "content"); err != nil || !opened {
		t.Fatalf("reopen typos document before window release = (%v, %v)", opened, err)
	}
	a.releaseNotesWindow("detached")
	if a.lspDocs.IsOpen(filepath.Join(projectA, "file.scopedtest")) {
		t.Fatal("detached LSP document remained open after window release")
	}
	if a.typosDocs.IsOpen(filepath.Join(projectA, "file.md")) {
		t.Fatal("detached typos document remained open after window release")
	}
}

func TestNotesDiagnosticsAreScopedToEveryOwningWindow(t *testing.T) {
	a := NewWailsApp()
	filePath := filepath.Join(t.TempDir(), "notes.md")
	a.registerNotesLspWindow(filePath, "main")
	a.registerNotesLspWindow(filePath, "detached")

	payloads := a.notesWindowDiagnosticsForAll(lsp.DiagnosticsPayload{
		URI: lsp.FilePathToURI(filePath),
	})
	if len(payloads) != 2 {
		t.Fatalf("diagnostic owners = %d, want 2", len(payloads))
	}

	owners := map[string]bool{}
	for _, payload := range payloads {
		owners[payload.WindowID] = true
	}
	if !owners["main"] || !owners["detached"] {
		t.Fatalf("diagnostics were not sent to both owning windows: %v", owners)
	}

	a.unregisterNotesLspWindow(filePath, "detached")
	payloads = a.notesWindowDiagnosticsForAll(lsp.DiagnosticsPayload{
		URI: lsp.FilePathToURI(filePath),
	})
	if len(payloads) != 1 || payloads[0].WindowID != "main" {
		t.Fatalf("remaining diagnostic owners = %v, want only main", payloads)
	}
}

func TestReleasingNotesWindowCleansLSPAndTyposOwners(t *testing.T) {
	a := NewWailsApp()
	filePath := filepath.Join(t.TempDir(), "notes.md")
	if err := a.notesWindows.register("detached", notes.FileContext{}); err != nil {
		t.Fatal(err)
	}
	a.registerNotesLspWindow(filePath, "main")
	a.registerNotesLspWindow(filePath, "detached")
	a.registerNotesTyposWindow(filePath, "detached")

	a.releaseNotesWindow("detached")
	if _, ok := a.notesWindows.context("detached"); ok {
		t.Fatal("released window context remains registered")
	}
	owners := a.notesLspWindowsForURI(lsp.FilePathToURI(filePath))
	if len(owners) != 1 || owners[0] != "main" {
		t.Fatalf("remaining diagnostic owners = %v, want only main", owners)
	}
	if a.registerNotesLspWindow(filePath, "detached") {
		t.Fatal("closed window accepted a new LSP document registration")
	}
}
