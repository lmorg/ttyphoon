package mainwindow

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path"
	"path/filepath"
	godebug "runtime/debug"

	"github.com/lmorg/ttyphoon/config"
	"github.com/lmorg/ttyphoon/utils/file/meta"
	"github.com/lmorg/ttyphoon/utils/file/watcher"
	"github.com/lmorg/ttyphoon/utils/grep"
	"github.com/lmorg/ttyphoon/utils/lsp"
	"github.com/lmorg/ttyphoon/utils/notes"
	runtime "github.com/lmorg/ttyphoon/utils/wailsruntime"
	"github.com/wailsapp/wails/v3/pkg/application"
)

type GetFileReturnT struct {
	Contents string `json:"contents"`
	Binary   bool   `json:"binary"`
	Error    string `json:"error"`
}

type NotesGrepResultT = grep.Result

type NotesGrepReturnT = grep.ReturnValue

type NotesGrepOptionsT = grep.Options

func (a *WApp) notesFileStatForContext(filename string, roots notes.FileContext, projectPath string) (fs.FileInfo, error) {
	remoteFiles, remotePath, err := a.remoteNotesPathForContext(filename, roots, projectPath)
	if err != nil {
		return nil, err
	}
	if remoteFiles != nil {
		return remoteFiles.filesystem.Stat(remotePath)
	}
	return os.Stat(a.filePathForContext(filename, roots, projectPath))
}

func (a *WApp) NotesFileExistsForContext(filename string, roots notes.FileContext) (bool, error) {
	_, err := a.notesFileStatForContext(filename, roots, "")
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func (a *WApp) GetFile(filename string) GetFileReturnT {
	return a.getFileForContext(filename, a.currentNotesContext(), "")
}

// GetFileForContext reads using the context captured when the document opened.
func (a *WApp) GetFileForContext(filename string, roots notes.FileContext) GetFileReturnT {
	return a.getFileForContext(filename, roots, "")
}

func (a *WApp) GetFileForWindow(windowID, filename string) GetFileReturnT {
	roots, ok := a.notesWindowContext(windowID)
	if !ok {
		return GetFileReturnT{Error: fmt.Sprintf("Notes window %q is not registered", windowID)}
	}
	return a.getFileForContext(filename, roots, windowID)
}

func (a *WApp) getFileForContext(filename string, roots notes.FileContext, windowID string) GetFileReturnT {
	remoteFiles, remotePath, err := a.remoteNotesPathForContext(filename, roots, "")
	if err != nil {
		return GetFileReturnT{Error: err.Error()}
	}
	if remoteFiles != nil {
		data, err := remoteFiles.read(remotePath, config.Config.Notes.MaxFileSize*1024*1024)
		if err != nil {
			return GetFileReturnT{Error: err.Error()}
		}
		if bytes.Contains(data[:min(1024, len(data))], []byte{0}) {
			return GetFileReturnT{Contents: base64.StdEncoding.EncodeToString(data), Binary: true}
		}
		return GetFileReturnT{Contents: string(data)}
	}
	filename = a.filePathForContext(filename, roots, "")
	stat, err := os.Stat(filename)
	if err != nil {
		//log.Println(err)
		return GetFileReturnT{Error: err.Error()}
	}
	if stat.Size() > config.Config.Notes.MaxFileSize*1024*1024 {
		return GetFileReturnT{Error: "File too large to open"}
	}

	f, err := os.Open(filename)
	if err != nil {
		log.Println(err)
		return GetFileReturnT{Error: err.Error()}
	}

	defer f.Close()
	defer godebug.FreeOSMemory()

	b, err := io.ReadAll(f)
	if err != nil {
		//log.Println(err)
		return GetFileReturnT{Error: err.Error()}
	}

	if windowID == "" {
		a.setMarkdownBaseDir(filepath.Dir(filename))
	} else {
		a.setMarkdownBaseDirForWindow(windowID, filepath.Dir(filename))
	}

	if bytes.Contains(b[:min(1024, len(b))], []byte{0}) {
		return GetFileReturnT{Contents: base64.StdEncoding.EncodeToString(b), Binary: true}
	}

	return GetFileReturnT{Contents: string(b), Binary: false}
}

// SaveFile saves a file. If projectPath is empty, it uses the current $PROJECT.
// If projectPath is set, $PROJECT in filename is expanded against projectPath,
// which keeps autosave bound to the project where the file was opened.
func (a *WApp) SaveFile(filename, contents, projectPath string) error {
	return a.saveFileForContext(filename, contents, a.currentNotesContext(), projectPath)
}

// SaveFileForContext saves using the context captured when the document opened.
func (a *WApp) SaveFileForContext(filename, contents, projectPath string, roots notes.FileContext) error {
	return a.saveFileForContext(filename, contents, roots, projectPath)
}

func (a *WApp) SaveFileForWindow(windowID, filename, contents string) error {
	roots, ok := a.notesWindowContext(windowID)
	if !ok {
		return fmt.Errorf("Notes window %q is not registered", windowID)
	}
	return a.saveFileForContext(filename, contents, roots, "")
}

func (a *WApp) saveFileForContext(filename, contents string, roots notes.FileContext, projectPath string) error {
	remoteFiles, remotePath, err := a.remoteNotesPathForContext(filename, roots, projectPath)
	if err != nil {
		return err
	}
	if remoteFiles != nil {
		defer a.refreshRemoteNotesIndex(roots)
		return remoteFiles.write(remotePath, []byte(contents))
	}
	absPath := a.filePathForContext(filename, roots, projectPath)
	dir := filepath.Dir(absPath)
	_, statErr := os.Stat(dir)
	created := os.IsNotExist(statErr)
	err = os.MkdirAll(dir, 0777)
	if err != nil {
		return err
	}

	watcher.NoteWrite(absPath, []byte(contents))

	_, statErr = os.Stat(absPath)
	created = os.IsNotExist(statErr)

	if err := os.WriteFile(absPath, []byte(contents), 0644); err != nil {
		return err
	}
	notes.NotifyFileChanges(absPath)

	if created && roots.RemoteLocation == "" {
		a.notifyLspWorkspaceFilesForProject(roots.PathProjectRoot, func(t *lsp.Transport) error {
			return lsp.NotifyDidCreateFiles(t, []string{absPath})
		})
	}

	return nil
}

func (a *WApp) SaveBinaryFile(filename, base64Contents string) error {
	return a.saveBinaryFileForContext(filename, base64Contents, a.currentNotesContext())
}

func (a *WApp) SaveBinaryFileForContext(filename, base64Contents string, roots notes.FileContext) error {
	return a.saveBinaryFileForContext(filename, base64Contents, roots)
}

func (a *WApp) SaveBinaryFileForWindow(windowID, filename, base64Contents string) error {
	roots, ok := a.notesWindowContext(windowID)
	if !ok {
		return fmt.Errorf("Notes window %q is not registered", windowID)
	}
	return a.saveBinaryFileForContext(filename, base64Contents, roots)
}

func (a *WApp) saveBinaryFileForContext(filename, base64Contents string, roots notes.FileContext) error {
	remoteFiles, remotePath, err := a.remoteNotesPathForContext(filename, roots, "")
	if err != nil {
		return err
	}
	if remoteFiles != nil {
		data, err := base64.StdEncoding.DecodeString(base64Contents)
		if err != nil {
			return fmt.Errorf("decode base64 file contents: %w", err)
		}
		defer a.refreshRemoteNotesIndex(roots)
		return remoteFiles.write(remotePath, data)
	}
	filename = a.filePathForContext(filename, roots, "")
	if err := os.MkdirAll(filepath.Dir(filename), 0755); err != nil {
		return fmt.Errorf("create directory for binary file: %w", err)
	}

	b, err := base64.StdEncoding.DecodeString(base64Contents)
	if err != nil {
		return fmt.Errorf("decode base64 file contents: %w", err)
	}

	if err := os.WriteFile(filename, b, 0644); err != nil {
		return err
	}
	notes.NotifyFileChanges(filename)
	return nil
}

func (a *WApp) SaveImageDialog(defaultFilename string) (string, error) {
	path, err := runtime.SaveFileDialog(a.ctx, runtime.SaveDialogOptions{
		Title:           "Save Image",
		DefaultFilename: defaultFilename,
		Filters: []runtime.FileFilter{
			{
				DisplayName: "Images",
				Pattern:     "*.png;*.jpg;*.jpeg;*.gif;*.webp;*.svg",
			},
		},
	})
	if err != nil {
		return "", err
	}

	return path, nil
}

func (a *WApp) SaveCodeDialog(defaultFilename string) (string, error) {
	path, err := runtime.SaveFileDialog(a.ctx, runtime.SaveDialogOptions{
		Title:            "Save Code Block",
		DefaultDirectory: a.GetCurrentProject(),
		DefaultFilename:  defaultFilename,
		Filters: []runtime.FileFilter{
			{DisplayName: "Code files", Pattern: "*.txt;*.md;*.go;*.js;*.ts;*.py;*.sh;*.json;*.yaml;*.yml;*.html;*.css"},
		},
	})
	if err != nil {
		return "", err
	}

	return path, nil
}

func (a *WApp) SaveImageDialogForWindow(windowID, defaultFilename string) (string, error) {
	return a.saveFileDialogForNotesWindow(windowID, runtime.SaveDialogOptions{
		Title:           "Save Image",
		DefaultFilename: defaultFilename,
		Filters: []runtime.FileFilter{
			{
				DisplayName: "Images",
				Pattern:     "*.png;*.jpg;*.jpeg;*.gif;*.webp;*.svg",
			},
		},
	})
}

func (a *WApp) SaveCodeDialogForWindow(windowID, defaultFilename string) (string, error) {
	roots, ok := a.notesWindowContext(windowID)
	if !ok {
		return "", fmt.Errorf("Notes window %q is not registered", windowID)
	}
	return a.saveFileDialogForNotesWindow(windowID, runtime.SaveDialogOptions{
		Title:            "Save Code Block",
		DefaultDirectory: roots.PathProjectRoot,
		DefaultFilename:  defaultFilename,
		Filters: []runtime.FileFilter{
			{DisplayName: "Code files", Pattern: "*.txt;*.md;*.go;*.js;*.ts;*.py;*.sh;*.json;*.yaml;*.yml;*.html;*.css"},
		},
	})
}

func (a *WApp) saveFileDialogForNotesWindow(windowID string, options runtime.SaveDialogOptions) (string, error) {
	window, err := a.notesWindowForDialog(windowID)
	if err != nil {
		return "", err
	}
	ctx := runtime.WithRuntime(a.ctx, &wailsDesktopRuntime{app: a.wailsApp, window: window})
	return runtime.SaveFileDialog(ctx, options)
}

func (a *WApp) notesWindowForDialog(windowID string) (application.Window, error) {
	if a.wailsApp == nil || a.ctx == nil || windowID == "" {
		return nil, errors.New("Notes window runtime is not ready")
	}
	if _, ok := a.notesWindowContext(windowID); !ok {
		return nil, fmt.Errorf("Notes window %q is not registered", windowID)
	}
	var window application.Window
	if notesWindowID(windowID) == "main" {
		if a.mainWindow == nil {
			return nil, errors.New("main Notes window is not available")
		}
		window = a.mainWindow
	} else {
		var ok bool
		window, ok = a.wailsApp.Window.GetByName("notes-" + windowID)
		if !ok {
			return nil, fmt.Errorf("Notes window %q is not available", windowID)
		}
	}
	return window, nil
}

func (a *WApp) GetFileMetaMarkdown(filename string) string {
	return meta.DocumentForPath(a.filePath(filename))
}

func (a *WApp) GetFileMetaMarkdownForWindow(windowID, filename string) string {
	roots, ok := a.notesWindowContext(windowID)
	if !ok {
		return ""
	}
	return meta.DocumentForPath(a.filePathForContext(filename, roots, ""))
}

func (a *WApp) ComposeNoteLocationPath(location, name string) string {
	return filepath.Join(location, name)
}

func (a *WApp) ResolveNoteLocation(path string) string {
	return a.notesPathForHistory(path)
}

func (a *WApp) ResolveNoteLocationForContext(name string, roots notes.FileContext) (string, error) {
	files, _, err := a.remoteNotesPathForContext(name, roots, "")
	if err != nil {
		return "", err
	}
	if files != nil {
		return name, nil
	}
	absolute := a.filePathForContext(name, roots, "")
	return a.notesPathForHistoryForContext(absolute, roots), nil
}

func (a *WApp) ResolveNoteLocationForWindow(windowID, path string) (string, error) {
	roots, ok := a.notesWindowContext(windowID)
	if !ok {
		return "", fmt.Errorf("Notes window %q is unavailable", windowID)
	}
	return a.ResolveNoteLocationForContext(path, roots)
}

func (a *WApp) RenameFile(oldPath, newPath string) error {
	return a.renameFileForContext(oldPath, newPath, a.currentNotesContext())
}

func (a *WApp) RenameFileForContext(oldPath, newPath string, roots notes.FileContext) error {
	return a.renameFileForContext(oldPath, newPath, roots)
}

func (a *WApp) RenameFileForWindow(windowID, oldPath, newPath string) error {
	roots, ok := a.notesWindowContext(windowID)
	if !ok {
		return fmt.Errorf("Notes window %q is not registered", windowID)
	}
	return a.renameFileForContext(oldPath, newPath, roots)
}

func (a *WApp) renameFileForContext(oldPath, newPath string, roots notes.FileContext) error {
	oldFiles, oldRemotePath, err := a.remoteNotesPathForContext(oldPath, roots, "")
	if err != nil {
		return err
	}
	newFiles, newRemotePath, err := a.remoteNotesPathForContext(newPath, roots, "")
	if err != nil {
		return err
	}
	if oldFiles != nil || newFiles != nil {
		if oldFiles == nil || newFiles == nil {
			return errors.New("moving Notes files between locations is not supported")
		}
		if _, err := remoteNotesHistoryWorkspace(roots); err != nil {
			return err
		}
		defer a.refreshRemoteNotesIndex(roots)
		if err := oldFiles.rename(oldRemotePath, newRemotePath, newFiles); err != nil {
			return err
		}
		return a.reconcileRemoteNotesHistory(roots, path.Clean(oldRemotePath), path.Clean(newRemotePath))
	}
	oldAbsPath := a.filePathForContext(oldPath, roots, "")
	newAbsPath := a.filePathForContext(newPath, roots, "")
	err = os.Rename(oldAbsPath, newAbsPath)
	if err != nil {
		return err
	}
	notes.NotifyFileChanges(oldAbsPath, newAbsPath)

	if roots.RemoteLocation != "" {
		return nil
	}
	err = notes.HistoryListRename(roots.GroupName, oldAbsPath, newAbsPath)
	if err != nil {
		return err
	}

	a.notifyLspWorkspaceFilesForProject(roots.PathProjectRoot, func(t *lsp.Transport) error {
		return lsp.NotifyDidRenameFiles(t, [][2]string{{oldAbsPath, newAbsPath}})
	})

	return nil
}

func (a *WApp) DeleteFile(filename string) error {
	return a.deleteFileForContext(filename, a.currentNotesContext())
}

func (a *WApp) DeleteFileForContext(filename string, roots notes.FileContext) error {
	return a.deleteFileForContext(filename, roots)
}

func (a *WApp) DeleteFileForWindow(windowID, filename string) error {
	roots, ok := a.notesWindowContext(windowID)
	if !ok {
		return fmt.Errorf("Notes window %q is not registered", windowID)
	}
	return a.deleteFileForContext(filename, roots)
}

func (a *WApp) deleteFileForContext(filename string, roots notes.FileContext) error {
	remoteFiles, remotePath, err := a.remoteNotesPathForContext(filename, roots, "")
	if err != nil {
		return err
	}
	if remoteFiles != nil {
		if _, err := remoteNotesHistoryWorkspace(roots); err != nil {
			return err
		}
		defer a.refreshRemoteNotesIndex(roots)
		if err := remoteFiles.remove(remotePath); err != nil {
			return err
		}
		return a.reconcileRemoteNotesHistory(roots, path.Clean(remotePath), "")
	}
	absPath := a.filePathForContext(filename, roots, "")
	err = os.Remove(absPath)
	if err != nil {
		return err
	}
	notes.NotifyFileChanges(absPath)

	if roots.RemoteLocation != "" {
		return nil
	}
	err = notes.HistoryListDelete(roots.GroupName, absPath)
	if err != nil {
		return err
	}

	a.notifyLspWorkspaceFilesForProject(roots.PathProjectRoot, func(t *lsp.Transport) error {
		return lsp.NotifyDidDeleteFiles(t, []string{absPath})
	})

	return nil
}
