package notes

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strings"
)

// RemoteProjectRoot discovers project markers using the supplied remote
// filesystem. home may be empty when the remote home directory is unknown.
func RemoteProjectRoot(ctx context.Context, filesystem interface {
	Stat(string) (fs.FileInfo, error)
}, cwd, home string) (string, error) {
	if ctx == nil || filesystem == nil {
		return "", errors.New("remote project discovery requires a context and filesystem")
	}
	if !path.IsAbs(cwd) || strings.ContainsRune(cwd, 0) {
		return "", errors.New("remote working directory must be an absolute path")
	}
	if home != "" && (!path.IsAbs(home) || strings.ContainsRune(home, 0)) {
		return "", errors.New("remote home directory must be an absolute path")
	}
	cwd = path.Clean(cwd)
	if home != "" {
		home = path.Clean(home)
	}
	for current := cwd; ; current = path.Dir(current) {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		gitPath := path.Join(current, ".git")
		_, err := filesystem.Stat(gitPath)
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", ctxErr
		}
		if err == nil {
			return current, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("check remote project marker %q: %w", gitPath, err)
		}
		if err := ctx.Err(); err != nil {
			return "", err
		}
		configPath := path.Join(current, "project.ttyphoon")
		info, err := filesystem.Stat(configPath)
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", ctxErr
		}
		if err == nil && info.IsDir() {
			return current, nil
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("check remote project marker %q: %w", configPath, err)
		}
		if current == home || path.Dir(current) == current {
			return cwd, nil
		}
	}
}
