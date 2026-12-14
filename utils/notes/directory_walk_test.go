package notes

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/adrg/xdg"
	"github.com/lmorg/ttyphoon/app"
	"github.com/lmorg/ttyphoon/config"
	"github.com/lmorg/ttyphoon/utils/filesystem"
)

type readDirectoryFunc func(string) ([]fs.DirEntry, error)

func (read readDirectoryFunc) ReadDir(path string) ([]fs.DirEntry, error) { return read(path) }

func configureDirectoryWalk(t *testing.T) {
	t.Helper()
	previous := xdg.ConfigDirs
	xdg.ConfigDirs = []string{t.TempDir()}
	t.Cleanup(func() {
		xdg.ConfigDirs = previous
		if err := config.LoadConfig(); err != nil {
			t.Errorf("restore config: %v", err)
		}
	})
	dir := filepath.Join(xdg.ConfigDirs[0], app.DirName)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "walk.yaml"), []byte(
		"Notes:\n  FileIndex:\n    ScanConcurrency: 2\n    ProgressInterval: 1ms\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := config.LoadConfig(); err != nil {
		t.Fatal(err)
	}
}

func makeWalkTree(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, name := range []string{"a", "b", "c", "d", ".git"} {
		dir := filepath.Join(root, name)
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if name != "c" {
			if err := os.WriteFile(filepath.Join(dir, "file.md"), []byte("text"), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	return root
}

func TestDirectoryWalkerGlobalBudgetAndFiltering(t *testing.T) {
	configureDirectoryWalk(t)
	root := makeWalkTree(t)
	if err := os.Symlink(root, filepath.Join(root, "loop")); err != nil {
		t.Fatal(err)
	}
	entered, release := make(chan struct{}, 20), make(chan struct{})
	var active, maximum atomic.Int32
	reader := readDirectoryFunc(func(path string) ([]fs.DirEntry, error) {
		count := active.Add(1)
		defer active.Add(-1)
		for current := maximum.Load(); count > current && !maximum.CompareAndSwap(current, count); current = maximum.Load() {
		}
		if path != root {
			entered <- struct{}{}
			<-release
		}
		return os.ReadDir(path)
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	results := make(chan RootScanResult, 2)
	for range 2 {
		go func() { results <- ScanDirectoryTree(ctx, reader, root, filepath.Join) }()
	}
	for range 2 {
		select {
		case <-entered:
		case <-time.After(3 * time.Second):
			close(release)
			t.Fatal("parallel directory reads did not start")
		}
	}
	select {
	case <-entered:
		close(release)
		t.Fatal("simultaneous scans exceeded the global read budget")
	case <-time.After(30 * time.Millisecond):
	}
	close(release)
	for range 2 {
		result := <-results
		if result.Err != nil || len(result.Directories) != 4 ||
			!slices.Contains(result.Files, "loop") || slices.Contains(result.Files, filepath.Join(".git", "file.md")) {
			t.Fatalf("shared walk lost empty directories, followed symlinks or ignored filters: %+v", result)
		}
	}
	if maximum.Load() != 2 {
		t.Fatalf("maximum active ReadDir calls = %d", maximum.Load())
	}
}

func TestFileIndexProgressPriorityAndCancellation(t *testing.T) {
	configureDirectoryWalk(t)
	root := makeWalkTree(t)
	releaseA, releaseB := make(chan struct{}), make(chan struct{})
	entered := make(chan string, 8)
	reader := readDirectoryFunc(func(path string) ([]fs.DirEntry, error) {
		name := filepath.Base(path)
		if path != root {
			entered <- name
			switch name {
			case "a":
				<-releaseA
			case "b":
				<-releaseB
			}
		}
		return os.ReadDir(path)
	})
	events := make(chan FileIndexEvent, 64)
	index := NewFileIndex(context.Background(), 4, 1, func(ctx context.Context, root string) RootScanResult {
		return ScanDirectoryTree(ctx, reader, root, filepath.Join)
	}, func(event FileIndexEvent) { events <- event })
	defer func() {
		select {
		case <-releaseA:
		default:
			close(releaseA)
		}
		select {
		case <-releaseB:
		default:
			close(releaseB)
		}
		index.Close()
	}()
	index.Activate([]string{root})
	for range 2 {
		select {
		case <-entered:
		case <-time.After(3 * time.Second):
			close(releaseA)
			close(releaseB)
			t.Fatal("siblings did not run concurrently")
		}
	}
	if err := index.PrioritizeDirectory(root, "d"); err != nil {
		t.Fatal(err)
	}
	close(releaseB)
	if next := <-entered; next != "d" {
		close(releaseA)
		t.Fatalf("expanded directory was not prioritized: %s", next)
	}
	for {
		event := nextIndexEvent(t, events)
		found := false
		if event.Progress != nil {
			for _, listing := range event.Progress.Listings {
				found = found || listing.Path == "d" && listing.State == "loaded"
			}
		}
		if found {
			break
		}
	}
	snapshot := index.Snapshots([]string{root})[0]
	if snapshot.Version != 0 || len(snapshot.Files) != 0 || snapshot.Progress == nil {
		close(releaseA)
		t.Fatalf("preview replaced the complete cache: %+v", snapshot)
	}
	index.Activate(nil)
	// A completion after deactivation must not leak into a later generation.
	close(releaseA)
	for {
		event := nextIndexEvent(t, events)
		if event.State == "ready" {
			if event.Progress != nil || event.Version != 0 {
				t.Fatalf("cancelled scan published progress: %+v", event)
			}
			break
		}
	}
	snapshot = index.Snapshots([]string{root})[0]
	if snapshot.Progress != nil || len(snapshot.Files) != 0 {
		t.Fatalf("cancelled preview persisted: %+v", snapshot)
	}
}

func TestDirectoryWalkerErrorDoesNotStarveSiblings(t *testing.T) {
	configureDirectoryWalk(t)
	root := makeWalkTree(t)
	visited := map[string]bool{}
	ctx := context.WithValue(context.Background(), scanObserverKey{}, scanObserver{report: func(listing DirectoryListing) {
		if listing.State == "loaded" {
			visited[listing.Path] = true
		}
	}})
	result := ScanDirectoryTree(ctx, readDirectoryFunc(func(path string) ([]fs.DirEntry, error) {
		if filepath.Base(path) == "a" {
			return nil, fs.ErrPermission
		}
		return os.ReadDir(path)
	}), root, filepath.Join)
	if result.Err == nil || !visited["d"] || len(result.Directories) != 4 {
		t.Fatalf("directory error suppressed sibling progress: %+v, visited=%v", result, visited)
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if got := ScanDirectoryTree(cancelled, filesystem.Local(), root, filepath.Join); !errors.Is(got.Err, context.Canceled) {
		t.Fatalf("cancelled scan = %+v", got)
	}
}

func TestFileIndexDirectoryFailureKeepsCompleteCacheAndErrorPreview(t *testing.T) {
	configureDirectoryWalk(t)
	root := makeWalkTree(t)
	var fail atomic.Bool
	reader := readDirectoryFunc(func(path string) ([]fs.DirEntry, error) {
		if fail.Load() && filepath.Base(path) == "a" {
			return nil, fs.ErrPermission
		}
		return os.ReadDir(path)
	})
	events := make(chan FileIndexEvent, 64)
	index := NewFileIndex(context.Background(), 4, 1, func(ctx context.Context, root string) RootScanResult {
		return ScanDirectoryTree(ctx, reader, root, filepath.Join)
	}, func(event FileIndexEvent) { events <- event })
	defer index.Close()
	index.Activate([]string{root})
	for event := nextIndexEvent(t, events); event.State != "ready"; event = nextIndexEvent(t, events) {
	}
	before := index.Snapshots([]string{root})[0]
	fail.Store(true)
	index.Refresh([]string{root})
	for event := nextIndexEvent(t, events); event.State != "error"; event = nextIndexEvent(t, events) {
	}
	after := index.Snapshots([]string{root})[0]
	if !slices.Equal(before.Files, after.Files) || after.Version != before.Version || after.Progress == nil || !after.Progress.Full {
		t.Fatalf("failed refresh replaced the complete cache or lost its error preview: %+v", after)
	}
	foundError, foundSibling := false, false
	for _, listing := range after.Progress.Listings {
		foundError = foundError || listing.Path == "a" && listing.State == "error"
		foundSibling = foundSibling || listing.Path == "d" && listing.State == "loaded"
	}
	if !foundError || !foundSibling {
		t.Fatalf("failed refresh lost directory results: %+v", after.Progress)
	}
}
