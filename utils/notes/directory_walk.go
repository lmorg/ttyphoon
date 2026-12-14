package notes

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"sort"
	"strings"
	"sync"

	"github.com/lmorg/ttyphoon/config"
)

type DirectoryReader interface {
	ReadDir(string) ([]fs.DirEntry, error)
}

type IndexDirectory struct {
	Path  string `json:"path"`
	State string `json:"state"`
	Error string `json:"error,omitempty"`
}

type DirectoryListing struct {
	Path        string   `json:"path"`
	State       string   `json:"state"`
	Files       []string `json:"files,omitempty"`
	Directories []string `json:"directories,omitempty"`
	Error       string   `json:"error,omitempty"`
}

type scanObserver struct {
	report   func(DirectoryListing)
	priority func() map[string]bool
}

type scanObserverKey struct{}

var directoryReadBudget = struct {
	sync.Mutex
	active  int
	changed chan struct{}
}{changed: make(chan struct{})}

func acquireDirectoryRead(ctx context.Context) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		directoryReadBudget.Lock()
		if directoryReadBudget.active < config.FileIndexSettings().ScanConcurrency {
			directoryReadBudget.active++
			directoryReadBudget.Unlock()
			return nil
		}
		changed := directoryReadBudget.changed
		directoryReadBudget.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		}
	}
}

func releaseDirectoryRead() {
	directoryReadBudget.Lock()
	directoryReadBudget.active--
	close(directoryReadBudget.changed)
	directoryReadBudget.changed = make(chan struct{})
	directoryReadBudget.Unlock()
}

// ScanDirectoryTree reads immediate directories concurrently. join preserves
// the filesystem's path semantics; symlink entries are not queued for recursion.
func ScanDirectoryTree(ctx context.Context, reader DirectoryReader, root string, join func(...string) string) RootScanResult {
	if err := ctx.Err(); err != nil {
		return RootScanResult{Err: err}
	}
	excluded := maps.Clone(config.Config.Notes.ExcludeDirectories)
	observer, _ := ctx.Value(scanObserverKey{}).(scanObserver)
	report := func(listing DirectoryListing) {
		if observer.report != nil && ctx.Err() == nil {
			observer.report(listing)
		}
	}
	type directory struct{ absolute, relative string }
	type outcome struct {
		directory
		entries []fs.DirEntry
		err     error
	}
	workers := min(config.FileIndexSettings().ScanConcurrency, MAX_FILES)
	jobs := make(chan directory)
	completed := make(chan outcome, workers)
	var wg sync.WaitGroup
	defer func() {
		close(jobs)
		wg.Wait()
	}()
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for dir := range jobs {
				result := outcome{directory: dir}
				result.err = acquireDirectoryRead(ctx)
				if result.err == nil {
					if err := ctx.Err(); err != nil {
						result.err = err
					} else {
						result.entries, result.err = reader.ReadDir(dir.absolute)
					}
					releaseDirectoryRead()
				}
				completed <- result
			}
		}()
	}
	queue := []directory{{absolute: root}}
	states := map[string]IndexDirectory{"": {State: "pending"}}
	result := RootScanResult{Files: []string{}, Entries: 1}
	running := 0
	for len(queue) > 0 || running > 0 {
		if err := ctx.Err(); err != nil {
			return RootScanResult{Err: err}
		}
		var send chan directory
		var next directory
		if len(queue) > 0 && running < workers {
			if observer.priority != nil {
				priorities := observer.priority()
				if len(priorities) > 0 {
					for i, candidate := range queue {
						if priorities[candidate.relative] {
							copy(queue[1:i+1], queue[:i])
							queue[0] = candidate
							break
						}
					}
				}
			}
			send, next = jobs, queue[0]
		}
		select {
		case <-ctx.Done():
			return RootScanResult{Err: ctx.Err()}
		case send <- next:
			queue = queue[1:]
			running++
			states[next.relative] = IndexDirectory{Path: next.relative, State: "loading"}
			report(DirectoryListing{Path: next.relative, State: "loading"})
		case done := <-completed:
			running--
			if result.Truncated {
				states[done.relative] = IndexDirectory{Path: done.relative, State: "pending"}
				continue
			}
			listing := DirectoryListing{Path: done.relative, State: "loaded"}
			if done.err != nil {
				err := fmt.Errorf("read directory %q: %w", done.absolute, done.err)
				listing.State, listing.Error = "error", err.Error()
				result.Err = errors.Join(result.Err, err)
			} else {
				for _, entry := range done.entries {
					if err := ctx.Err(); err != nil {
						return RootScanResult{Err: err}
					}
					name := entry.Name()
					if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\x00") {
						listing.State, listing.Error = "error", fmt.Sprintf("invalid directory entry %q in %q", name, done.absolute)
						result.Err = errors.Join(result.Err, errors.New(listing.Error))
						break
					}
					if result.Entries >= MAX_FILES {
						result.Truncated = true
						queue = nil
						break
					}
					result.Entries++
					relative := join(done.relative, name)
					if entry.IsDir() && entry.Type()&fs.ModeSymlink == 0 {
						if !excluded[name] {
							listing.Directories = append(listing.Directories, relative)
							states[relative] = IndexDirectory{Path: relative, State: "pending"}
							queue = append(queue, directory{join(done.absolute, name), relative})
						}
					} else if !IsSystemFileName(name) {
						listing.Files = append(listing.Files, relative)
						result.Files = append(result.Files, relative)
					}
				}
			}
			states[done.relative] = IndexDirectory{Path: done.relative, State: listing.State, Error: listing.Error}
			report(listing)
			if result.Truncated {
				queue = nil
			}
		}
	}
	for _, state := range states {
		if state.Path != "" {
			result.Directories = append(result.Directories, state)
		}
	}
	sort.Strings(result.Files)
	sort.Slice(result.Directories, func(i, j int) bool { return result.Directories[i].Path < result.Directories[j].Path })
	return result
}
