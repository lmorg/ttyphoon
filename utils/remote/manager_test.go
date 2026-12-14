package remote

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/adrg/xdg"
	"github.com/lmorg/ttyphoon/app"
	"github.com/lmorg/ttyphoon/config"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

func TestMain(m *testing.M) {
	if handled, err := RunAskpass(os.Args[1:], os.Stdout); handled {
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func loadRemoteTestConfig(t *testing.T, contents string) {
	t.Helper()
	previousDirs := xdg.ConfigDirs
	xdg.ConfigDirs = []string{t.TempDir()}
	t.Cleanup(func() {
		xdg.ConfigDirs = previousDirs
		if err := config.LoadConfig(); err != nil {
			t.Errorf("restore configuration: %v", err)
		}
	})
	dir := filepath.Join(xdg.ConfigDirs[0], app.DirName)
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

func TestManagerHonorsConfiguredDiagnosticLimit(t *testing.T) {
	loadRemoteTestConfig(t, "Remote:\n  Manager:\n    MaxDiagnosticSizeKB: 1\n")
	dir := t.TempDir()
	script := "#!/bin/sh\nprintf '%s' '" + strings.Repeat("Z", 3000) + "' >&2\nexit 1\n"
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var manager Manager
	defer manager.Close()
	_, err := manager.Connect(ctx, Destination{Remote: true, Host: "remote", Address: "remote", User: "user", Port: 22, resolved: true}, nil, &testPrompter{})
	if err == nil || strings.Count(err.Error(), "Z") != 1024 {
		t.Fatalf("configured diagnostic limit ignored: %v", err)
	}
}

type testPrompter struct {
	mu       sync.Mutex
	prompts  []Prompt
	password string
	decline  PromptKind
}

func (p *testPrompter) Prompt(ctx context.Context, prompt Prompt) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.prompts = append(p.prompts, prompt)
	if prompt.Kind == p.decline {
		return "", errors.New("declined")
	}
	if prompt.Kind == PromptSecret {
		return p.password, nil
	}
	return "yes", nil
}

func (p *testPrompter) count(kind PromptKind) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, prompt := range p.prompts {
		if prompt.Kind == kind {
			n++
		}
	}
	return n
}

type testSSHServer struct {
	listener          net.Listener
	conns             sync.Map
	wg                sync.WaitGroup
	logins            atomic.Int32
	authenticatedUser atomic.Pointer[string]
	accepts           atomic.Int32
	holdSFTP          atomic.Bool
	releaseSFTP       chan struct{}
	commands          chan string
}

func startTestSSHServer(t *testing.T, address string) *testSSHServer {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	server := &testSSHServer{listener: listener, releaseSFTP: make(chan struct{}), commands: make(chan string, 8)}
	settings := &ssh.ServerConfig{PasswordCallback: func(metadata ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
		server.logins.Add(1)
		if string(password) != "test-password" {
			return nil, errors.New("bad password")
		}
		user := metadata.User()
		server.authenticatedUser.Store(&user)
		return nil, nil
	}}
	settings.AddHostKey(signer)
	server.wg.Add(1)
	go func() {
		defer server.wg.Done()
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			server.accepts.Add(1)
			server.conns.Store(conn, true)
			server.wg.Add(1)
			go func() {
				defer server.wg.Done()
				defer server.conns.Delete(conn)
				defer conn.Close()
				sshConn, channels, requests, err := ssh.NewServerConn(conn, settings)
				if err != nil {
					return
				}
				defer sshConn.Close()
				go ssh.DiscardRequests(requests)
				for channel := range channels {
					if channel.ChannelType() != "session" {
						_ = channel.Reject(ssh.Prohibited, "unsupported channel")
						continue
					}
					ch, requests, err := channel.Accept()
					if err != nil {
						continue
					}
					server.wg.Add(1)
					go func() {
						defer server.wg.Done()
						defer ch.Close()
						for request := range requests {
							if request.Type == "exec" {
								var command struct{ Command string }
								if ssh.Unmarshal(request.Payload, &command) != nil {
									_ = request.Reply(false, nil)
									continue
								}
								server.commands <- command.Command
								_ = request.Reply(true, nil)
								_, _ = ch.Write([]byte("/home/test-user"))
								_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
								return
							}
							var subsystem struct{ Name string }
							if request.Type != "subsystem" || ssh.Unmarshal(request.Payload, &subsystem) != nil || subsystem.Name != "sftp" {
								_ = request.Reply(false, nil)
								continue
							}
							_ = request.Reply(true, nil)
							if server.holdSFTP.Load() {
								<-server.releaseSFTP
							}
							sftpServer, err := sftp.NewServer(ch)
							if err == nil {
								_ = sftpServer.Serve()
							}
							_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
							return
						}
					}()
				}
			}()
		}
	}()
	return server
}

func (s *testSSHServer) close() {
	_ = s.listener.Close()
	s.conns.Range(func(key, _ any) bool {
		_ = key.(net.Conn).Close()
		return true
	})
	s.wg.Wait()
}

func setupTestSSH(t *testing.T, address string) (string, map[string]string) {
	t.Helper()
	sshPath, err := exec.LookPath("ssh")
	if err != nil {
		t.Skip("OpenSSH is not installed")
	}
	_, port, err := net.SplitHostPort(address)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "ssh_config")
	contents := fmt.Sprintf(`Host remote-test
  HostName 127.0.0.1
  User test-user
  Port %s
  UserKnownHostsFile %s
  GlobalKnownHostsFile /dev/null
  PreferredAuthentications password
  PubkeyAuthentication no
  NumberOfPasswordPrompts 1
`, port, filepath.Join(dir, "known_hosts"))
	if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
	wrapper := filepath.Join(dir, "ssh")
	if err := os.WriteFile(wrapper, []byte("#!/bin/sh\nexec "+quote(sshPath)+" -F "+quote(path)+" \"$@\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	return path, map[string]string{"SHELL": "/bin/sh", "PATH": "/usr/bin:/bin"}
}

func TestManagerApprovesAuthenticatesAndReusesConnection(t *testing.T) {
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
	first, err := manager.Connect(ctx, destination, env, prompter)
	if err != nil {
		t.Fatal(err)
	}
	second, err := manager.Connect(ctx, destination, env, prompter)
	if err != nil || second != first {
		t.Fatalf("connection was not reused: %v", err)
	}
	if server.logins.Load() != 1 || prompter.count(PromptApproval) != 1 ||
		prompter.count(PromptConfirm) != 1 || prompter.count(PromptSecret) != 1 {
		t.Fatalf("unexpected authentication: logins=%d prompts=%+v", server.logins.Load(), prompter.prompts)
	}
	for _, prompt := range prompter.prompts {
		if prompt.Kind == PromptConfirm && !strings.Contains(prompt.Message, "SHA256:") {
			t.Fatal("host-key confirmation did not include the fingerprint")
		}
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	reconnected, err := manager.Connect(ctx, destination, env, prompter)
	if err != nil || reconnected == first {
		t.Fatalf("connection was not re-established: %v", err)
	}
	if prompter.count(PromptApproval) != 2 || prompter.count(PromptConfirm) != 1 || server.logins.Load() != 2 {
		t.Fatal("reconnection did not request approval or reuse the known host key")
	}
	if err := manager.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Connect(ctx, destination, env, prompter); !errors.Is(err, ErrManagerClosed) {
		t.Fatalf("closed manager accepted connection: %v", err)
	}
}

type usernameChangePrompter struct {
	testPrompter
	user string
}

func (p *usernameChangePrompter) Prompt(ctx context.Context, prompt Prompt) (string, error) {
	if prompt.Kind == PromptSecret && prompt.Destination.User != p.user {
		return "", &CredentialsChangedError{User: p.user, Password: p.password}
	}
	return p.testPrompter.Prompt(ctx, prompt)
}

func TestManagerUsernameChangeRestartsWithoutSendingPasswordToOldAccount(t *testing.T) {
	server := startTestSSHServer(t, "127.0.0.1:0")
	defer server.close()
	_, env := setupTestSSH(t, server.listener.Addr().String())
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	destination, err := Resolve(ctx, "remote-test", env)
	if err != nil {
		t.Fatal(err)
	}
	prompter := &usernameChangePrompter{testPrompter: testPrompter{password: "test-password"}, user: "chosen-user"}
	var manager Manager
	defer manager.Close()
	_, err = manager.Connect(ctx, destination, env, prompter)
	var changed *CredentialsChangedError
	if !errors.As(err, &changed) || changed.User != "chosen-user" || changed.Password != "test-password" {
		t.Fatalf("username change was not returned: %v", err)
	}
	if strings.Contains(err.Error(), "test-password") || server.logins.Load() != 0 {
		t.Fatal("password was exposed or sent to the old account")
	}
	destination, err = ResolveForUser(ctx, "remote-test", env, changed.User)
	if err != nil {
		t.Fatal(err)
	}
	session, err := manager.Connect(ctx, destination, env, prompter)
	if err != nil {
		t.Fatal(err)
	}
	user := server.authenticatedUser.Load()
	if user == nil || *user != "chosen-user" || session.Destination.User != "chosen-user" {
		t.Fatal("connection did not authenticate as the chosen user")
	}
	again, err := manager.Connect(ctx, destination, env, prompter)
	if err != nil || again != session || server.logins.Load() != 1 {
		t.Fatalf("chosen-user connection was not reused: %v", err)
	}
}

func TestManagerRejectsWrongPasswordWithoutLeakingIt(t *testing.T) {
	server := startTestSSHServer(t, "127.0.0.1:0")
	defer server.close()
	_, env := setupTestSSH(t, server.listener.Addr().String())
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	destination, err := Resolve(ctx, "remote-test", env)
	if err != nil {
		t.Fatal(err)
	}
	const secret = "wrong-private-password"
	var manager Manager
	defer manager.Close()
	_, err = manager.Connect(ctx, destination, env, &testPrompter{password: secret})
	if err == nil || strings.Contains(err.Error(), secret) {
		t.Fatalf("authentication failure exposed a secret or succeeded: %v", err)
	}
}

func TestManagerDeclinedHostKeyDoesNotAuthenticate(t *testing.T) {
	server := startTestSSHServer(t, "127.0.0.1:0")
	defer server.close()
	_, env := setupTestSSH(t, server.listener.Addr().String())
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	destination, err := Resolve(ctx, "remote-test", env)
	if err != nil {
		t.Fatal(err)
	}
	prompter := &testPrompter{password: "test-password", decline: PromptConfirm}
	var manager Manager
	defer manager.Close()
	if _, err := manager.Connect(ctx, destination, env, prompter); err == nil {
		t.Fatal("accepted a declined host key")
	}
	if prompter.count(PromptSecret) != 0 || server.logins.Load() != 0 {
		t.Fatal("authenticated after the host key was declined")
	}
}

type blockingPrompter struct {
	started chan struct{}
}

func (p *blockingPrompter) Prompt(ctx context.Context, _ Prompt) (string, error) {
	close(p.started)
	<-ctx.Done()
	return "", ctx.Err()
}

func TestManagerCloseCancelsPendingApproval(t *testing.T) {
	var manager Manager
	prompter := &blockingPrompter{started: make(chan struct{})}
	result := make(chan error, 1)
	go func() {
		_, err := manager.Connect(context.Background(), Destination{Host: "remote", Remote: true, resolved: true, User: "u", Address: "remote", Port: 22}, nil, prompter)
		result <- err
	}()
	<-prompter.started
	if err := manager.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("pending connection was not cancelled: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("pending connection did not finish")
	}
}

func TestManagerRejectsChangedHostKey(t *testing.T) {
	server := startTestSSHServer(t, "127.0.0.1:0")
	address := server.listener.Addr().String()
	_, env := setupTestSSH(t, address)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	destination, err := Resolve(ctx, "remote-test", env)
	if err != nil {
		t.Fatal(err)
	}
	var firstManager Manager
	if _, err := firstManager.Connect(ctx, destination, env, &testPrompter{password: "test-password"}); err != nil {
		server.close()
		t.Fatal(err)
	}
	_ = firstManager.Close()
	server.close()
	replacement := startTestSSHServer(t, address)
	defer replacement.close()
	prompter := &testPrompter{password: "test-password"}
	var manager Manager
	defer manager.Close()
	if _, err := manager.Connect(ctx, destination, env, prompter); err == nil {
		t.Fatal("accepted a changed SSH host key")
	}
	if prompter.count(PromptConfirm) != 0 || prompter.count(PromptSecret) != 0 || replacement.logins.Load() != 0 {
		t.Fatal("changed host key reached confirmation or authentication")
	}
}

func TestManagerDeclinedApprovalDoesNotConnect(t *testing.T) {
	var manager Manager
	defer manager.Close()
	prompter := &testPrompter{decline: PromptApproval}
	_, err := manager.Connect(context.Background(), Destination{
		Host: "remote", Remote: true, resolved: true, User: "u", Address: "remote", Port: 22,
	}, nil, prompter)
	if err == nil || prompter.count(PromptApproval) != 1 {
		t.Fatalf("declined connection: %v", err)
	}
}
