package notes

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"strings"
	"testing"
	"time"
)

type remoteProjectInfo struct{ directory bool }

func (i remoteProjectInfo) Name() string       { return "marker" }
func (i remoteProjectInfo) Size() int64        { return 0 }
func (i remoteProjectInfo) ModTime() time.Time { return time.Time{} }
func (i remoteProjectInfo) IsDir() bool        { return i.directory }
func (i remoteProjectInfo) Sys() any           { return nil }
func (i remoteProjectInfo) Mode() fs.FileMode {
	if i.directory {
		return fs.ModeDir
	}
	return 0
}

type remoteProjectTestFS struct {
	entries map[string]bool
	visited []string
	failure string
}

func (s *remoteProjectTestFS) Stat(name string) (fs.FileInfo, error) {
	s.visited = append(s.visited, name)
	if name == s.failure {
		return nil, os.ErrPermission
	}
	if directory, ok := s.entries[name]; ok {
		return remoteProjectInfo{directory}, nil
	}
	return nil, os.ErrNotExist
}

func TestRemoteProjectRoot(t *testing.T) {
	const home = "/home/user"
	cwd := path.Join(home, "project", "src")
	filesystem := &remoteProjectTestFS{entries: map[string]bool{
		"/home/user/project/.git": false,
	}}
	root, err := RemoteProjectRoot(context.Background(), filesystem, cwd, home)
	if err != nil || root != "/home/user/project" {
		t.Fatalf("git worktree root = %q, %v", root, err)
	}
	filesystem = &remoteProjectTestFS{entries: map[string]bool{
		"/home/user/project/src/project.ttyphoon": false,
		"/home/user/project/project.ttyphoon":     true,
	}}
	root, err = RemoteProjectRoot(context.Background(), filesystem, cwd, home)
	if err != nil || root != "/home/user/project" {
		t.Fatalf("configuration root = %q, %v", root, err)
	}
	filesystem = &remoteProjectTestFS{entries: map[string]bool{"/home/.git": true}}
	root, err = RemoteProjectRoot(context.Background(), filesystem, cwd, home)
	if err != nil || root != cwd {
		t.Fatalf("home boundary = %q, %v", root, err)
	}
	for _, name := range filesystem.visited {
		if strings.HasPrefix(name, "/home/.git") {
			t.Fatal("searched outside the remote home boundary")
		}
	}
}

func TestRemoteProjectRootReportsFailures(t *testing.T) {
	filesystem := &remoteProjectTestFS{failure: "/remote/project/.git"}
	if _, err := RemoteProjectRoot(context.Background(), filesystem, "/remote/project", ""); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("permission failure = %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := RemoteProjectRoot(ctx, filesystem, "/remote/project", ""); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled discovery = %v", err)
	}
	if _, err := RemoteProjectRoot(context.Background(), filesystem, "relative", ""); err == nil {
		t.Fatal("accepted a relative remote working directory")
	}
}
