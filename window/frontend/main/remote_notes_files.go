package mainwindow

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path"
	"strings"

	"github.com/lmorg/ttyphoon/config"
	"github.com/lmorg/ttyphoon/utils/filesystem"
	"github.com/lmorg/ttyphoon/utils/notes"
	"github.com/lmorg/ttyphoon/utils/remote"
)

// remoteNotesFiles binds all operations to one already-approved SFTP channel.
// The caller owns the channel and must close it when the location is released.
type remoteNotesFiles struct {
	filesystem filesystem.Filesystem
}

func openRemoteNotesFiles(ctx context.Context, session *remote.Session) (*remoteNotesFiles, error) {
	filesystem, err := filesystem.Remote(ctx, session)
	if err != nil {
		return nil, fmt.Errorf("open remote Notes filesystem: %w", err)
	}
	return &remoteNotesFiles{filesystem: filesystem}, nil
}

func (r *remoteNotesFiles) close() error {
	if r == nil || r.filesystem == nil {
		return errors.New("remote Notes filesystem is unavailable")
	}
	return r.filesystem.Close()
}

func remoteNotesPath(name string) error {
	if !path.IsAbs(name) || strings.ContainsRune(name, 0) {
		return fmt.Errorf("remote Notes path %q must be an absolute path without NUL", name)
	}
	return nil
}

func (r *remoteNotesFiles) read(name string, maxBytes int64) ([]byte, error) {
	if err := remoteNotesPath(name); err != nil {
		return nil, err
	}
	if r == nil || r.filesystem == nil {
		return nil, errors.New("remote Notes filesystem is unavailable")
	}
	if maxBytes < 0 || maxBytes == math.MaxInt64 {
		return nil, errors.New("invalid remote Notes file size limit")
	}
	f, err := r.filesystem.OpenFile(name, os.O_RDONLY)
	if err != nil {
		return nil, fmt.Errorf("open remote Notes file %q: %w", name, err)
	}
	data, readErr := io.ReadAll(io.LimitReader(f, maxBytes+1))
	closeErr := f.Close()
	if err := errors.Join(readErr, closeErr); err != nil {
		return nil, fmt.Errorf("read remote Notes file %q: %w", name, err)
	}
	if int64(len(data)) > maxBytes {
		return nil, errors.New("remote Notes file is too large to open")
	}
	return data, nil
}

func (r *remoteNotesFiles) stat(name string) (fs.FileInfo, error) {
	if err := remoteNotesPath(name); err != nil {
		return nil, err
	}
	if r == nil || r.filesystem == nil {
		return nil, errors.New("remote Notes filesystem is unavailable")
	}
	info, err := r.filesystem.Stat(name)
	if err != nil {
		return nil, fmt.Errorf("stat remote Notes file %q: %w", name, err)
	}
	return info, nil
}

func remoteNotesFileDigest(data []byte) [32]byte {
	return sha256.Sum256(data)
}

// write uses the server's creation defaults. Like a local in-place write, an
// interrupted save can leave the destination partially written.
func (r *remoteNotesFiles) write(name string, contents []byte) error {
	if err := remoteNotesPath(name); err != nil {
		return err
	}
	if r == nil || r.filesystem == nil {
		return errors.New("remote Notes filesystem is unavailable")
	}
	if err := r.filesystem.MkdirAll(path.Dir(name)); err != nil {
		return fmt.Errorf("create remote Notes directory: %w", err)
	}
	f, err := r.filesystem.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		return fmt.Errorf("open remote Notes file for saving %q (file may be incomplete): %w", name, err)
	}
	n, writeErr := f.Write(contents)
	if writeErr == nil && n != len(contents) {
		writeErr = io.ErrShortWrite
	}
	closeErr := f.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		return fmt.Errorf("save remote Notes file %q (file may be incomplete): %w", name, err)
	}
	return nil
}

func (r *remoteNotesFiles) rename(oldName, newName string, destination *remoteNotesFiles) error {
	if err := remoteNotesPath(oldName); err != nil {
		return err
	}
	if err := remoteNotesPath(newName); err != nil {
		return err
	}
	if r == nil || r.filesystem == nil {
		return errors.New("remote Notes filesystem is unavailable")
	}
	if r != destination {
		return errors.New("moving Notes files between locations is not supported")
	}
	if err := r.filesystem.Rename(oldName, newName); err != nil {
		return fmt.Errorf("rename remote Notes file %q to %q (outcome may be unknown): %w", oldName, newName, err)
	}
	return nil
}

func (r *remoteNotesFiles) list(name string) ([]fs.DirEntry, error) {
	if err := remoteNotesPath(name); err != nil {
		return nil, err
	}
	if r == nil || r.filesystem == nil {
		return nil, errors.New("remote Notes filesystem is unavailable")
	}
	entries, err := r.filesystem.ReadDir(name)
	if err != nil {
		return nil, fmt.Errorf("list remote Notes directory %q: %w", name, err)
	}
	return entries, nil
}

func (r *remoteNotesFiles) scanProject(ctx context.Context, root string) notes.RootScanResult {
	if err := remoteNotesPath(root); err != nil {
		return notes.RootScanResult{Err: err}
	}
	type directory struct{ absolute, relative string }
	pending := []directory{{absolute: path.Clean(root)}}
	result := notes.RootScanResult{Files: []string{}, Entries: 1}
	for len(pending) > 0 {
		if err := ctx.Err(); err != nil {
			return notes.RootScanResult{Err: err}
		}
		dir := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		entries, err := r.list(dir.absolute)
		if err != nil {
			return notes.RootScanResult{Err: err}
		}
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return notes.RootScanResult{Err: err}
			}
			name := entry.Name()
			if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\x00") {
				return notes.RootScanResult{Err: fmt.Errorf("invalid remote directory entry %q", name)}
			}
			if result.Entries >= notes.MAX_FILES {
				result.Truncated = true
				return result
			}
			result.Entries++
			relative := path.Join(dir.relative, name)
			if entry.IsDir() {
				if !config.Config.Notes.ExcludeDirectories[name] {
					pending = append(pending, directory{absolute: path.Join(dir.absolute, name), relative: relative})
				}
			} else if !notes.IsSystemFileName(name) {
				result.Files = append(result.Files, relative)
			}
		}
	}
	return result
}

func (r *remoteNotesFiles) mkdir(name string) error {
	if err := remoteNotesPath(name); err != nil {
		return err
	}
	if r == nil || r.filesystem == nil {
		return errors.New("remote Notes filesystem is unavailable")
	}
	if err := r.filesystem.MkdirAll(name); err != nil {
		return fmt.Errorf("create remote Notes directory %q: %w", name, err)
	}
	return nil
}

func (r *remoteNotesFiles) remove(name string) error {
	if err := remoteNotesPath(name); err != nil {
		return err
	}
	if r == nil || r.filesystem == nil {
		return errors.New("remote Notes filesystem is unavailable")
	}
	if err := r.filesystem.Remove(name); err != nil {
		return fmt.Errorf("remove remote Notes file %q (outcome may be unknown): %w", name, err)
	}
	return nil
}
