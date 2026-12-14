package mainwindow

import (
	"errors"
	"path"
	"path/filepath"
	"sync"

	"github.com/lmorg/ttyphoon/utils/notes"
)

type notesWindowID string
type notesDocumentID string
type notesWindowDocumentRefs struct {
	lsp   int
	typos int
}

type notesWindowRegistry struct {
	mu       sync.RWMutex
	contexts map[notesWindowID]notes.FileContext
	owners   map[notesDocumentID]notesWindowID
	hosts    map[notesWindowID]string
}

func newNotesWindowRegistry() *notesWindowRegistry {
	return &notesWindowRegistry{
		contexts: make(map[notesWindowID]notes.FileContext),
		owners:   make(map[notesDocumentID]notesWindowID),
		hosts:    make(map[notesWindowID]string),
	}
}

func (r *notesWindowRegistry) setHost(id notesWindowID, host string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.hosts[id] = host
}

func (r *notesWindowRegistry) host(id notesWindowID) string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.hosts[id]
}

func (r *notesWindowRegistry) register(id notesWindowID, roots notes.FileContext) error {
	if id == "" {
		return errors.New("Notes window ID is empty")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.contexts[id]; exists {
		return errors.New("Notes window is already registered")
	}
	r.contexts[id] = roots
	return nil
}

func (r *notesWindowRegistry) setContext(id notesWindowID, roots notes.FileContext) error {
	if id == "" {
		return errors.New("Notes window ID is empty")
	}
	r.mu.Lock()
	r.contexts[id] = roots
	r.mu.Unlock()
	return nil
}

func (r *notesWindowRegistry) context(id notesWindowID) (notes.FileContext, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	roots, exists := r.contexts[id]
	return roots, exists
}

func (r *notesWindowRegistry) hasContext(roots notes.FileContext) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, registered := range r.contexts {
		if registered == roots {
			return true
		}
	}
	return false
}

func (r *notesWindowRegistry) allContexts() []notes.FileContext {
	r.mu.RLock()
	defer r.mu.RUnlock()
	contexts := make([]notes.FileContext, 0, len(r.contexts))
	for _, roots := range r.contexts {
		contexts = append(contexts, roots)
	}
	return contexts
}

func (r *notesWindowRegistry) claim(windowID notesWindowID, documentID notesDocumentID) (notesWindowID, bool, error) {
	if documentID == "" {
		return "", false, errors.New("Notes document ID is empty")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.contexts[windowID]; !exists {
		return "", false, errors.New("Notes window is not registered")
	}
	if owner, exists := r.owners[documentID]; exists {
		return owner, false, nil
	}
	r.owners[documentID] = windowID
	return windowID, true, nil
}

func (r *notesWindowRegistry) replaceDocuments(windowID notesWindowID, documents []notesDocumentID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.contexts[windowID]; !exists {
		return errors.New("Notes window is not registered")
	}
	next := make(map[notesDocumentID]struct{}, len(documents))
	for _, documentID := range documents {
		if documentID == "" {
			return errors.New("Notes document ID is empty")
		}
		if owner, exists := r.owners[documentID]; exists && owner != windowID {
			return errors.New("Notes document is already owned by another window")
		}
		next[documentID] = struct{}{}
	}
	for documentID, owner := range r.owners {
		if owner == windowID {
			if _, keep := next[documentID]; !keep {
				delete(r.owners, documentID)
			}
		}
	}
	for documentID := range next {
		r.owners[documentID] = windowID
	}
	return nil
}

func (r *notesWindowRegistry) transfer(documentID notesDocumentID, from, to notesWindowID) error {
	if documentID == "" {
		return errors.New("Notes document ID is empty")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.contexts[to]; !exists {
		return errors.New("destination Notes window is not registered")
	}
	if owner, exists := r.owners[documentID]; !exists || owner != from {
		return errors.New("Notes document is not owned by the source window")
	}
	r.owners[documentID] = to
	return nil
}

func (r *notesWindowRegistry) owner(documentID notesDocumentID) (notesWindowID, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	owner, exists := r.owners[documentID]
	return owner, exists
}

func (r *notesWindowRegistry) releaseWindow(id notesWindowID) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.contexts, id)
	delete(r.hosts, id)
	for documentID, owner := range r.owners {
		if owner == id {
			delete(r.owners, documentID)
		}
	}
}

func (a *WApp) notesDocumentIdentity(path string, roots notes.FileContext) notesDocumentID {
	return a.notesDocumentIdentityWithProject(path, roots, "")
}

func (a *WApp) notesDocumentIdentityWithProject(name string, roots notes.FileContext, projectPath string) notesDocumentID {
	files, remotePath, err := a.remoteNotesPathForContext(name, roots, projectPath)
	if err != nil {
		return ""
	}
	if files != nil {
		return notesDocumentID("\x00ssh:" + roots.RemoteLocation + "\x00" + path.Clean(remotePath))
	}
	resolved := a.filePathForContext(name, roots, projectPath)
	if resolved == "" {
		return ""
	}
	return notesDocumentID(filepath.Clean(resolved))
}
