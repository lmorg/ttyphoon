package filesystem

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/lmorg/ttyphoon/utils/notes"
	"github.com/pkg/sftp"
)

func TestLocalAndSFTPFilesystems(t *testing.T) {
	tests := []struct {
		name string
		open func(t *testing.T) Filesystem
	}{
		{name: "local", open: func(*testing.T) Filesystem { return Local() }},
		{name: "sftp", open: func(t *testing.T) Filesystem {
			clientConn, serverConn := net.Pipe()
			server, err := sftp.NewServer(serverConn)
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan struct{})
			go func() {
				defer close(done)
				_ = server.Serve()
				_ = server.Close()
			}()
			client, err := sftp.NewClientPipe(clientConn, clientConn)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { <-done })
			return &sftpFS{client: client, closer: client}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			filesystem := tt.open(t)
			defer func() {
				if err := filesystem.Close(); err != nil {
					t.Errorf("close: %v", err)
				}
			}()
			root := t.TempDir()
			dir := filepath.Join(root, "nested", "directory")
			if err := filesystem.MkdirAll(dir); err != nil {
				t.Fatal(err)
			}
			if err := filesystem.Mkdir(filepath.Join(root, ".git")); err != nil {
				t.Fatal(err)
			}
			projectRoot, err := notes.RemoteProjectRoot(context.Background(), filesystem, dir, root)
			if err != nil || projectRoot != root {
				t.Fatalf("discover project root = %q, %v", projectRoot, err)
			}
			name := filepath.Join(dir, "binary")
			if tt.name == "sftp" {
				if _, err := filesystem.OpenFile(name, os.O_CREATE|os.O_SYNC|os.O_WRONLY); err == nil {
					t.Fatal("accepted unsupported synchronous SFTP writes")
				}
			}
			file, err := filesystem.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_EXCL)
			if err != nil {
				t.Fatal(err)
			}
			data := []byte{0, 1, 2, 255}
			if _, err := file.Write(data); err != nil {
				t.Fatal(err)
			}
			if err := file.Close(); err != nil {
				t.Fatal(err)
			}
			file, err = filesystem.OpenFile(name, os.O_RDONLY)
			if err != nil {
				t.Fatal(err)
			}
			got, err := io.ReadAll(file)
			if err != nil || !bytes.Equal(got, data) {
				t.Fatalf("read binary data %v: %v", got, err)
			}
			if err := file.Close(); err != nil {
				t.Fatal(err)
			}
			renamed := filepath.Join(dir, "renamed")
			if err := filesystem.Rename(name, renamed); err != nil {
				t.Fatal(err)
			}
			entries, err := filesystem.ReadDir(dir)
			if err != nil || len(entries) != 1 || entries[0].Name() != "renamed" {
				t.Fatalf("directory entries: %v, %v", entries, err)
			}
			link := filepath.Join(dir, "link")
			if err := os.Symlink(renamed, link); err != nil {
				t.Fatal(err)
			}
			target, err := filesystem.Readlink(link)
			if err != nil || target != renamed {
				t.Fatalf("readlink: %q, %v", target, err)
			}
			info, err := filesystem.Lstat(link)
			if err != nil || info.Mode()&fs.ModeSymlink == 0 {
				t.Fatalf("lstat symlink: %v, %v", info, err)
			}
			if err := filesystem.Remove(link); err != nil {
				t.Fatal(err)
			}
			if _, err := filesystem.Stat(renamed); err != nil {
				t.Fatalf("removing a symlink removed its target: %v", err)
			}
			if err := filesystem.Remove(renamed); err != nil {
				t.Fatal(err)
			}
			if _, err := filesystem.Stat(renamed); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("missing file error: %v", err)
			}
			if err := filesystem.Remove(dir); err != nil {
				t.Fatal(err)
			}
		})
	}
}
