package remote

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"

	"github.com/lmorg/ttyphoon/config"
	"github.com/pkg/sftp"
)

// SFTP owns one SFTP subsystem channel, not the underlying SSH master.
type SFTP struct {
	*sftp.Client
	cmd      *exec.Cmd
	stdout   io.ReadCloser
	stderr   *limitedBuffer
	once     sync.Once
	closeErr error
}

// OpenSFTP opens a channel on the approved master. ctx controls the handshake,
// not the lifetime of a successfully opened channel.
func (s *Session) OpenSFTP(ctx context.Context) (*SFTP, error) {
	if ctx == nil {
		return nil, errors.New("SFTP requires a context")
	}
	if s == nil || s.done == nil || s.sshPath == "" || s.controlPath == "" {
		return nil, errors.New("SFTP requires an active SSH session")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.finished() {
		return nil, errors.New("SSH connection is closed")
	}
	// If the control socket disappears, OpenSSH otherwise tries a new connection.
	cmd := exec.Command(s.sshPath, "-F", os.DevNull, "-S", s.controlPath,
		"-o", "ControlMaster=no", "-o", "BatchMode=yes", "-o", "ProxyCommand=/bin/false",
		"-o", "ProxyJump=none", "-s", "--", s.Destination.Host, "sftp")
	cmd.Env = []string{}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("open SFTP input: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("open SFTP output: %w", err)
	}
	stderr := &limitedBuffer{maxBytes: int(config.RemoteSettings().Manager.MaxDiagnosticSizeKB * 1024)}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, fmt.Errorf("start SFTP channel: %w", err)
	}
	type result struct {
		client *sftp.Client
		err    error
	}
	results := make(chan result, 1)
	go func() {
		client, err := sftp.NewClientPipe(stdout, stdin)
		results <- result{client, err}
	}()
	var outcome result
	select {
	case outcome = <-results:
	case <-ctx.Done():
		_ = cmd.Process.Kill()
		_ = stdout.Close()
		outcome = <-results
		if outcome.client != nil {
			_ = outcome.client.Close()
		}
		_ = cmd.Wait()
		return nil, ctx.Err()
	case <-s.done:
		_ = cmd.Process.Kill()
		_ = stdout.Close()
		outcome = <-results
		if outcome.client != nil {
			_ = outcome.client.Close()
		}
		_ = cmd.Wait()
		return nil, errors.New("SSH connection closed while opening SFTP")
	}
	if outcome.err != nil {
		_ = cmd.Process.Kill()
		_ = stdout.Close()
		waitErr := cmd.Wait()
		return nil, fmt.Errorf("open SFTP subsystem: %w (ssh: %v; %s)", outcome.err, waitErr, stderr.String())
	}
	return &SFTP{Client: outcome.client, cmd: cmd, stdout: stdout, stderr: stderr}, nil
}

// Close closes the channel and reaps its SSH subprocess.
func (s *SFTP) Close() error {
	s.once.Do(func() {
		done := make(chan error, 1)
		go func() {
			closeErr := s.Client.Close()
			waitErr := s.cmd.Wait()
			if waitErr != nil {
				waitErr = fmt.Errorf("SFTP SSH process: %w: %s", waitErr, s.stderr.String())
			}
			done <- errors.Join(closeErr, waitErr)
		}()
		select {
		case s.closeErr = <-done:
		case <-time.After(config.RemoteSettings().Manager.ShutdownTimeout):
			killErr := s.cmd.Process.Kill()
			_ = s.stdout.Close()
			waitErr := <-done
			s.closeErr = errors.Join(errors.New("timed out closing SFTP channel"), killErr, waitErr)
		}
	})
	return s.closeErr
}
