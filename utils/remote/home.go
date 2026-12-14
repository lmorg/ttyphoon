package remote

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"strings"

	"github.com/lmorg/ttyphoon/config"
)

// HomeDir obtains the login environment's HOME over an existing approved
// master. It never uses the application's home or pane environment as a fallback.
func (s *Session) HomeDir(ctx context.Context) (string, error) {
	if ctx == nil {
		return "", errors.New("remote home discovery requires a context")
	}
	if s == nil || s.done == nil || s.sshPath == "" || s.controlPath == "" {
		return "", errors.New("remote home discovery requires an active SSH session")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if s.finished() {
		return "", errors.New("SSH connection is closed")
	}

	cmd := exec.CommandContext(ctx, s.sshPath, "-F", os.DevNull, "-S", s.controlPath,
		"-o", "ControlMaster=no", "-o", "BatchMode=yes", "-o", "ProxyCommand=/bin/false",
		"-o", "ProxyJump=none", "--", s.Destination.Host, `printf '%s' "$HOME"`)
	cmd.Env = []string{}
	output := &boundedHomeOutput{maxBytes: config.RemoteSettings().HomeDiscovery.MaxOutputSizeKB * 1024}
	cmd.Stdout = output
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("discover remote home: %w", err)
	}
	home := output.String()
	if !path.IsAbs(home) || strings.ContainsAny(home, "\x00\r\n") {
		return "", errors.New("remote home is not a valid absolute path")
	}
	return path.Clean(home), nil
}

type boundedHomeOutput struct {
	buffer   bytes.Buffer
	maxBytes int64
}

func (b *boundedHomeOutput) Write(p []byte) (int, error) {
	if int64(len(p)) > b.maxBytes-int64(b.buffer.Len()) {
		return 0, errors.New("remote home output is too large")
	}
	return b.buffer.Write(p)
}

func (b *boundedHomeOutput) String() string {
	return b.buffer.String()
}
