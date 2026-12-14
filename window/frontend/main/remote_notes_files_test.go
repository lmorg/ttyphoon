package mainwindow

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lmorg/ttyphoon/config"
	"github.com/lmorg/ttyphoon/utils/filesystem"
	"github.com/lmorg/ttyphoon/utils/notes"
)

type testRemoteDirEntry string

func (e testRemoteDirEntry) Name() string             { return string(e) }
func (testRemoteDirEntry) IsDir() bool                { return false }
func (testRemoteDirEntry) Type() fs.FileMode          { return 0 }
func (testRemoteDirEntry) Info() (fs.FileInfo, error) { return nil, errors.New("not used") }

type testRemoteDirectory struct {
	filesystem.Filesystem
	entries []fs.DirEntry
}

func (d testRemoteDirectory) ReadDir(string) ([]fs.DirEntry, error) { return d.entries, nil }

func TestRemoteNotesScanProjectEnforcesEntryLimit(t *testing.T) {
	entries := make([]fs.DirEntry, notes.MAX_FILES)
	for i := range entries {
		entries[i] = testRemoteDirEntry(fmt.Sprintf("file-%05d", i))
	}
	r := &remoteNotesFiles{filesystem: testRemoteDirectory{entries: entries}}
	result := r.scanProject(context.Background(), "/project")
	if result.Err != nil || !result.Truncated || result.Entries != notes.MAX_FILES || len(result.Files) != notes.MAX_FILES-1 {
		t.Fatalf("scan limit = %d files, %d entries, truncated=%t, err=%v",
			len(result.Files), result.Entries, result.Truncated, result.Err)
	}
	r.filesystem = testRemoteDirectory{entries: []fs.DirEntry{testRemoteDirEntry("../escape")}}
	if result := r.scanProject(context.Background(), "/project"); result.Err == nil {
		t.Fatal("accepted invalid remote directory entry")
	}
}

type mappedRemoteNotesFS struct {
	filesystem.Filesystem
	root string
}

type slowRemoteDirectory struct {
	filesystem.Filesystem
	started chan struct{}
	release chan struct{}
}

func (f slowRemoteDirectory) ReadDir(name string) ([]fs.DirEntry, error) {
	if name == "/project/slow" {
		close(f.started)
		<-f.release
	}
	return f.Filesystem.ReadDir(name)
}

func TestRemoteNotesIndexPublishesSiblingBeforeSlowDirectory(t *testing.T) {
	local := t.TempDir()
	mapped := mappedRemoteNotesFS{filesystem.Local(), local}
	for _, directory := range []string{"/project/slow", "/project/fast", "/project/empty"} {
		if err := mapped.MkdirAll(directory); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(mapped.mapPath("/project/fast/file.md"), []byte("text"), 0600); err != nil {
		t.Fatal(err)
	}
	slow := slowRemoteDirectory{Filesystem: mapped, started: make(chan struct{}), release: make(chan struct{})}
	remote := &remoteNotesFiles{filesystem: slow}
	events := make(chan notes.FileIndexEvent, 32)
	index := notes.NewFileIndex(context.Background(), 4, 1, remote.scanProject, func(event notes.FileIndexEvent) {
		events <- event
	})
	defer func() {
		select {
		case <-slow.release:
		default:
			close(slow.release)
		}
		index.Close()
	}()
	index.Activate([]string{"/project"})
	select {
	case <-slow.started:
	case <-time.After(3 * time.Second):
		t.Fatal("remote directory read did not start")
	}
	loaded := false
	deadline := time.After(3 * time.Second)
	for !loaded {
		select {
		case event := <-events:
			if event.Progress != nil {
				for _, listing := range event.Progress.Listings {
					loaded = loaded || listing.Path == "fast" && listing.State == "loaded" && len(listing.Files) == 1
				}
			}
		case <-deadline:
			t.Fatal("slow remote directory prevented sibling publication")
		}
	}
	snapshot := index.Snapshots([]string{"/project"})[0]
	if snapshot.Progress == nil || snapshot.Version != 0 || len(snapshot.Files) != 0 {
		t.Fatalf("remote preview replaced complete cache: %+v", snapshot)
	}
	close(slow.release)
	for {
		select {
		case event := <-events:
			if event.State == "ready" {
				if len(event.Directories) != 3 || event.Progress != nil {
					t.Fatalf("remote completion lost empty directories: %+v", event)
				}
				return
			}
		case <-deadline:
			t.Fatal("remote scan did not finalize")
		}
	}
}

func TestRemoteNotesScanProjectRespectsExclusionsAndCancellation(t *testing.T) {
	root := t.TempDir()
	for name, contents := range map[string]string{
		"project/a.md": "a", "project/nested/b.md": "b",
		"project/.git/config": "excluded", "project/.DS_Store": "ignored",
	} {
		full := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	excluded := config.Config.Notes.ExcludeDirectories
	config.Config.Notes.ExcludeDirectories = map[string]bool{".git": true}
	t.Cleanup(func() { config.Config.Notes.ExcludeDirectories = excluded })
	r := &remoteNotesFiles{filesystem: mappedRemoteNotesFS{filesystem.Local(), root}}
	result := r.scanProject(context.Background(), "/project")
	if result.Err != nil || len(result.Files) != 2 || result.Files[0] != "a.md" || result.Files[1] != "nested/b.md" {
		t.Fatalf("remote scan = %+v", result)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if result := r.scanProject(ctx, "/project"); !errors.Is(result.Err, context.Canceled) {
		t.Fatalf("cancelled scan = %+v", result)
	}
	if result := r.scanProject(context.Background(), "/missing"); result.Err == nil {
		t.Fatal("missing remote root did not report an error")
	}
}

func (f mappedRemoteNotesFS) mapPath(name string) string {
	return filepath.Join(f.root, strings.TrimPrefix(name, "/"))
}

func (f mappedRemoteNotesFS) OpenFile(name string, flag int) (filesystem.File, error) {
	return f.Filesystem.OpenFile(f.mapPath(name), flag)
}

func (f mappedRemoteNotesFS) MkdirAll(name string) error {
	return f.Filesystem.MkdirAll(f.mapPath(name))
}

func (f mappedRemoteNotesFS) ReadDir(name string) ([]fs.DirEntry, error) {
	return f.Filesystem.ReadDir(f.mapPath(name))
}

func (f mappedRemoteNotesFS) Stat(name string) (fs.FileInfo, error) {
	return f.Filesystem.Stat(f.mapPath(name))
}

func (f mappedRemoteNotesFS) Lstat(name string) (fs.FileInfo, error) {
	return f.Filesystem.Lstat(f.mapPath(name))
}

func (f mappedRemoteNotesFS) Readlink(name string) (string, error) {
	return f.Filesystem.Readlink(f.mapPath(name))
}

func (f mappedRemoteNotesFS) Rename(oldName, newName string) error {
	return f.Filesystem.Rename(f.mapPath(oldName), f.mapPath(newName))
}

func (f mappedRemoteNotesFS) Remove(name string) error {
	return f.Filesystem.Remove(f.mapPath(name))
}

func TestRemoteNotesFilesKeepLocationsSeparate(t *testing.T) {
	first := &remoteNotesFiles{filesystem: mappedRemoteNotesFS{filesystem.Local(), t.TempDir()}}
	second := &remoteNotesFiles{filesystem: mappedRemoteNotesFS{filesystem.Local(), t.TempDir()}}
	name := "/project/nested/note"
	for _, test := range []struct {
		location *remoteNotesFiles
		data     []byte
	}{
		{first, []byte{0, 1, 255}},
		{second, []byte("other host")},
	} {
		if err := test.location.write(name, test.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := first.mkdir("/project/empty"); err != nil {
		t.Fatal(err)
	}
	entries, err := first.list("/project")
	if err != nil || len(entries) != 2 || entries[0].Name() != "empty" || entries[1].Name() != "nested" {
		t.Fatalf("list first location: %v, %v", entries, err)
	}
	data, err := first.read(name, 3)
	if err != nil || !bytes.Equal(data, []byte{0, 1, 255}) {
		t.Fatalf("read first location: %v, %v", data, err)
	}
	if _, err := first.read(name, 2); err == nil {
		t.Fatal("read exceeded size limit")
	}
	if err := first.rename(name, "/project/nested/moved", second); err == nil {
		t.Fatal("accepted a cross-location rename")
	}
	if err := first.rename(name, "/project/nested/moved", first); err != nil {
		t.Fatal(err)
	}
	if err := first.remove("/project/nested/moved"); err != nil {
		t.Fatal(err)
	}
	data, err = second.read(name, 100)
	if err != nil || string(data) != "other host" {
		t.Fatalf("second location changed: %q, %v", data, err)
	}
}

func TestRemoteNotesFilesRejectInvalidPathsAndUnavailableFilesystem(t *testing.T) {
	r := &remoteNotesFiles{}
	if _, err := openRemoteNotesFiles(context.Background(), nil); err == nil {
		t.Fatal("opened a remote filesystem without a session")
	}
	for _, name := range []string{"", "relative", "/bad\x00name"} {
		if err := r.write(name, nil); err == nil {
			t.Fatalf("accepted path %q", name)
		}
	}
	local := filepath.Join(t.TempDir(), "local")
	if err := os.WriteFile(local, []byte("local contents"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.read(local, 100); err == nil {
		t.Fatal("read succeeded without a remote filesystem")
	}
	if err := r.write(local, []byte("overwrite")); err == nil {
		t.Fatal("write succeeded without a remote filesystem")
	}
	data, err := os.ReadFile(local)
	if err != nil || string(data) != "local contents" {
		t.Fatalf("local file changed: %q, %v", data, err)
	}
}

type failingRemoteNotesFS struct {
	filesystem.Filesystem
	file filesystem.File
}

func (f failingRemoteNotesFS) MkdirAll(string) error { return nil }
func (f failingRemoteNotesFS) OpenFile(string, int) (filesystem.File, error) {
	return f.file, nil
}

type shortRemoteNotesFile struct {
	filesystem.File
}

func (shortRemoteNotesFile) Write([]byte) (int, error) { return 0, nil }
func (shortRemoteNotesFile) Close() error              { return nil }

var errRemoteClose = errors.New("remote close failed")

type closeFailureRemoteNotesFile struct {
	filesystem.File
}

func (closeFailureRemoteNotesFile) Write(p []byte) (int, error) { return len(p), nil }
func (closeFailureRemoteNotesFile) Close() error                { return errRemoteClose }

func TestRemoteNotesWriteSurfacesPartialWrites(t *testing.T) {
	r := &remoteNotesFiles{filesystem: failingRemoteNotesFS{file: shortRemoteNotesFile{}}}
	err := r.write("/project/file", []byte("data"))
	if !errors.Is(err, io.ErrShortWrite) || !strings.Contains(err.Error(), "may be incomplete") {
		t.Fatalf("short write error = %v", err)
	}
	r.filesystem = failingRemoteNotesFS{file: closeFailureRemoteNotesFile{}}
	err = r.write("/project/file", []byte("data"))
	if !errors.Is(err, errRemoteClose) || !strings.Contains(err.Error(), "may be incomplete") {
		t.Fatalf("close error = %v", err)
	}
}
