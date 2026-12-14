package virtualterm

import (
	"fmt"
	"testing"
	"time"

	"github.com/lmorg/ttyphoon/config"
	"github.com/lmorg/ttyphoon/types"
)

func TestParseOSC7URI(t *testing.T) {
	tests := []struct {
		name     string
		params   []string
		wantHost string
		wantPath string
		wantOK   bool
	}{
		{
			name:     "decodes escaped path bytes",
			params:   []string{"file://localhost/tmp/my%20folder/caf%C3%A9"},
			wantHost: "localhost",
			wantPath: "/tmp/my folder/café",
			wantOK:   true,
		},
		{
			name:     "preserves plus in path",
			params:   []string{"file:///tmp/a+b"},
			wantPath: "/tmp/a+b",
			wantOK:   true,
		},
		{
			name:     "rejoins semicolon-delimited OSC parameters",
			params:   []string{"file:///tmp/a", "b"},
			wantPath: "/tmp/a;b",
			wantOK:   true,
		},
		{
			name:   "rejects empty payload",
			params: nil,
		},
		{
			name:   "rejects other schemes",
			params: []string{"https://example.com/tmp"},
		},
		{
			name:   "rejects relative file URI",
			params: []string{"file:relative/path"},
		},
		{
			name:   "rejects invalid percent escape",
			params: []string{"file:///tmp/%zz"},
		},
		{
			name:   "rejects query",
			params: []string{"file:///tmp/path?query"},
		},
		{
			name:   "rejects fragment",
			params: []string{"file:///tmp/path#fragment"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			host, path, ok := parseOSC7URI(test.params)
			if host != test.wantHost || path != test.wantPath || ok != test.wantOK {
				t.Fatalf("parseOSC7URI(%q) = (%q, %q, %t), want (%q, %q, %t)",
					test.params, host, path, ok, test.wantHost, test.wantPath, test.wantOK)
			}
		})
	}
}

func TestOSC7TracksCurrentHostIndependentlyOfPath(t *testing.T) {
	tile := &initialWorkingDirectoryTestTile{pwd: "/same"}
	renderer := &initialWorkingDirectoryTestRenderer{}
	term := &Term{
		tile:     tile,
		renderer: renderer,
		_normBuf: types.Screen{&types.Row{}},
		size:     &types.XY{X: 1, Y: 1},
	}
	term.screen = &term._normBuf
	if term.CurrentHost() != "" {
		t.Fatal("terminal reported a host before OSC 7")
	}
	term.osc7UpdatePath([]string{"file://first.example/same"})
	term.osc7UpdatePath([]string{"file://second.example/same"})
	if got := term.CurrentHost(); got != "second.example" || tile.Pwd() != "/same" || renderer.refreshes != 0 || !term.pendingNotesRefresh {
		t.Fatalf("host = %q, pwd = %q, refreshes = %d", got, tile.Pwd(), renderer.refreshes)
	}
	term.osc7UpdatePath([]string{"https://invalid/same"})
	if got := term.CurrentHost(); got != "second.example" {
		t.Fatalf("invalid OSC 7 changed host to %q", got)
	}
	term.osc7UpdatePath([]string{"file:///same"})
	if got := term.CurrentHost(); got != "" {
		t.Fatalf("empty OSC 7 host = %q", got)
	}
}

type osc7EnvironmentTestRenderer struct {
	types.Renderer
	term     *Term
	hosts    []string
	envValue string
}

func (renderer *osc7EnvironmentTestRenderer) TriggerLazyRedraw() {}

func (renderer *osc7EnvironmentTestRenderer) RefreshNotes() {
	renderer.hosts = append(renderer.hosts, renderer.term.CurrentHost())
	renderer.envValue = renderer.term.GetEnvVars()["OSC7_TEST"]
}

func TestOSC7ReadLoopRefreshesNotesOutsideTerminalLock(t *testing.T) {
	for _, terminator := range []string{"\a", "\x1b\\"} {
		t.Run(fmt.Sprintf("%q", terminator), func(t *testing.T) {
			term := newParserTestTerm()
			tile := &initialWorkingDirectoryTestTile{}
			renderer := &osc7EnvironmentTestRenderer{term: term}
			term.tile, term.renderer = tile, renderer
			term.SetInitialEnvVars(map[string]string{"OSC7_TEST": "captured"})
			pty := term.Pty.(*parserTestPty)
			pty.FeedInput([]byte("\x1b]7;file://unconfigured.example/project" + terminator +
				"\x1b]7;file://localhost/local" + terminator))

			done := make(chan struct{})
			go func() {
				term.readLoop()
				close(done)
			}()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("OSC 7 blocked while Notes captured the terminal environment")
			}
			if len(renderer.hosts) != 2 || renderer.hosts[0] != "unconfigured.example" || renderer.hosts[1] != "localhost" {
				t.Fatalf("Notes refresh hosts = %v", renderer.hosts)
			}
			if renderer.envValue != "captured" || tile.Pwd() != "/local" || term.pendingNotesRefresh {
				t.Fatalf("environment=%q, pwd=%q, pending refresh=%t", renderer.envValue, tile.Pwd(), term.pendingNotesRefresh)
			}
		})
	}
}

func TestOSC133UpdatesTerminalState(t *testing.T) {
	term := &Term{}
	if got := term.State(); got != types.TermStateUnknown {
		t.Fatalf("initial State() = %d, want %d", got, types.TermStateUnknown)
	}

	tests := []struct {
		marker string
		state  types.TermStateT
	}{
		{marker: "A", state: types.TermStatePromptStart},
		{marker: "B", state: types.TermStatePromptEnd},
		{marker: "C", state: types.TermStateCommandOutputStart},
		{marker: "D", state: types.TermStateCommandFinished},
	}

	for _, test := range tests {
		t.Run(test.marker, func(t *testing.T) {
			params := []string{test.marker}
			if test.marker == "D" {
				params = append(params, "0")
			}
			term.osc133UpdateState(params)
			if got := term.State(); got != test.state {
				t.Fatalf("State() after OSC 133;%s = %d, want %d", test.marker, got, test.state)
			}
		})
	}

	term.osc133UpdateState(nil)
	term.osc133UpdateState([]string{"E"})
	if got := term.State(); got != types.TermStateCommandFinished {
		t.Fatalf("State() after invalid marker = %d, want unchanged %d", got, types.TermStateCommandFinished)
	}
}

func TestOSCColorQueriesDoNotReplyInTmuxMode(t *testing.T) {
	previous := config.Config.Tmux.Enabled
	config.Config.Tmux.Enabled = true
	t.Cleanup(func() { config.Config.Tmux.Enabled = previous })

	term := newParserTestTerm()
	pty := term.Pty.(*parserTestPty)

	term.osc4ColorNumber([]string{"99", "?"}, "\a")
	term.osc1xColorFgBG(10, []string{"?"}, "\a")
	term.osc1xColorFgBG(11, []string{"?"}, "\a")

	if len(pty.out) != 0 {
		t.Fatalf("tmux mode emitted OSC query replies: %q", pty.out)
	}
}

func TestOSCColorQueriesReplyOutsideTmuxMode(t *testing.T) {
	previous := config.Config.Tmux.Enabled
	config.Config.Tmux.Enabled = false
	t.Cleanup(func() { config.Config.Tmux.Enabled = previous })

	term := newParserTestTerm()
	pty := term.Pty.(*parserTestPty)

	term.osc4ColorNumber([]string{"99", "?"}, "\a")
	term.osc1xColorFgBG(10, []string{"?"}, "\x1b\\")
	term.osc1xColorFgBG(11, []string{"?"}, "\a")

	palette := types.SGR_COLOR_256[99]
	fg, bg := types.SGR_COLOR_FOREGROUND, types.SGR_COLOR_BACKGROUND
	want := fmt.Sprintf("\x1b]4;99;rgb:%x/%x/%x\a\x1b]10;rgb:%x/%x/%x\x1b\\\x1b]11;rgb:%x/%x/%x\a",
		palette.Red, palette.Green, palette.Blue, fg.Red, fg.Green, fg.Blue, bg.Red, bg.Green, bg.Blue)
	if got := string(pty.out); got != want {
		t.Fatalf("standalone OSC replies = %q, want %q", got, want)
	}
}
