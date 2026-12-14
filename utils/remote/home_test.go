package remote

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHomeDirUsesApprovedMaster(t *testing.T) {
	server := startTestSSHServer(t, "127.0.0.1:0")
	defer server.close()
	_, env := setupTestSSH(t, server.listener.Addr().String())
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	destination, err := Resolve(ctx, "remote-test", env)
	if err != nil {
		t.Fatal(err)
	}

	var manager Manager
	defer manager.Close()
	prompter := &testPrompter{password: "test-password"}
	session, err := manager.Connect(ctx, destination, env, prompter)
	if err != nil {
		t.Fatal(err)
	}
	home, err := session.HomeDir(ctx)
	if err != nil || home != "/home/test-user" {
		t.Fatalf("remote home = %q, %v", home, err)
	}
	if command := <-server.commands; command != `printf '%s' "$HOME"` {
		t.Fatalf("unexpected remote command %q", command)
	}
	if server.accepts.Load() != 1 || prompter.count(PromptApproval) != 1 {
		t.Fatal("home discovery did not reuse the approved master")
	}
	if err := os.Remove(session.controlPath); err != nil {
		t.Fatal(err)
	}
	if _, err := session.HomeDir(ctx); err == nil {
		t.Fatal("home discovery succeeded without its approved control socket")
	}
	if server.accepts.Load() != 1 {
		t.Fatal("home discovery attempted an unapproved reconnection")
	}
}

func TestHomeDirValidatesOutputAndCancellation(t *testing.T) {
	if _, err := (*Session)(nil).HomeDir(context.Background()); err == nil {
		t.Fatal("accepted a nil SSH session")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := (&Session{done: make(chan struct{}), sshPath: "ssh", controlPath: "socket"}).HomeDir(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled home discovery: %v", err)
	}
	for _, test := range []struct {
		name   string
		output string
		valid  bool
	}{
		{"absolute", "/home/user", true},
		{"relative", "home/user", false},
		{"empty", "", false},
		{"line break", "/home/user\nother", false},
		{"oversized", "/" + strings.Repeat("x", 32*1024), false},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			output := filepath.Join(dir, "output")
			if err := os.WriteFile(output, []byte(test.output), 0600); err != nil {
				t.Fatal(err)
			}
			ssh := filepath.Join(dir, "ssh")
			if err := os.WriteFile(ssh, []byte("#!/bin/sh\n/bin/cat \""+output+"\"\n"), 0700); err != nil {
				t.Fatal(err)
			}
			session := &Session{done: make(chan struct{}), sshPath: ssh, controlPath: "socket"}
			home, err := session.HomeDir(context.Background())
			if test.valid && (err != nil || home != test.output) {
				t.Fatalf("home = %q, %v", home, err)
			}
			if !test.valid && err == nil {
				t.Fatalf("accepted invalid home (length %d)", len(home))
			}
		})
	}
}

func TestHomeDirHonorsConfiguredOutputLimit(t *testing.T) {
	loadRemoteTestConfig(t, "Remote:\n  HomeDiscovery:\n    MaxOutputSizeKB: 1\n")
	dir := t.TempDir()
	ssh := filepath.Join(dir, "ssh")
	if err := os.WriteFile(ssh, []byte("#!/bin/sh\nprintf '%s' '/"+strings.Repeat("x", 1500)+"'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	session := &Session{done: make(chan struct{}), sshPath: ssh, controlPath: "socket"}
	if _, err := session.HomeDir(context.Background()); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("configured home discovery limit ignored: %v", err)
	}
}
