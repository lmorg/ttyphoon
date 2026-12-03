//go:build !no_cachedb

package tmux

import (
	"encoding/base64"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/lmorg/ttyphoon/config"
	"github.com/lmorg/ttyphoon/utils/cache"
	"github.com/lmorg/ttyphoon/utils/cache/cachedb"
)

type paneContextTestRenderer struct{ paneCreationTestRenderer }

func (*paneContextTestRenderer) TriggerLazyRedraw() {}

func TestPaneContextCacheAndAttach(t *testing.T) {
	oldPath := cache.DbPath()
	oldEnabled := config.Config.Tmux.Enabled
	cache.SetPath(filepath.Join(t.TempDir(), "cache.db"))
	cache.InitCache()
	config.Config.Tmux.Enabled = false
	t.Cleanup(func() {
		cache.SetPath(oldPath)
		config.Config.Tmux.Enabled = oldEnabled
	})

	info := &paneInfo{Id: "%42", WindowId: "@1", PanePid: "123", Socket: "/tmp/tmux", ServerStart: "456", Width: 80, Height: 24, PathStart: "/initial"}
	key := info.contextCacheKey()
	reporter := &PaneT{contextKey: key}
	reporter.ReportWorkingDirectory("/reported")
	reporter.ReportEnvironment(map[string]string{
		"SSH_AUTH_SOCK": "/tmp/agent socket",
		"SSH_AGENT_PID": "1234",
		"SECRET":        "must-not-be-persisted",
	})
	var storedPwd string
	var storedEnv map[string]string
	if !cachedb.Read(cache.NS_TMUX_PANE_CONTEXT, key+":pwd", &storedPwd) ||
		!cachedb.Read(cache.NS_TMUX_PANE_CONTEXT, key+":env", &storedEnv) {
		t.Fatal("reported pane context was not persisted")
	}
	if storedPwd != "/reported" || !reflect.DeepEqual(storedEnv, map[string]string{
		"SSH_AUTH_SOCK": "/tmp/agent socket", "SSH_AGENT_PID": "1234",
	}) {
		t.Fatalf("stored context = %q %#v", storedPwd, storedEnv)
	}
	reporter.ReportWorkingDirectory("/changed")
	storedEnv = nil
	if !cachedb.Read(cache.NS_TMUX_PANE_CONTEXT, key+":env", &storedEnv) || storedEnv["SSH_AGENT_PID"] != "1234" {
		t.Fatalf("pwd update changed cached environment: %#v", storedEnv)
	}
	reporter.ReportWorkingDirectory("/reported")

	other := paneInfo{Id: "%43", WindowId: "@1", PanePid: "124", Socket: "/tmp/tmux", ServerStart: "456", Width: 80, Height: 24, PathStart: "/initial"}
	cache.Write(cache.NS_TMUX_PANE_CONTEXT, other.contextCacheKey()+":pwd", "/stale", cache.Days(365))
	cache.Write(cache.NS_TMUX_PANE_CONTEXT, other.contextCacheKey()+":env", map[string]string{"SSH_AUTH_SOCK": "/stale"}, cache.Days(365))

	for _, test := range []struct {
		name     string
		attach   bool
		info     paneInfo
		pending  bool
		wantPwd  string
		wantSock string
		wantPID  string
	}{
		{name: "attached pane", attach: true, info: *info, wantPwd: "/reported", wantSock: "/tmp/agent socket", wantPID: "1234"},
		{name: "restore disabled", info: *info, wantPwd: "/initial", wantSock: "/startup", wantPID: "startup-pid"},
		{name: "pane absent from attach snapshot", attach: true, info: other, wantPwd: "/initial", wantSock: "/startup", wantPID: "startup-pid"},
		{name: "new tmux server", attach: true, info: paneInfo{Id: "%42", WindowId: "@1", PanePid: "123", Socket: "/tmp/tmux", ServerStart: "457", Width: 80, Height: 24, PathStart: "/initial"}, wantPwd: "/initial", wantSock: "/startup", wantPID: "startup-pid"},
		{name: "explicit creation seed wins", attach: true, info: *info, pending: true, wantPwd: "/created", wantSock: "/created-sock"},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := &Tmux{
				wins: newWindowMap(), panes: newPaneMap(), renderer: &paneContextTestRenderer{},
				initialEnvVars: map[string]string{"SSH_AUTH_SOCK": "/startup", "SSH_AGENT_PID": "startup-pid", "PATH": "/bin"},
			}
			if test.attach {
				client.attachPaneContextKeys = map[string]bool{key: true}
			}
			if test.pending {
				client.pendingPaneState = map[string]paneStartupState{
					test.info.Id: {workingDirectory: "/created", environment: map[string]string{"SSH_AUTH_SOCK": "/created-sock"}},
				}
			}
			pane := client.newPane(&test.info)
			t.Cleanup(pane.exit)
			env := pane.term.GetEnvVars()
			if pane.Pwd() != test.wantPwd || env["SSH_AUTH_SOCK"] != test.wantSock || env["SSH_AGENT_PID"] != test.wantPID {
				t.Fatalf("pane context = (%q, %#v), want (%q, %q, %q)", pane.Pwd(), env, test.wantPwd, test.wantSock, test.wantPID)
			}
		})
	}

	reporter.ReportEnvironment(map[string]string{"SSH_AUTH_SOCK": ""})
	storedEnv = nil
	if !cachedb.Read(cache.NS_TMUX_PANE_CONTEXT, key+":env", &storedEnv) || !reflect.DeepEqual(storedEnv, map[string]string{"SSH_AUTH_SOCK": ""}) {
		t.Fatalf("unset and empty values were not preserved: %#v", storedEnv)
	}
	if !cachedb.Read(cache.NS_TMUX_PANE_CONTEXT, key+":pwd", &storedPwd) || storedPwd != "/reported" {
		t.Fatalf("environment update changed cached pwd: %q", storedPwd)
	}
	client := &Tmux{
		wins: newWindowMap(), panes: newPaneMap(), renderer: &paneContextTestRenderer{},
		initialEnvVars:        map[string]string{"SSH_AGENT_PID": "should-be-unset", "SSH_AUTH_SOCK": "should-be-empty"},
		attachPaneContextKeys: map[string]bool{key: true},
	}
	pane := client.newPane(info)
	t.Cleanup(pane.exit)
	environment := pane.term.GetEnvVars()
	sock, sockSet := environment["SSH_AUTH_SOCK"]
	if _, ok := environment["SSH_AGENT_PID"]; ok || !sockSet || sock != "" {
		t.Fatalf("restored unset and empty values = %#v", environment)
	}

	env := base64.StdEncoding.EncodeToString([]byte("SSH_AUTH_SOCK=/updated.sock\x00SECRET=excluded\x00"))
	pane.buf.Write([]byte("\x1b]7;file:///updated%20by%20shell\x1b\\\x1b_begin;output-block;{\"EnvVarsBase64\":\"" + env + "\"}\x1b\\"))
	deadline := time.Now().Add(5 * time.Second)
	for {
		current := pane.term.GetEnvVars()
		if current["SSH_AUTH_SOCK"] == "/updated.sock" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("shell report not processed: %#v", current)
		}
		time.Sleep(10 * time.Millisecond)
	}
	storedEnv = nil
	if !cachedb.Read(cache.NS_TMUX_PANE_CONTEXT, key+":pwd", &storedPwd) ||
		!cachedb.Read(cache.NS_TMUX_PANE_CONTEXT, key+":env", &storedEnv) ||
		storedPwd != "/updated by shell" || !reflect.DeepEqual(storedEnv, map[string]string{"SSH_AUTH_SOCK": "/updated.sock"}) {
		t.Fatalf("shell report was not persisted: %q %#v", storedPwd, storedEnv)
	}
}

func TestPaneContextCacheRequiresFullIdentity(t *testing.T) {
	info := paneInfo{Id: "%1", PanePid: "2", Socket: "/tmp/tmux", ServerStart: "3"}
	if info.contextCacheKey() == "" {
		t.Fatal("complete identity has no cache key")
	}

	info.ServerStart = ""
	if info.contextCacheKey() != "" {
		t.Fatal("incomplete identity must not use a cache key")
	}
}
