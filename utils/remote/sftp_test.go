package remote

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/lmorg/ttyphoon/utils/notes"
)

func TestSFTPUsesApprovedMasterAndFailsClosed(t *testing.T) {
	server := startTestSSHServer(t, "127.0.0.1:0")
	defer server.close()
	_, env := setupTestSSH(t, server.listener.Addr().String())
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	destination, err := Resolve(ctx, "remote-test", env)
	if err != nil {
		t.Fatal(err)
	}
	prompter := &testPrompter{password: "test-password"}
	var manager Manager
	defer manager.Close()
	session, err := manager.Connect(ctx, destination, env, prompter)
	if err != nil {
		t.Fatal(err)
	}
	channel, err := session.OpenSFTP(ctx)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "binary")
	file, err := channel.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write([]byte{0, 1, 2, 255}); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	second, err := session.OpenSFTP(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := second.Stat(path); err != nil {
		t.Fatal(err)
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	root := filepath.Dir(path)
	nested := filepath.Join(root, "nested")
	if err := channel.Mkdir(nested); err != nil {
		t.Fatal(err)
	}
	if err := channel.Mkdir(filepath.Join(root, ".git")); err != nil {
		t.Fatal(err)
	}
	if got, err := notes.RemoteProjectRoot(ctx, channel, nested, root); err != nil || got != root {
		t.Fatalf("discover SFTP project root = %q, %v", got, err)
	}
	if err := channel.Close(); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != string([]byte{0, 1, 2, 255}) {
		t.Fatalf("SFTP file contents: %v, %v", data, err)
	}
	if server.accepts.Load() != 1 || server.logins.Load() != 1 || prompter.count(PromptApproval) != 1 {
		t.Fatal("SFTP did not reuse the approved SSH master")
	}
	if err := os.Remove(session.controlPath); err != nil {
		t.Fatal(err)
	}
	if channel, err := session.OpenSFTP(ctx); err == nil {
		_ = channel.Close()
		t.Fatal("SFTP succeeded without its approved control socket")
	}
	if server.accepts.Load() != 1 || server.logins.Load() != 1 || prompter.count(PromptApproval) != 1 {
		t.Fatal("SFTP attempted an unapproved reconnection")
	}
}

func TestSFTPCancelsStalledHandshake(t *testing.T) {
	server := startTestSSHServer(t, "127.0.0.1:0")
	defer server.close()
	server.holdSFTP.Store(true)
	_, env := setupTestSSH(t, server.listener.Addr().String())
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	destination, err := Resolve(ctx, "remote-test", env)
	if err != nil {
		t.Fatal(err)
	}
	var manager Manager
	defer manager.Close()
	defer close(server.releaseSFTP)
	session, err := manager.Connect(ctx, destination, env, &testPrompter{password: "test-password"})
	if err != nil {
		t.Fatal(err)
	}
	openCtx, stop := context.WithTimeout(ctx, 200*time.Millisecond)
	defer stop()
	_, err = session.OpenSFTP(openCtx)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("stalled handshake did not cancel: %v", err)
	}
}

func TestSFTPRejectsCancelledOrInvalidSession(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := (*Session)(nil).OpenSFTP(context.Background()); err == nil {
		t.Fatal("accepted a nil SSH session")
	}
	if _, err := (&Session{done: make(chan struct{}), sshPath: "ssh", controlPath: "socket"}).OpenSFTP(ctx); err != context.Canceled {
		t.Fatalf("cancelled opening: %v", err)
	}
}
