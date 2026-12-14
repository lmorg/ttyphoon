package mainwindow

import (
	"context"
	"log"

	"github.com/lmorg/ttyphoon/hotkeys"
	"github.com/lmorg/ttyphoon/utils/file/watcher"
	globalhotkeys "github.com/lmorg/ttyphoon/utils/global_hotkeys"
	runtime "github.com/lmorg/ttyphoon/utils/wailsruntime"
	"github.com/wailsapp/wails/v3/pkg/application"
)

func (a *WApp) ServiceStartup(ctx context.Context, _ application.ServiceOptions) error {
	a.ctx = runtime.WithRuntime(ctx, a.uiRuntime)
	a.startRemoteNotesPolling()

	// Set up log capture to emit events
	lw := &logWriter{ctx: a.ctx}
	log.SetOutput(lw)

	hotkeys.SetTerminalFocusFn(a.FocusTerminalPane)
	watcher.SetEventCallback(func(filename string) {
		if a.ctx == nil {
			return
		}
		a.notifyNotesFileChanged(filename, func(event NotesFileChangedT) {
			runtime.EventsEmit(a.ctx, "notesFileChanged", event)
		})
	})

	globalhotkeys.Register(func(key string) {
		switch key {
		case "F12":
			a.WindowShowHide()
		}
	})
	return nil
}

func Shutdown(a *WApp) {
	a.stopRemoteNotesPolling()
	if err := a.remoteNotesLocations.close(); err != nil {
		log.Printf("[warn] remote: close Notes SFTP channels: %v", err)
	}
	if a.remoteManager != nil {
		if err := a.remoteManager.Close(); err != nil {
			log.Printf("[warn] remote: close SSH connections: %v", err)
		}
	}
	a.stopGitStatusWatch()
	a.notesListMu.Lock()
	a.notesIndexClosed = true
	if a.notesListCancel != nil {
		a.notesListCancel()
	}
	index := a.notesFileIndex
	remoteIndexes := a.remoteNotesIndexes
	unsubscribe := a.notesIndexUnsubscribe
	a.notesListMu.Unlock()
	if unsubscribe != nil {
		unsubscribe()
	}
	if index != nil {
		index.Close()
	}
	for _, remoteIndex := range remoteIndexes {
		remoteIndex.Close()
	}
	watcher.Close()
}
