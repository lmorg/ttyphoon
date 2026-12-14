// Package filesystem provides local and SFTP-backed filesystem operations.
package filesystem

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"

	"github.com/lmorg/ttyphoon/utils/remote"
	"github.com/pkg/sftp"
)

// File is a seekable file on one filesystem.
type File interface {
	io.Reader
	io.Writer
	io.ReaderAt
	io.WriterAt
	io.Seeker
	io.Closer
	Stat() (fs.FileInfo, error)
	Chmod(fs.FileMode) error
	Truncate(int64) error
}

// Filesystem binds operations to one local or remote location. Paths are
// interpreted by that location; Rename cannot move between locations.
// Newly created files and directories use the server or process defaults and
// umask. OpenFile and Mkdir do not promise a caller-specified creation mode.
type Filesystem interface {
	OpenFile(name string, flag int) (File, error)
	ReadDir(name string) ([]fs.DirEntry, error)
	Stat(name string) (fs.FileInfo, error)
	Lstat(name string) (fs.FileInfo, error)
	Mkdir(name string) error
	MkdirAll(name string) error
	Remove(name string) error
	Rename(oldname, newname string) error
	Readlink(name string) (string, error)
	Close() error
}

type local struct{}

// Local returns a filesystem on the application host.
func Local() Filesystem { return local{} }

func (local) OpenFile(name string, flag int) (File, error) {
	return os.OpenFile(name, flag, 0666)
}
func (local) ReadDir(name string) ([]fs.DirEntry, error) { return os.ReadDir(name) }
func (local) Stat(name string) (fs.FileInfo, error)      { return os.Stat(name) }
func (local) Lstat(name string) (fs.FileInfo, error)     { return os.Lstat(name) }
func (local) Mkdir(name string) error                    { return os.Mkdir(name, 0777) }
func (local) MkdirAll(name string) error                 { return os.MkdirAll(name, 0777) }
func (local) Remove(name string) error                   { return os.Remove(name) }
func (local) Rename(oldname, newname string) error       { return os.Rename(oldname, newname) }
func (local) Readlink(name string) (string, error)       { return os.Readlink(name) }
func (local) Close() error                               { return nil }

type sftpFS struct {
	client *sftp.Client
	closer io.Closer
}

// Remote opens an SFTP filesystem over an already approved SSH session.
func Remote(ctx context.Context, session *remote.Session) (Filesystem, error) {
	if session == nil {
		return nil, errors.New("SFTP filesystem requires an SSH session")
	}
	channel, err := session.OpenSFTP(ctx)
	if err != nil {
		return nil, err
	}
	return &sftpFS{client: channel.Client, closer: channel}, nil
}

func (s *sftpFS) OpenFile(name string, flag int) (File, error) {
	const supported = os.O_WRONLY | os.O_RDWR | os.O_APPEND | os.O_CREATE | os.O_EXCL | os.O_TRUNC
	if flag & ^supported != 0 || flag&(os.O_WRONLY|os.O_RDWR) == os.O_WRONLY|os.O_RDWR {
		return nil, fmt.Errorf("unsupported SFTP open flags: %#x", flag)
	}
	return s.client.OpenFile(name, flag)
}

func (s *sftpFS) ReadDir(name string) ([]fs.DirEntry, error) {
	files, err := s.client.ReadDir(name)
	if err != nil {
		return nil, err
	}
	entries := make([]fs.DirEntry, len(files))
	for i, info := range files {
		entries[i] = fs.FileInfoToDirEntry(info)
	}
	slices.SortFunc(entries, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	return entries, nil
}
func (s *sftpFS) Stat(name string) (fs.FileInfo, error)  { return s.client.Stat(name) }
func (s *sftpFS) Lstat(name string) (fs.FileInfo, error) { return s.client.Lstat(name) }
func (s *sftpFS) Mkdir(name string) error                { return s.client.Mkdir(name) }
func (s *sftpFS) MkdirAll(name string) error             { return s.client.MkdirAll(name) }
func (s *sftpFS) Remove(name string) error {
	info, err := s.client.Lstat(name)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return s.client.RemoveDirectory(name)
	}
	return s.client.Remove(name)
}

// Rename uses the server's standard SFTP rename semantics. In particular,
// a server may refuse to replace an existing destination.
func (s *sftpFS) Rename(oldname, newname string) error { return s.client.Rename(oldname, newname) }
func (s *sftpFS) Readlink(name string) (string, error) { return s.client.ReadLink(name) }
func (s *sftpFS) Close() error                         { return s.closer.Close() }
