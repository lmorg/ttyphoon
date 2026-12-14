package remote

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lmorg/ttyphoon/config"
)

var ErrManagerClosed = errors.New("SSH connection manager is closed")

type Manager struct {
	mu       sync.Mutex
	closed   bool
	sessions map[[32]byte]*connectionAttempt
}

type connectionAttempt struct {
	ready   chan struct{}
	cancel  context.CancelFunc
	session *Session
	err     error
}

// Session owns a single authenticated OpenSSH control master.
type Session struct {
	Destination Destination
	sshPath     string
	controlPath string
	cmd         *exec.Cmd
	done        chan struct{}
	waitErr     error
	stderr      limitedBuffer
	closeOnce   sync.Once
}

// Keep Buffer.ReadFrom out of the method set so io.Copy cannot bypass Write.
type limitedBuffer struct {
	buffer   bytes.Buffer
	maxBytes int
}

type recordingPrompter struct {
	Prompter
	mu      sync.Mutex
	secrets []string
}

func (p *recordingPrompter) Prompt(ctx context.Context, prompt Prompt) (string, error) {
	value, err := p.Prompter.Prompt(ctx, prompt)
	if err == nil && prompt.Kind == PromptSecret && value != "" {
		p.mu.Lock()
		p.secrets = append(p.secrets, value)
		p.mu.Unlock()
	}
	return value, err
}

func (p *recordingPrompter) clear() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	values := p.secrets
	p.secrets = nil
	return values
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if available := b.maxBytes - b.buffer.Len(); available > 0 {
		_, _ = b.buffer.Write(p[:min(available, n)])
	}
	return n, nil
}

func (b *limitedBuffer) String() string { return b.buffer.String() }

// Connect approves and opens a connection, or reuses the matching live master.
// The environment must be the same pane snapshot used by Resolve.
func (m *Manager) Connect(ctx context.Context, destination Destination, environment map[string]string, prompter Prompter) (*Session, error) {
	if ctx == nil || prompter == nil {
		return nil, errors.New("SSH connection requires a context and prompter")
	}
	if !destination.Remote || !destination.resolved || destination.Host == "" || invalidHost(destination.Host) ||
		destination.User == "" || invalidOption(destination.User) || destination.Address == "" ||
		invalidOption(destination.Address) || destination.Port < 1 || destination.Port > 65535 {
		return nil, errors.New("SSH connection requires a valid resolved remote destination")
	}
	destination.sshOptions = slices.Clone(destination.sshOptions)
	environment = maps.Clone(environment)
	keyData, err := json.Marshal(struct {
		Destination Destination
		SSHOptions  []string
		Environment map[string]string
	}{destination, destination.sshOptions, environment})
	if err != nil {
		return nil, fmt.Errorf("identify SSH connection: %w", err)
	}
	key := sha256.Sum256(keyData)

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, ErrManagerClosed
	}
	if m.sessions == nil {
		m.sessions = make(map[[32]byte]*connectionAttempt)
	}
	if current := m.sessions[key]; current != nil {
		if current.session != nil && current.session.finished() {
			delete(m.sessions, key)
		} else {
			m.mu.Unlock()
			select {
			case <-current.ready:
				return current.session, current.err
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
	}
	attemptCtx, cancel := context.WithCancel(ctx)
	attempt := &connectionAttempt{ready: make(chan struct{}), cancel: cancel}
	m.sessions[key] = attempt
	m.mu.Unlock()

	session, err := startSession(attemptCtx, destination, environment, prompter)
	cancel()
	m.mu.Lock()
	if m.closed && err == nil {
		m.mu.Unlock()
		_ = session.Close()
		m.mu.Lock()
		session, err = nil, ErrManagerClosed
	}
	attempt.session, attempt.err = session, err
	if err != nil {
		delete(m.sessions, key)
	}
	close(attempt.ready)
	m.mu.Unlock()
	return session, err
}

// Close cancels pending connections and terminates all owned masters.
func (m *Manager) Close() error {
	m.mu.Lock()
	m.closed = true
	attempts := make([]*connectionAttempt, 0, len(m.sessions))
	for _, attempt := range m.sessions {
		attempts = append(attempts, attempt)
		attempt.cancel()
	}
	m.mu.Unlock()
	var result error
	for _, attempt := range attempts {
		<-attempt.ready
		if attempt.session != nil {
			result = errors.Join(result, attempt.session.Close())
		}
	}
	return result
}

func startSession(ctx context.Context, destination Destination, environment map[string]string, prompter Prompter) (*Session, error) {
	settings := config.RemoteSettings().Manager
	answer, err := prompter.Prompt(ctx, Prompt{Kind: PromptApproval, Destination: destination})
	if err != nil {
		return nil, fmt.Errorf("SSH connection approval: %w", err)
	}
	if answer != "yes" {
		return nil, errors.New("SSH connection was not approved")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sshPath, err := exec.LookPath("ssh")
	if err != nil {
		return nil, fmt.Errorf("find OpenSSH: %w", err)
	}
	executable, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("find SSH prompt helper: %w", err)
	}
	dir, err := os.MkdirTemp("", "ttyphoon-ssh-")
	if err != nil {
		return nil, fmt.Errorf("create SSH session directory: %w", err)
	}
	controlPath := filepath.Join(dir, "control")
	promptPath := filepath.Join(dir, "prompt")
	recorder := &recordingPrompter{Prompter: prompter}
	server, err := newAskpassServer(promptPath, destination, recorder)
	if err != nil {
		_ = os.Remove(dir)
		return nil, err
	}
	env := maps.Clone(environment)
	if env == nil {
		env = make(map[string]string)
	}
	env["SSH_ASKPASS"] = executable
	env["SSH_ASKPASS_REQUIRE"] = "force"
	delete(env, "SSH_ASKPASS_PROMPT")
	env[askpassModeEnv], env[askpassSocketEnv], env[askpassTokenEnv] = "1", promptPath, server.token
	promptOptions, err := json.Marshal(server.settings)
	if err != nil {
		server.close()
		_ = os.Remove(dir)
		return nil, fmt.Errorf("encode SSH prompt settings: %w", err)
	}
	env[askpassOptionsEnv] = string(promptOptions)
	environ := make([]string, 0, len(env))
	for key, value := range env {
		if key == "" || strings.ContainsAny(key, "=\x00") || strings.ContainsRune(value, 0) {
			server.close()
			_ = os.Remove(dir)
			return nil, errors.New("invalid pane environment")
		}
		environ = append(environ, key+"="+value)
	}
	slices.Sort(environ)
	args := []string{"-M", "-N", "-S", controlPath, "-o", "ControlPersist=no", "-o", "ForkAfterAuthentication=no",
		"-o", "StrictHostKeyChecking=ask", "-o", "BatchMode=no", "-o", "ProxyJump=none",
		"-o", "User=" + destination.User, "-o", "HostName=" + destination.Address,
		"-o", "Port=" + strconv.Itoa(destination.Port)}
	args = append(args, destination.sshOptions...)
	args = append(args, "--", destination.Host)
	cmd := exec.Command(sshPath, args...)
	cmd.Env = environ
	session := &Session{Destination: destination, sshPath: sshPath, controlPath: controlPath, cmd: cmd, done: make(chan struct{})}
	session.stderr.maxBytes = int(settings.MaxDiagnosticSizeKB * 1024)
	cmd.Stderr = &session.stderr
	if err := cmd.Start(); err != nil {
		server.close()
		_ = os.Remove(dir)
		return nil, fmt.Errorf("start OpenSSH: %w", err)
	}
	go func() {
		session.waitErr = cmd.Wait()
		server.close()
		_ = os.Remove(controlPath)
		_ = os.Remove(dir)
		close(session.done)
	}()

	ticker := time.NewTicker(settings.ReadyPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			_ = session.Close()
			return nil, ctx.Err()
		case <-session.done:
			select {
			case err := <-server.failed:
				return nil, err
			default:
			}
			values := recorder.clear()
			for _, value := range environment {
				values = append(values, value)
			}
			detail := redactValues(session.stderr.String(), values)
			if session.waitErr == nil {
				return nil, errors.New("OpenSSH exited before establishing a control connection")
			}
			if detail != "" {
				return nil, fmt.Errorf("OpenSSH connection failed: %w: %s", session.waitErr, detail)
			}
			return nil, fmt.Errorf("OpenSSH connection failed: %w", session.waitErr)
		case err := <-server.failed:
			_ = session.Close()
			return nil, err
		case <-ticker.C:
			if _, err := os.Stat(controlPath); err != nil {
				if errors.Is(err, os.ErrNotExist) {
					continue
				}
				_ = session.Close()
				return nil, fmt.Errorf("inspect SSH control socket: %w", err)
			}
			checkCtx, cancel := context.WithTimeout(ctx, settings.ReadyTimeout)
			check := exec.CommandContext(checkCtx, sshPath, "-F", os.DevNull, "-S", controlPath, "-O", "check", "--", destination.Host)
			check.Env = environ
			err := check.Run()
			cancel()
			if err == nil {
				recorder.clear()
				return session, nil
			}
		}
	}
}

func (s *Session) finished() bool {
	select {
	case <-s.done:
		return true
	default:
		return false
	}
}

// Finished reports whether the owned OpenSSH control master has exited.
func (s *Session) Finished() bool {
	return s.finished()
}

// Close terminates the owned OpenSSH master and waits for its cleanup.
func (s *Session) Close() error {
	var signalErr error
	s.closeOnce.Do(func() {
		if !s.finished() {
			if err := s.cmd.Process.Signal(os.Interrupt); err != nil && !errors.Is(err, os.ErrProcessDone) {
				signalErr = err
			}
		}
	})
	select {
	case <-s.done:
	case <-time.After(config.RemoteSettings().Manager.ShutdownTimeout):
		if err := s.cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			signalErr = errors.Join(signalErr, err)
		}
		<-s.done
	}
	return signalErr
}
