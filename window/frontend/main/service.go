package mainwindow

import (
	"context"
	"log"
	"sync"

	"github.com/adrg/xdg"
	"github.com/lmorg/ttyphoon/ai/agent"
	"github.com/lmorg/ttyphoon/ai/agent/aitypes"
	"github.com/lmorg/ttyphoon/types"
	"github.com/lmorg/ttyphoon/utils/lsp"
	"github.com/lmorg/ttyphoon/utils/notes"
	"github.com/lmorg/ttyphoon/utils/remote"
	"github.com/lmorg/ttyphoon/utils/syntaxcompletion"
	"github.com/lmorg/ttyphoon/window/elements/element_table/tablecore"
	"github.com/wailsapp/wails/v3/pkg/application"
)

// App struct
type WApp struct {
	ctx                   context.Context
	wailsApp              *application.App
	mainWindow            *application.WebviewWindow
	uiRuntime             types.DesktopRuntime
	mdBaseDir             string
	mdBaseDirs            map[notesWindowID]string
	mdBaseDirMu           sync.RWMutex
	projRoot              string
	groupName             string
	usrNotesDir           string
	homeDir               string
	globalNotes           string
	visible               bool
	visibleMu             sync.Mutex
	notesKills            map[string]notesRun
	notesStickies         map[string]types.Notification
	notesMu               sync.Mutex
	notesWindowRunMu      sync.Mutex
	notesWindowRunClosing map[notesWindowID]struct{}
	notesGrepMu           sync.Mutex
	notesGrepRequests     map[notesWindowID]map[string]notesGrepRun
	notesGrepClosing      map[notesWindowID]struct{}
	notesGrepSequence     uint64
	notesListMu           sync.Mutex
	notesListCancel       context.CancelFunc
	notesListSeq          uint64
	notesContext          notes.FileContext
	notesWindows          *notesWindowRegistry
	notesMoveMu           sync.Mutex
	notesMoves            map[notesWindowID]notesDocumentMove
	notesFileIndex        *notes.FileIndex
	remoteNotesIndexes    map[string]*notes.FileIndex
	notesIndexActivated   bool
	notesIndexClosed      bool
	notesIndexUnsubscribe func()
	gitStatusMu           sync.Mutex
	gitStatusCache        map[string]gitStatusCacheEntry
	gitStatusRequest      map[string]uint64
	gitWatchMu            sync.Mutex
	gitWatchCancel        context.CancelFunc
	gitWatchRoot          string
	gitWatchRequest       uint64
	lspStartErrMu         sync.Mutex
	lspStartErrs          map[string]string
	lspProjectMu          sync.RWMutex
	lspProjects           map[string]string
	lspWindows            map[string]map[notesWindowID]notesWindowDocumentRefs
	lspClosingWindows     map[notesWindowID]struct{}
	notesWindowLspMu      sync.Mutex
	notesWindowLspLocks   map[notesWindowID]*sync.Mutex
	lspManager            *lsp.Manager
	lspDocs               *lsp.DocumentStore
	typosDocs             *lsp.DocumentStore
	typosUnavail          map[string]bool
	typosUnavailRevision  uint64
	typosMu               sync.Mutex
	syntaxEngine          *syntaxcompletion.Engine
	notesTables           *tablecore.Registry
	notesWatchMu          sync.Mutex
	notesWatchGeneration  map[notesWindowID]int
	notesWatchKeys        map[notesWindowID]map[string][]string
	notesWatchDocuments   map[notesWindowID]map[notesDocumentID]struct{}
	remoteManager         *remote.Manager
	remotePrompter        *remotePrompter
	remoteNotesLocations  remoteNotesLocations
	remoteNotesWatchKeys  map[notesWindowID]map[string][]remoteNotesDocumentWatch
	remoteNotesPollRoots  map[string][]string
	remoteNotesPollCancel context.CancelFunc
	remoteNotesPollState  map[string]remoteNotesPollState
	remoteNotesPollCursor int
	remoteCaptureMu       sync.Mutex
	remoteCaptureSeq      uint64
	remoteCaptureCancel   context.CancelFunc
}

// NewApp creates a new App application struct
func NewWailsApp() *WApp {
	a := &WApp{
		visible:               true,
		notesKills:            map[string]notesRun{},
		notesStickies:         map[string]types.Notification{},
		notesWindowRunClosing: map[notesWindowID]struct{}{},
		notesGrepRequests:     map[notesWindowID]map[string]notesGrepRun{},
		notesGrepClosing:      map[notesWindowID]struct{}{},
		lspStartErrs:          map[string]string{},
		lspProjects:           map[string]string{},
		lspWindows:            map[string]map[notesWindowID]notesWindowDocumentRefs{},
		lspClosingWindows:     map[notesWindowID]struct{}{},
		notesWindowLspLocks:   map[notesWindowID]*sync.Mutex{},
		homeDir:               xdg.Home,
		projRoot:              "",
		globalNotes:           notes.DirGlobal(),
		lspManager:            lsp.NewManager(),
		lspDocs:               lsp.NewDocumentStore(),
		typosDocs:             lsp.NewDocumentStore(),
		typosUnavail:          map[string]bool{},
		notesTables:           tablecore.NewRegistry(),
		notesWindows:          newNotesWindowRegistry(),
		notesMoves:            map[notesWindowID]notesDocumentMove{},
		notesWatchGeneration:  map[notesWindowID]int{},
		notesWatchKeys:        map[notesWindowID]map[string][]string{},
		mdBaseDirs:            map[notesWindowID]string{},
		gitStatusCache:        map[string]gitStatusCacheEntry{},
		gitStatusRequest:      map[string]uint64{},
		remoteManager:         &remote.Manager{},
	}
	a.remotePrompter = newRemotePrompter(a)
	agent.SetWorkspaceProviderFactory(func(_ types.Renderer, tile types.Tile) aitypes.WorkspaceProviderFunc {
		return a.aiWorkspaceProvider(tile)
	})

	engine, err := syntaxcompletion.NewDefaultEngine()
	if err != nil {
		log.Printf("syntax completion: engine init failed: %v", err)
	} else {
		a.syntaxEngine = engine
	}

	return a
}
