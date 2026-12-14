package filetools

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/lmorg/ttyphoon/ai/agent/aitypes"
	"github.com/lmorg/ttyphoon/utils/filesystem"
)

func workspaceContext(ctx context.Context, agt aitypes.Agent) (*aitypes.WorkspaceContext, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if provider, ok := agt.(aitypes.WorkspaceProvider); ok {
		workspace, err := provider.WorkspaceContext(ctx)
		if err != nil {
			return nil, err
		}
		if workspace == nil || strings.TrimSpace(workspace.ProjectRoot) == "" {
			return nil, fmt.Errorf("project root is unavailable for the owning terminal pane")
		}
		if workspace.Filesystem == nil {
			return nil, fmt.Errorf("filesystem is unavailable for the owning terminal pane")
		}
		captured := *workspace
		return &captured, nil
	}
	root := strings.TrimSpace(agt.ProjectRoot())
	if root == "" {
		return nil, fmt.Errorf("project root is unavailable for the active terminal pane")
	}
	return &aitypes.WorkspaceContext{Filesystem: filesystem.Local(), ProjectRoot: root}, nil
}

func isCapturedProjectRoot(workspace *aitypes.WorkspaceContext, name string) bool {
	if workspace.Remote {
		return path.Clean(name) == path.Clean(workspace.ProjectRoot)
	}
	root, rootErr := filepath.EvalSymlinks(workspace.ProjectRoot)
	resolved, pathErr := filepath.EvalSymlinks(name)
	return rootErr == nil && pathErr == nil && root == resolved
}

func resolveWorkspacePathContext(ctx context.Context, agt aitypes.Agent, name string) (string, *aitypes.WorkspaceContext, error) {
	workspace, err := workspaceContext(ctx, agt)
	if err != nil {
		return "", nil, err
	}
	resolved, err := resolveCapturedWorkspacePath(workspace, name)
	return resolved, workspace, err
}

func resolveCapturedWorkspacePath(workspace *aitypes.WorkspaceContext, name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", fmt.Errorf("path cannot be empty")
	}
	if workspace.Remote {
		root := path.Clean(workspace.ProjectRoot)
		if err := remoteNotesPathPlaceholder(root); err != nil {
			return "", err
		}
		resolved := name
		if !path.IsAbs(resolved) {
			resolved = path.Join(root, resolved)
		}
		resolved = path.Clean(resolved)
		if resolved != root && !strings.HasPrefix(resolved, strings.TrimRight(root, "/")+"/") {
			return "", fmt.Errorf("path %q is outside the remote project root", name)
		}
		if err := checkRemoteWorkspacePath(workspace, resolved); err != nil {
			return "", err
		}
		return resolved, nil
	}
	return resolveLocalPath(workspace.ProjectRoot, name, true)
}

// SFTP has no openat-style confinement; reject observable symlinks, including
// ancestors of the project, without claiming protection against concurrent swaps.
func checkRemoteWorkspacePath(workspace *aitypes.WorkspaceContext, name string) error {
	prefix := "/"
	for _, segment := range strings.Split(strings.TrimPrefix(name, "/"), "/") {
		if segment == "" {
			continue
		}
		prefix = path.Join(prefix, segment)
		info, err := workspace.Filesystem.Lstat(prefix)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("inspect remote path %q: %w", prefix, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("remote path %q contains a symlink", name)
		}
	}
	return nil
}

func remoteNotesPathPlaceholder(name string) error {
	if name == "" || !path.IsAbs(name) || strings.ContainsRune(name, 0) {
		return fmt.Errorf("remote project root must be an absolute path")
	}
	return nil
}

func workspaceBaseName(workspace *aitypes.WorkspaceContext, name string) string {
	if workspace != nil && workspace.Remote {
		return path.Base(name)
	}
	return filepath.Base(name)
}

func workspaceDirName(workspace *aitypes.WorkspaceContext, name string) string {
	if workspace != nil && workspace.Remote {
		return path.Dir(name)
	}
	return filepath.Dir(name)
}

func workspaceRelative(workspace *aitypes.WorkspaceContext, root, name string) string {
	if workspace != nil && workspace.Remote {
		prefix := strings.TrimRight(root, "/") + "/"
		return strings.TrimPrefix(name, prefix)
	}
	relative, err := filepath.Rel(root, name)
	if err != nil {
		return name
	}
	return relative
}

func workspaceJoin(workspace *aitypes.WorkspaceContext, elem ...string) string {
	if workspace != nil && workspace.Remote {
		return path.Join(elem...)
	}
	return filepath.Join(elem...)
}

func workspaceReadFile(ctx context.Context, workspace *aitypes.WorkspaceContext, name string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	file, err := workspace.Filesystem.OpenFile(name, os.O_RDONLY)
	if err != nil {
		return nil, err
	}
	data, readErr := io.ReadAll(file)
	closeErr := file.Close()
	return data, errors.Join(ctx.Err(), readErr, closeErr)
}

func workspaceWriteFile(workspace *aitypes.WorkspaceContext, name string, data []byte) error {
	if err := workspace.Filesystem.MkdirAll(workspaceDirName(workspace, name)); err != nil {
		return err
	}
	file, err := workspace.Filesystem.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_TRUNC)
	if err != nil {
		return err
	}
	n, writeErr := file.Write(data)
	if writeErr == nil && n != len(data) {
		writeErr = io.ErrShortWrite
	}
	closeErr := file.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		return fmt.Errorf("write %q (file may be incomplete): %w", name, err)
	}
	return nil
}

// resolveWorkspacePath resolves name to an absolute path, rejecting anything
// outside the project root.
func resolveWorkspacePath(agt aitypes.Agent, name string) (string, error) {
	resolved, _, err := resolveWorkspacePathContext(context.Background(), agt, name)
	return resolved, err
}

// resolveAnyPath resolves name to an absolute path without the project-root
// restriction, for read-only tools that need to browse outside the workspace
// (e.g. the images this agent itself generates under ~/Documents/<app>/.images).
func resolveAnyPath(agt aitypes.Agent, name string) (string, error) {
	if provider, ok := agt.(aitypes.WorkspaceProvider); ok {
		workspace, err := provider.WorkspaceContext(context.Background())
		if err != nil {
			return "", err
		}
		if workspace == nil {
			return "", fmt.Errorf("workspace is unavailable")
		}
		if workspace.Remote {
			return resolveCapturedWorkspacePath(workspace, name)
		}
		return resolveLocalPath(workspace.ProjectRoot, name, false)
	}
	return resolvePath(agt, name, false)
}

func resolvePath(agt aitypes.Agent, name string, restrictToRoot bool) (string, error) {
	return resolveLocalPath(agt.ProjectRoot(), name, restrictToRoot)
}

func resolveLocalPath(pwd, name string, restrictToRoot bool) (string, error) {
	pwd = strings.TrimSpace(pwd)
	name = strings.TrimSpace(name)
	if name == "" {
		return "", fmt.Errorf("path cannot be empty")
	}
	if !filepath.IsAbs(name) && pwd == "" {
		return "", fmt.Errorf("project root is unavailable for the active terminal pane")
	}

	root := ""
	var err error
	if pwd != "" {
		root, err = filepath.Abs(filepath.Clean(pwd))
		if err != nil {
			return "", err
		}
	}
	var resolvedRoot string
	if restrictToRoot {
		if root == "" {
			return "", fmt.Errorf("project root is unavailable for the active terminal pane")
		}
		resolvedRoot, err = filepath.EvalSymlinks(root)
		if err != nil {
			return "", err
		}
	}

	path := name
	if !filepath.IsAbs(path) {
		if root == "" {
			return "", fmt.Errorf("project root is unavailable for relative path %q", name)
		}
		path = filepath.Join(root, path)
	}
	path, err = filepath.Abs(filepath.Clean(path))
	if err != nil {
		return "", err
	}

	resolvedPath, err := resolveExistingPrefix(path)
	if err != nil {
		return "", err
	}

	if !restrictToRoot {
		return path, nil
	}

	relative, err := filepath.Rel(resolvedRoot, resolvedPath)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path %q is outside the project root", name)
	}

	return path, nil
}

func resolveExistingPrefix(path string) (string, error) {
	current := path
	var missing []string
	for {
		resolved, err := filepath.EvalSymlinks(current)
		if err == nil {
			for index := len(missing) - 1; index >= 0; index-- {
				resolved = filepath.Join(resolved, missing[index])
			}
			return resolved, nil
		}
		if !os.IsNotExist(err) {
			return "", err
		}
		parent := filepath.Dir(current)
		if parent == current {
			return "", err
		}
		missing = append(missing, filepath.Base(current))
		current = parent
	}
}
