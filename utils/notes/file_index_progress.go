package notes

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/lmorg/ttyphoon/config"
)

func (index *FileIndex) clearProgressLocked(entry *rootIndexEntry) {
	if entry.progressTimer != nil {
		entry.progressTimer.Stop()
		entry.progressTimer = nil
	}
	entry.progress, entry.progressDelta, entry.snapshot.Progress = nil, nil, nil
	entry.progressSequence = 0
	entry.priority = nil
}

func progressListings(listings map[string]DirectoryListing) []DirectoryListing {
	result := make([]DirectoryListing, 0, len(listings))
	for _, listing := range listings {
		listing.Files = slices.Clone(listing.Files)
		listing.Directories = slices.Clone(listing.Directories)
		result = append(result, listing)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Path < result[j].Path })
	return result
}

func (index *FileIndex) progressLocked(entry *rootIndexEntry) *FileIndexProgress {
	if len(entry.progress) == 0 {
		return nil
	}
	return &FileIndexProgress{
		Generation: entry.generation, Sequence: entry.progressSequence, Full: true,
		Listings: progressListings(entry.progress),
	}
}

func (index *FileIndex) recordProgress(job rootScanJob, listing DirectoryListing) {
	index.mu.Lock()
	defer index.mu.Unlock()
	entry := job.entry
	if index.closed || job.ctx.Err() != nil || entry.generation != job.generation || index.entries[job.root] != entry {
		return
	}
	if entry.progress == nil {
		entry.progress, entry.progressDelta = map[string]DirectoryListing{}, map[string]DirectoryListing{}
	}
	entry.progress[listing.Path], entry.progressDelta[listing.Path] = listing, listing
	if listing.State == "loading" {
		delete(entry.priority, listing.Path)
	}
	if entry.progressTimer == nil {
		entry.progressTimer = time.AfterFunc(config.FileIndexSettings().ProgressInterval, func() {
			index.publishProgress(job)
		})
	}
}

func (index *FileIndex) publishProgress(job rootScanJob) {
	index.mu.Lock()
	entry := job.entry
	if index.closed || job.ctx.Err() != nil || entry.generation != job.generation || entry.cancel == nil {
		index.mu.Unlock()
		return
	}
	entry.progressTimer = nil
	index.revision++
	entry.snapshot.Revision = index.revision
	event := indexEvent(entry.snapshot, entry.snapshot.Version, entry.snapshot.Files)
	entry.progressSequence++
	event.Progress = &FileIndexProgress{
		Generation: job.generation, Sequence: entry.progressSequence,
		Listings: progressListings(entry.progressDelta),
	}
	entry.progressDelta = map[string]DirectoryListing{}
	index.mu.Unlock()
	if index.onChange != nil {
		index.onChange(event)
	}
}

// PrioritizeDirectory changes scheduling only; it never starts a second scan.
func (index *FileIndex) PrioritizeDirectory(root, relative string) error {
	if relative == "" || strings.HasPrefix(relative, "/") || strings.ContainsRune(relative, 0) {
		return fmt.Errorf("invalid index directory %q", relative)
	}
	for _, part := range strings.FieldsFunc(relative, func(c rune) bool { return c == '/' || c == '\\' }) {
		if part == "." || part == ".." {
			return fmt.Errorf("invalid index directory %q", relative)
		}
	}
	index.mu.Lock()
	defer index.mu.Unlock()
	entry := index.entries[index.normalizeRoot(root)]
	if index.closed || entry == nil {
		return fmt.Errorf("file index is unavailable")
	}
	if entry.cancel == nil {
		return nil
	}
	known := false
	for _, listing := range entry.progress {
		for _, path := range listing.Directories {
			known = known || path == relative
		}
	}
	if !known {
		return fmt.Errorf("index directory %q has not been discovered", relative)
	}
	if entry.priority == nil {
		entry.priority = map[string]bool{}
	}
	entry.priority[relative] = true
	return nil
}
