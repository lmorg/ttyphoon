package mainwindow

import (
	"encoding/base64"
	"fmt"

	"github.com/lmorg/ttyphoon/utils/notes"
)

func notesCacheProjectKey(roots notes.FileContext) (string, error) {
	if roots.RemoteLocation == "" {
		return roots.PathProjectRoot, nil
	}
	if roots.RemoteIdentity == "" {
		return "", fmt.Errorf("remote Notes cache requires a stable destination identity")
	}
	return "remote:" + base64.RawURLEncoding.EncodeToString([]byte(roots.RemoteIdentity)) + ":" +
		base64.RawURLEncoding.EncodeToString([]byte(roots.PathProjectRoot)), nil
}

func (a *WApp) GetProjectCacheForContext(roots notes.FileContext) (*notes.ProjectCacheT, error) {
	key, err := notesCacheProjectKey(roots)
	if err != nil {
		return nil, err
	}
	return notes.GetProjectCache(key), nil
}

func (a *WApp) SetProjectCacheForContext(roots notes.FileContext, ptr *notes.ProjectCacheT) error {
	key, err := notesCacheProjectKey(roots)
	if err != nil {
		return err
	}
	notes.SetProjectCache(key, ptr)
	return nil
}

func (a *WApp) GetDocumentCacheForContext(roots notes.FileContext, filename string) (*notes.DocumentCacheT, error) {
	key, err := notesCacheProjectKey(roots)
	if err != nil {
		return nil, err
	}
	return notes.GetDocumentCache(key, filename), nil
}

func (a *WApp) SetDocumentCacheForContext(roots notes.FileContext, filename string, ptr *notes.DocumentCacheT) error {
	key, err := notesCacheProjectKey(roots)
	if err != nil {
		return err
	}
	notes.SetDocumentCache(key, filename, ptr)
	return nil
}

func (a *WApp) GetProjectCache() *notes.ProjectCacheT {
	return notes.GetProjectCache(a.GetCurrentProject())
}

func (a *WApp) GetProjectCacheForWindow(windowID string) (*notes.ProjectCacheT, error) {
	roots, ok := a.notesWindowContext(windowID)
	if !ok {
		return nil, fmt.Errorf("Notes window %q is unavailable", windowID)
	}
	return a.GetProjectCacheForContext(roots)
}

func (a *WApp) GetNotesLayoutSizing() notes.LayoutSizing {
	return notes.GetLayoutSizing()
}

func (a *WApp) SetNotesLayoutRatio(name string, ratio float64) error {
	return notes.SetLayoutRatio(name, ratio)
}

func (a *WApp) SetProjectCache(ptr *notes.ProjectCacheT) {
	notes.SetProjectCache(a.GetCurrentProject(), ptr)
}

func (a *WApp) SetProjectCacheForWindow(windowID string, ptr *notes.ProjectCacheT) error {
	roots, ok := a.notesWindowContext(windowID)
	if !ok {
		return fmt.Errorf("Notes window %q is unavailable", windowID)
	}
	return a.SetProjectCacheForContext(roots, ptr)
}

func (a *WApp) GetDocumentCache(filename string) *notes.DocumentCacheT {
	return notes.GetDocumentCache(a.GetCurrentProject(), filename)
}

func (a *WApp) GetDocumentCacheForWindow(windowID, filename string) (*notes.DocumentCacheT, error) {
	roots, ok := a.notesWindowContext(windowID)
	if !ok {
		return nil, fmt.Errorf("Notes window %q is unavailable", windowID)
	}
	return a.GetDocumentCacheForContext(roots, filename)
}

func (a *WApp) SetDocumentCache(filename string, ptr *notes.DocumentCacheT) {
	notes.SetDocumentCache(a.GetCurrentProject(), filename, ptr)
}

func (a *WApp) SetDocumentCacheForWindow(windowID, filename string, ptr *notes.DocumentCacheT) error {
	roots, ok := a.notesWindowContext(windowID)
	if !ok {
		return fmt.Errorf("Notes window %q is unavailable", windowID)
	}
	return a.SetDocumentCacheForContext(roots, filename, ptr)
}

func (a *WApp) GetNotesColumnWidths(filename, view string, headings []string, wrapped bool) []float64 {
	return notes.GetColumnWidths(filename, view, headings, wrapped)
}

func (a *WApp) SetNotesColumnWidths(filename, view string, headings []string, wrapped bool, widths []float64) {
	notes.SetColumnWidths(filename, view, headings, wrapped, widths)
}
