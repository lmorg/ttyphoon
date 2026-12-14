package mainwindow

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"os"
	"path"
	"strings"
	"sync"

	"github.com/lmorg/ttyphoon/ai/agent/aitypes"
	"github.com/lmorg/ttyphoon/config"
	"github.com/lmorg/ttyphoon/types"
	"github.com/lmorg/ttyphoon/utils/filesystem"
	"github.com/lmorg/ttyphoon/utils/notes"
	"github.com/lmorg/ttyphoon/utils/remote"
	runtime "github.com/lmorg/ttyphoon/utils/wailsruntime"
	renderwebkit "github.com/lmorg/ttyphoon/window/backend/renderer_webkit"
)

type remoteNotesLocation struct {
	id          string
	identity    string
	files       *remoteNotesFiles
	session     *remote.Session
	environment map[string]string
	reconnectMu sync.Mutex
}

func (l *remoteNotesLocation) getFiles() *remoteNotesFiles {
	l.reconnectMu.Lock()
	defer l.reconnectMu.Unlock()
	return l.files
}

func (l *remoteNotesLocation) setFiles(files *remoteNotesFiles) {
	l.reconnectMu.Lock()
	l.files = files
	l.reconnectMu.Unlock()
}

func isRemoteNotesPath(name string, roots notes.FileContext) bool {
	if roots.RemoteLocation == "" {
		return false
	}
	return path.IsAbs(name) || name == "$PROJECT" || strings.HasPrefix(name, "$PROJECT/") ||
		name == "$HOME" || strings.HasPrefix(name, "$HOME/")
}

func (a *WApp) remoteNotesPathForContext(name string, roots notes.FileContext, projectPath string) (*remoteNotesFiles, string, error) {
	if !isRemoteNotesPath(name, roots) {
		if roots.RemoteLocation != "" {
			remoteVariable := false
			os.Expand(name, func(variable string) string {
				remoteVariable = remoteVariable || variable == "PROJECT" || variable == "HOME"
				return ""
			})
			if remoteVariable {
				return nil, "", errors.New("remote Notes variables must start the path")
			}
		}
		return nil, "", nil
	}
	location, ok := a.remoteNotesLocations.get(roots.RemoteLocation)
	if !ok {
		return nil, "", errors.New("remote Notes location is unavailable")
	}
	switch {
	case name == "$PROJECT" || strings.HasPrefix(name, "$PROJECT/"):
		root := roots.PathProjectRoot
		if projectPath != "" {
			root = projectPath
		}
		if err := remoteNotesPath(root); err != nil {
			return nil, "", fmt.Errorf("invalid remote project root: %w", err)
		}
		name = strings.TrimRight(root, "/") + strings.TrimPrefix(name, "$PROJECT")
		if name == "" {
			name = "/"
		}
	case name == "$HOME" || strings.HasPrefix(name, "$HOME/"):
		if err := remoteNotesPath(roots.RemoteHome); err != nil {
			return nil, "", fmt.Errorf("invalid remote home: %w", err)
		}
		name = strings.TrimRight(roots.RemoteHome, "/") + strings.TrimPrefix(name, "$HOME")
		if name == "" {
			name = "/"
		}
	}
	if err := remoteNotesPath(name); err != nil {
		return nil, "", err
	}
	return location.getFiles(), name, nil
}

type remoteNotesContext struct {
	location *remoteNotesLocation
	host     string
	home     string
	project  string
	identity string
}

func remoteNotesDestinationIdentity(destination remote.Destination) (string, error) {
	if destination.Host == "" || destination.User == "" || destination.Address == "" || destination.Port < 1 {
		return "", errors.New("remote Notes destination is incomplete")
	}
	data, err := json.Marshal(struct {
		Host, User, Address string
		Port                int
	}{destination.Host, destination.User, destination.Address, destination.Port})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

// remoteNotesLocations keeps the SFTP channel alive for documents that hold its
// opaque ID, even after the active pane changes.
type remoteNotesLocations struct {
	mu        sync.Mutex
	closed    bool
	bySession map[*remote.Session]*remoteNotesLocation
	byID      map[string]*remoteNotesLocation
}

func (s *remoteNotesLocations) retain(ctx context.Context, session *remote.Session, files *remoteNotesFiles) (*remoteNotesLocation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, errors.Join(errors.New("remote Notes locations are closed"), files.close())
	}
	if err := ctx.Err(); err != nil {
		return nil, errors.Join(err, files.close())
	}
	if existing := s.bySession[session]; existing != nil {
		if err := files.close(); err != nil {
			return nil, fmt.Errorf("close duplicate remote Notes channel: %w", err)
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return existing, nil
	}
	id, err := newNotesWindowID()
	if err != nil {
		return nil, errors.Join(fmt.Errorf("create remote Notes location ID: %w", err), files.close())
	}
	if err := ctx.Err(); err != nil {
		return nil, errors.Join(err, files.close())
	}
	identity, err := remoteNotesDestinationIdentity(session.Destination)
	if err != nil {
		return nil, errors.Join(err, files.close())
	}
	location := &remoteNotesLocation{id: string(id), identity: identity, files: files, session: session}
	if s.bySession == nil {
		s.bySession = make(map[*remote.Session]*remoteNotesLocation)
		s.byID = make(map[string]*remoteNotesLocation)
	}
	s.bySession[session] = location
	s.byID[location.id] = location
	return location, nil
}

func (s *remoteNotesLocations) get(id string) (*remoteNotesLocation, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	location, ok := s.byID[id]
	return location, ok && !s.closed
}

func (s *remoteNotesLocations) close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	locations := make([]*remoteNotesLocation, 0, len(s.byID))
	for _, location := range s.byID {
		locations = append(locations, location)
	}
	s.mu.Unlock()
	var err error
	for _, location := range locations {
		err = errors.Join(err, location.files.close())
	}
	return err
}

func (s *remoteNotesLocations) release(location *remoteNotesLocation) error {
	if location == nil {
		return nil
	}
	s.mu.Lock()
	delete(s.byID, location.id)
	for session, retained := range s.bySession {
		if retained == location {
			delete(s.bySession, session)
			break
		}
	}
	s.mu.Unlock()
	return location.files.close()
}

// captureRemoteNotesContext must run outside the renderer's draw path. Its
// caller supplies the host, working directory and environment captured from the
// originating pane, and discards the result if that pane is no longer current.
func (a *WApp) captureRemoteNotesContext(ctx context.Context, host, cwd string, environment map[string]string) (remoteNotesContext, error) {
	if ctx == nil {
		return remoteNotesContext{}, errors.New("remote Notes context requires a context")
	}
	if err := remoteNotesPath(cwd); err != nil {
		return remoteNotesContext{}, fmt.Errorf("invalid remote Notes working directory: %w", err)
	}
	environment = maps.Clone(environment)
	session, err := a.connectRemote(ctx, host, environment)
	if err != nil {
		return remoteNotesContext{}, err
	}
	home, err := session.HomeDir(ctx)
	if err != nil {
		return remoteNotesContext{}, err
	}
	files, err := openRemoteNotesFiles(ctx, session)
	if err != nil {
		return remoteNotesContext{}, err
	}

	project, err := discoverRemoteNotesProject(ctx, files, cwd, home)
	if err != nil {
		return remoteNotesContext{}, err
	}
	location, err := a.remoteNotesLocations.retain(ctx, session, files)
	if err != nil {
		return remoteNotesContext{}, err
	}
	location.reconnectMu.Lock()
	location.environment = maps.Clone(environment)
	location.reconnectMu.Unlock()
	return remoteNotesContext{location: location, host: session.Destination.Host, home: home, project: project, identity: location.identity}, nil
}

func discoverRemoteNotesProject(ctx context.Context, files *remoteNotesFiles, cwd, home string) (string, error) {
	// Closing the channel interrupts a stalled SFTP stat when the pane changes.
	done := make(chan error, 1)
	stop := context.AfterFunc(ctx, func() { done <- files.close() })
	project, discoveryErr := notes.RemoteProjectRoot(ctx, files.filesystem, cwd, home)
	if !stop() {
		closeErr := <-done
		return "", errors.Join(ctx.Err(), discoveryErr, closeErr)
	}
	if discoveryErr != nil {
		return "", errors.Join(discoveryErr, files.close())
	}
	return project, nil
}

func (a *WApp) aiWorkspaceProvider(tile types.Tile) aitypes.WorkspaceProviderFunc {
	return func(ctx context.Context) (*aitypes.WorkspaceContext, error) {
		if tile == nil {
			return nil, errors.New("AI owning pane is unavailable")
		}
		if ctx == nil {
			ctx = context.Background()
		}
		term := tile.GetTerm()
		cwd, group := tile.Pwd(), tile.GroupName()
		host := ""
		environment := map[string]string{}
		if term != nil {
			environment = maps.Clone(term.GetEnvVars())
			if provider, ok := term.(interface{ CurrentHost() string }); ok {
				host = provider.CurrentHost()
			}
		}
		_, remote, err := remote.ClassifyHost(host)
		if err != nil {
			return nil, err
		}
		if !remote {
			root := notes.DirProjectRoot(cwd)
			if strings.TrimSpace(root) == "" {
				return nil, errors.New("project root is unavailable for the owning terminal pane")
			}
			return &aitypes.WorkspaceContext{
				Filesystem: filesystem.Local(), ProjectRoot: root,
			}, nil
		}
		providerCtx, cancel := context.WithTimeout(ctx, config.RemoteSettings().Notes.CaptureTimeout)
		defer cancel()
		captured, err := a.captureRemoteNotesContext(providerCtx, host, cwd, environment)
		if err != nil {
			return nil, err
		}
		if term != nil {
			if provider, ok := term.(interface{ CurrentHost() string }); ok && provider.CurrentHost() != host {
				return nil, errors.New("AI owning pane changed while resolving remote workspace")
			}
		}
		if tile.Pwd() != cwd || tile.GroupName() != group || tile.GetTerm() != term {
			return nil, errors.New("AI owning pane changed while resolving remote workspace")
		}
		if captured.location == nil || captured.location.files == nil {
			return nil, errors.New("remote AI workspace is unavailable")
		}
		return &aitypes.WorkspaceContext{
			Filesystem:  captured.location.files.filesystem,
			ProjectRoot: captured.project,
			Location:    captured.location.id,
			Remote:      true,
		}, nil
	}
}

func (a *WApp) CancelRemoteNotesContextCapture() {
	a.remoteCaptureMu.Lock()
	a.remoteCaptureSeq++
	if a.remoteCaptureCancel != nil {
		a.remoteCaptureCancel()
		a.remoteCaptureCancel = nil
	}
	a.remoteCaptureMu.Unlock()
}

func (a *WApp) CaptureRemoteNotesContextForCurrentPane() {
	renderer, ok := renderwebkit.CurrentRenderer()
	if !ok {
		return
	}
	snapshot, err := renderer.CaptureNotesPane()
	if err != nil {
		log.Printf("[warn] remote notes: failed to capture pane context: %v", err)
		return
	}

	a.remoteCaptureMu.Lock()
	a.remoteCaptureSeq++
	sequence := a.remoteCaptureSeq
	if a.remoteCaptureCancel != nil {
		a.remoteCaptureCancel()
	}
	ctx, cancel := context.WithTimeout(context.Background(), config.RemoteSettings().Notes.CaptureTimeout)
	a.remoteCaptureCancel = cancel
	a.remoteCaptureMu.Unlock()

	go func() {
		log.Printf("[debug] remote notes: capturing context for host=%q", snapshot.Host)
		captured, err := a.captureRemoteNotesContext(ctx, snapshot.Host, snapshot.Directory, snapshot.Environment)
		a.remoteCaptureMu.Lock()
		if sequence != a.remoteCaptureSeq {
			a.remoteCaptureMu.Unlock()
			cancel()
			if captured.location != nil {
				_ = a.remoteNotesLocations.release(captured.location)
			}
			return
		}
		a.remoteCaptureCancel = nil
		a.remoteCaptureMu.Unlock()
		cancel()

		if err != nil {
			log.Printf("[warn] remote notes: context capture failed for host=%q: %v", snapshot.Host, err)
			runtime.EventsEmit(a.ctx, "remoteNotesStateChanged", RemoteNotesStateT{
				Location: "", State: "offline", Error: err.Error(),
			})
			return
		}
		if !renderer.NotesPaneSnapshotCurrent(snapshot) {
			if captured.location != nil {
				_ = a.remoteNotesLocations.release(captured.location)
			}
			return
		}

		roots := notes.ResolveDirectoryContext("", snapshot.Group)
		roots.PathProjectRoot = captured.project
		roots.RemoteLocation = captured.location.id
		roots.RemoteHome = captured.home
		roots.RemoteHost = captured.host
		roots.RemoteIdentity = captured.identity

		a.SyncNotesContext(roots)
		log.Printf("[info] remote notes: context ready for host=%q", snapshot.Host)
		runtime.EventsEmit(a.ctx, "notesContextChanged", roots)
		runtime.EventsEmit(a.ctx, "remoteNotesStateChanged", RemoteNotesStateT{
			Location: roots.RemoteLocation, State: "ready",
		})
	}()
}
