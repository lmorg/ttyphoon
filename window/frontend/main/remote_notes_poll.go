package mainwindow

import (
	"context"
	"errors"
	"io/fs"
	"sort"
	"time"

	"github.com/lmorg/ttyphoon/config"
	runtime "github.com/lmorg/ttyphoon/utils/wailsruntime"
)

type remoteNotesPollState struct {
	digest    [32]byte
	deleted   bool
	seen      bool
	nextRetry time.Time
}

type RemoteNotesStateT struct {
	Location string `json:"location"`
	State    string `json:"state"`
	Error    string `json:"error,omitempty"`
}

func (a *WApp) emitRemoteNotesFileChanged(change NotesFileChangedT) {
	if a.ctx != nil {
		runtime.EventsEmit(a.ctx, "notesFileChanged", change)
	}
}

func (a *WApp) emitRemoteNotesState(location, state, errorText string) {
	if a.ctx != nil {
		runtime.EventsEmit(a.ctx, "remoteNotesStateChanged", RemoteNotesStateT{
			Location: location, State: state, Error: errorText,
		})
	}
}

func (a *WApp) startRemoteNotesPolling() {
	if a.remoteNotesPollCancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	if a.ctx != nil {
		ctx, cancel = context.WithCancel(a.ctx)
	}
	a.remoteNotesPollCancel = cancel
	go func() {
		interval := config.RemoteSettings().Notes.PollInterval
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				a.pollRemoteNotesOnce(ctx)
				if next := config.RemoteSettings().Notes.PollInterval; next != interval {
					interval = next
					ticker.Reset(interval)
				}
			}
		}
	}()
}

func (a *WApp) stopRemoteNotesPolling() {
	if a.remoteNotesPollCancel != nil {
		a.remoteNotesPollCancel()
		a.remoteNotesPollCancel = nil
	}
}

func remoteNotesStatBounded(ctx context.Context, files *remoteNotesFiles, name string) (fs.FileInfo, error) {
	settings := config.RemoteSettings().Notes
	result := make(chan struct {
		info fs.FileInfo
		err  error
	}, 1)
	go func() {
		info, err := files.stat(name)
		result <- struct {
			info fs.FileInfo
			err  error
		}{info: info, err: err}
	}()
	select {
	case outcome := <-result:
		return outcome.info, outcome.err
	case <-ctx.Done():
		_ = files.close()
		select {
		case outcome := <-result:
			if outcome.err != nil {
				return nil, outcome.err
			}
		case <-time.After(settings.CleanupTimeout):
		}
		return nil, ctx.Err()
	}
}

func remoteNotesReadBounded(ctx context.Context, files *remoteNotesFiles, name string) ([]byte, error) {
	settings := config.RemoteSettings().Notes
	result := make(chan struct {
		data []byte
		err  error
	}, 1)
	go func() {
		data, err := files.read(name, settings.MaxPollFileSizeMB*1024*1024)
		result <- struct {
			data []byte
			err  error
		}{data: data, err: err}
	}()
	select {
	case outcome := <-result:
		return outcome.data, outcome.err
	case <-ctx.Done():
		_ = files.close()
		select {
		case outcome := <-result:
			if outcome.err != nil {
				return nil, outcome.err
			}
		case <-time.After(settings.CleanupTimeout):
		}
		return nil, ctx.Err()
	}
}

func (a *WApp) pollRemoteNotesOnce(ctx context.Context) []NotesFileChangedT {
	if ctx == nil {
		return nil
	}
	settings := config.RemoteSettings().Notes

	a.notesWatchMu.Lock()
	rootsByLocation := make(map[string][]string)
	for location, roots := range a.remoteNotesPollRoots {
		rootsByLocation[location] = append([]string{}, roots...)
	}
	watches := make([]remoteNotesDocumentWatch, 0)
	seen := make(map[string]int)
	for _, locationWatches := range a.remoteNotesWatchKeys {
		for location, locationItems := range locationWatches {
			for _, watch := range locationItems {
				key := location + "\x00" + watch.Path
				if index, exists := seen[key]; exists {
					watches[index].Keys = append(watches[index].Keys, watch.Key)
					continue
				}
				seen[key] = len(watches)
				watches = append(watches, watch)
			}
		}
	}
	a.notesWatchMu.Unlock()
	sort.Slice(watches, func(i, j int) bool {
		return watches[i].Location+"\x00"+watches[i].Path < watches[j].Location+"\x00"+watches[j].Path
	})
	if len(watches) > settings.PollDocumentLimit {
		selected := make([]remoteNotesDocumentWatch, 0, settings.PollDocumentLimit)
		start := a.remoteNotesPollCursor % len(watches)
		for offset := 0; offset < settings.PollDocumentLimit; offset++ {
			selected = append(selected, watches[(start+offset)%len(watches)])
		}
		a.remoteNotesPollCursor = (start + settings.PollDocumentLimit) % len(watches)
		watches = selected
	} else {
		a.remoteNotesPollCursor = 0
	}

	for location, roots := range rootsByLocation {
		if len(roots) == 0 {
			continue
		}
		a.notesListMu.Lock()
		index := a.remoteNotesIndexes[location]
		a.notesListMu.Unlock()
		if index != nil {
			index.Refresh(roots)
		}
	}

	if a.remoteNotesPollState == nil {
		a.remoteNotesPollState = map[string]remoteNotesPollState{}
	}
	changes := make([]NotesFileChangedT, 0)
	for _, watch := range watches {
		location, ok := a.remoteNotesLocations.get(watch.Location)
		if !ok {
			a.emitRemoteNotesState(watch.Location, "offline", "remote Notes location is unavailable")
			continue
		}
		files := location.getFiles()
		if files == nil {
			a.emitRemoteNotesState(watch.Location, "offline", "remote Notes filesystem is unavailable")
			continue
		}
		stateKey := watch.Location + "\x00" + watch.Path
		if time.Now().Before(a.remoteNotesPollState[stateKey].nextRetry) {
			continue
		}
		pollCtx, cancel := context.WithTimeout(ctx, settings.PollTimeout)
		info, err := remoteNotesStatBounded(pollCtx, files, watch.Path)
		if errors.Is(err, fs.ErrNotExist) {
			cancel()
			stateKey := watch.Location + "\x00" + watch.Path
			previous := a.remoteNotesPollState[stateKey]
			a.remoteNotesPollState[stateKey] = remoteNotesPollState{deleted: true, seen: true}
			if previous.seen && previous.deleted {
				continue
			}
			keys := append([]string{}, watch.Keys...)
			if len(keys) == 0 {
				keys = []string{watch.Key}
			}
			change := NotesFileChangedT{Path: watch.Path, Keys: keys, Deleted: true}
			changes = append(changes, change)
			a.emitRemoteNotesFileChanged(change)
			continue
		}
		if err != nil {
			cancel()
			stateKey := watch.Location + "\x00" + watch.Path
			previous := a.remoteNotesPollState[stateKey]
			if time.Now().Before(previous.nextRetry) {
				continue
			}
			if reconnectErr := a.reconnectRemoteNotesLocation(ctx, location); reconnectErr != nil {
				previous.nextRetry = time.Now().Add(settings.RetryBackoff)
				a.remoteNotesPollState[stateKey] = previous
				a.emitRemoteNotesState(watch.Location, "offline", reconnectErr.Error())
			} else {
				previous.nextRetry = time.Time{}
				a.remoteNotesPollState[stateKey] = previous
				a.emitRemoteNotesState(watch.Location, "ready", "")
			}
			continue
		}
		data, err := remoteNotesReadBounded(pollCtx, files, watch.Path)
		cancel()
		if err != nil {
			stateKey := watch.Location + "\x00" + watch.Path
			previous := a.remoteNotesPollState[stateKey]
			if time.Now().Before(previous.nextRetry) {
				continue
			}
			if reconnectErr := a.reconnectRemoteNotesLocation(ctx, location); reconnectErr != nil {
				previous.nextRetry = time.Now().Add(settings.RetryBackoff)
				a.remoteNotesPollState[stateKey] = previous
				a.emitRemoteNotesState(watch.Location, "offline", reconnectErr.Error())
			} else {
				previous.nextRetry = time.Time{}
				a.remoteNotesPollState[stateKey] = previous
				a.emitRemoteNotesState(watch.Location, "ready", "")
			}
			continue
		}
		_ = info
		digest := remoteNotesFileDigest(data)
		previous := a.remoteNotesPollState[stateKey]
		a.remoteNotesPollState[stateKey] = remoteNotesPollState{digest: digest, seen: true}
		if !previous.seen {
			continue
		}
		if previous.deleted || previous.digest != digest {
			keys := append([]string{}, watch.Keys...)
			if len(keys) == 0 {
				keys = []string{watch.Key}
			}
			change := NotesFileChangedT{Path: watch.Path, Keys: keys}
			changes = append(changes, change)
			a.emitRemoteNotesFileChanged(change)
		}
	}
	return changes
}

func (a *WApp) reconnectRemoteNotesLocation(ctx context.Context, location *remoteNotesLocation) error {
	if location == nil {
		return errors.New("remote Notes location is unavailable")
	}
	location.reconnectMu.Lock()
	defer location.reconnectMu.Unlock()
	if ctx == nil {
		return errors.New("remote Notes reconnection requires a context")
	}
	oldFiles := location.files
	session := location.session
	if session != nil && !session.Finished() {
		reconnectCtx, cancel := context.WithTimeout(ctx, config.RemoteSettings().Notes.SFTPReconnectTimeout)
		defer cancel()
		files, err := openRemoteNotesFiles(reconnectCtx, session)
		if err == nil {
			location.files = files
			if oldFiles != nil {
				_ = oldFiles.close()
			}
			return nil
		}
	}
	if a.remoteManager == nil || a.remotePrompter == nil {
		return errors.New("SSH reconnection manager is unavailable")
	}
	if session == nil {
		return errors.New("remote Notes session is unavailable")
	}
	reconnectCtx, cancel := context.WithTimeout(ctx, config.RemoteSettings().Notes.SSHReconnectTimeout)
	defer cancel()
	session, err := a.remoteManager.Connect(reconnectCtx, session.Destination, location.environment, a.remotePrompter)
	if err != nil {
		return err
	}
	files, err := openRemoteNotesFiles(reconnectCtx, session)
	if err != nil {
		return err
	}
	location.session = session
	location.files = files
	if oldFiles != nil {
		_ = oldFiles.close()
	}
	return nil
}
