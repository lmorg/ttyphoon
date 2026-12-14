package filetools

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/adrg/xdg"
	"github.com/lmorg/ttyphoon/ai/agent/aitypes"
	"github.com/lmorg/ttyphoon/app"
	"github.com/lmorg/ttyphoon/config"
	"github.com/lmorg/ttyphoon/utils/filesystem"
)

type aiRemoteMappedFS struct {
	filesystem.Filesystem
	root string
}

func loadFilesystemToolTestConfig(t *testing.T, contents string) {
	t.Helper()
	previousDirs := xdg.ConfigDirs
	xdg.ConfigDirs = []string{t.TempDir()}
	t.Cleanup(func() {
		xdg.ConfigDirs = previousDirs
		if err := config.LoadConfig(); err != nil {
			t.Errorf("restore configuration: %v", err)
		}
	})
	dir := filepath.Join(xdg.ConfigDirs[0], app.DirName)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "test.yaml"), []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	if err := config.LoadConfig(); err != nil {
		t.Fatal(err)
	}
}

func TestFilesystemToolsHonorConfiguredTraversalAndSearchLimits(t *testing.T) {
	t.Run("entry limits", func(t *testing.T) {
		loadFilesystemToolTestConfig(t, "AI:\n  Directory:\n    MaxEntries: 1\n  Search:\n    MaxEntries: 1\n")
		root := t.TempDir()
		for _, name := range []string{"a.txt", "b.txt"} {
			if err := os.WriteFile(filepath.Join(root, name), []byte("needle"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		agt := &directoryTestAgent{pathTestAgent: pathTestAgent{projectRoot: root}, renderer: directoryTestRenderer{}}
		if _, err := (&Directory{agent: agt}).CallStructured(context.Background(), &directoryInputT{}); err == nil || !strings.Contains(err.Error(), "entry limit") {
			t.Fatalf("directory ignored configured entry limit: %v", err)
		}
		if got := (&Grep{agent: agt}).newSearch(context.Background(), &grepInputT{Query: "needle"}); !strings.Contains(got.Error, "entry limit") {
			t.Fatalf("search ignored configured entry limit: %+v", got)
		}
	})
	for _, test := range []struct {
		name, contents, expected string
		fileMB                   int
	}{
		{"file size", strings.Repeat("needle\n", (1<<20)/7+1), "exceeds the 1 MiB limit", 1},
		{"line size", strings.Repeat("x", (1<<20)+1), "token too long", 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			loadFilesystemToolTestConfig(t, fmt.Sprintf("AI:\n  Search:\n    MaxFileSizeMB: %d\n    MaxLineSizeMB: 1\n", test.fileMB))
			root := t.TempDir()
			if err := os.WriteFile(filepath.Join(root, "large.txt"), []byte(test.contents), 0600); err != nil {
				t.Fatal(err)
			}
			got := (&Grep{agent: &pathTestAgent{projectRoot: root}}).newSearch(context.Background(), &grepInputT{Query: "needle"})
			if !strings.Contains(got.Error, test.expected) {
				t.Fatalf("configured %s limit ignored: %+v", test.name, got)
			}
		})
	}
}

type changingWorkspaceAgent struct {
	directoryTestAgent
	calls   int
	provide func(int) (*aitypes.WorkspaceContext, error)
}

func (a *changingWorkspaceAgent) WorkspaceContext(context.Context) (*aitypes.WorkspaceContext, error) {
	a.calls++
	return a.provide(a.calls)
}

func TestRemoteFileOperationsCaptureOneWorkspace(t *testing.T) {
	for _, operation := range []string{"read", "write", "rename"} {
		t.Run(operation, func(t *testing.T) {
			firstFS := aiRemoteMappedFS{Filesystem: filesystem.Local(), root: t.TempDir()}
			secondFS := aiRemoteMappedFS{Filesystem: filesystem.Local(), root: t.TempDir()}
			for _, name := range []string{"a.txt", "b.txt"} {
				if err := workspaceWriteFile(&aitypes.WorkspaceContext{Filesystem: firstFS, Remote: true}, "/project/"+name, []byte("first host")); err != nil {
					t.Fatal(err)
				}
			}
			agt := &changingWorkspaceAgent{
				directoryTestAgent: directoryTestAgent{renderer: directoryTestRenderer{}},
				provide: func(call int) (*aitypes.WorkspaceContext, error) {
					fs, location := firstFS, "first"
					if call > 1 {
						fs, location = secondFS, "second"
					}
					return &aitypes.WorkspaceContext{Filesystem: fs, ProjectRoot: "/project", Remote: true, Location: location}, nil
				},
			}
			var output string
			var err error
			switch operation {
			case "read":
				output, err = (&ReadFiles{agent: agt}).callRequest(context.Background(), &readFilesInputT{
					Files: []readFileInputT{{Path: "a.txt"}, {Path: "b.txt"}},
				})
				if strings.Count(output, "first host") != 2 {
					t.Fatalf("read switched hosts: %q", output)
				}
			case "write":
				output, err = (&Write{agent: agt}).writeFiles(context.Background(), "-- c.txt --\nc\n-- d.txt --\nd\n")
				for _, name := range []string{"c.txt", "d.txt"} {
					if _, err := firstFS.Stat("/project/" + name); err != nil {
						t.Fatal(err)
					}
				}
			case "rename":
				output, err = (&RenamePath{agent: agt}).renameContext(context.Background(), "a.txt", "new/a.txt")
				if _, err := firstFS.Stat("/project/new/a.txt"); err != nil {
					t.Fatal(err)
				}
			}
			if err != nil || strings.Contains(output, "ERROR") || agt.calls != 1 {
				t.Fatalf("operation=%s, output=%q, error=%v, workspace calls=%d", operation, output, err, agt.calls)
			}
		})
	}
}

func TestWorkspaceResolutionNeverFallsBackToLocalOnProviderFailure(t *testing.T) {
	root := t.TempDir()
	agt := &changingWorkspaceAgent{
		directoryTestAgent: directoryTestAgent{pathTestAgent: pathTestAgent{projectRoot: root}},
		provide:            func(int) (*aitypes.WorkspaceContext, error) { return nil, errors.New("remote offline") },
	}
	if _, err := resolveWorkspacePath(agt, "private.txt"); err == nil || !strings.Contains(err.Error(), "remote offline") {
		t.Fatalf("workspace resolution fell back to local: %v", err)
	}
	if _, err := resolveAnyPath(agt, filepath.Join(root, "private.txt")); err == nil {
		t.Fatal("unrestricted resolver ignored provider failure")
	}
}

func TestRemotePathChecksRootAndSymlinkAncestors(t *testing.T) {
	fs := aiRemoteMappedFS{Filesystem: filesystem.Local(), root: t.TempDir()}
	workspace := &aitypes.WorkspaceContext{Filesystem: fs, ProjectRoot: "/", Remote: true}
	if got, err := resolveCapturedWorkspacePath(workspace, "/new/file.txt"); err != nil || got != "/new/file.txt" {
		t.Fatalf("filesystem-root project rejected valid path: %q, %v", got, err)
	}
	if err := os.Symlink(t.TempDir(), fs.mapPath("/link")); err != nil {
		t.Fatal(err)
	}
	workspace.ProjectRoot = "/link/project"
	if _, err := resolveCapturedWorkspacePath(workspace, "private.txt"); err == nil {
		t.Fatal("symlink ancestor of project was accepted")
	}
}

func TestRemoteMutationsRefuseProjectRootAndDirectorySelfMove(t *testing.T) {
	files := aiRemoteMappedFS{Filesystem: filesystem.Local(), root: t.TempDir()}
	if err := files.MkdirAll("/folder"); err != nil {
		t.Fatal(err)
	}
	agt := &directoryTestAgent{
		pathTestAgent: pathTestAgent{workspace: &aitypes.WorkspaceContext{
			Filesystem: files, ProjectRoot: "/", Remote: true, Location: "remote",
		}},
		renderer: directoryTestRenderer{},
	}
	if result, err := (&DeleteDirectory{agent: agt}).remove("/"); err != nil || !strings.Contains(result, "project root") {
		t.Fatalf("delete remote root = %q, %v", result, err)
	}
	rename := &RenamePath{agent: agt}
	if result, err := rename.renameContext(context.Background(), "/", "/elsewhere"); err != nil || !strings.Contains(result, "project root") {
		t.Fatalf("rename remote root = %q, %v", result, err)
	}
	if result, err := rename.renameContext(context.Background(), "/folder", "/folder/new"); err != nil || !strings.Contains(result, "into itself") {
		t.Fatalf("remote directory self-move = %q, %v", result, err)
	}
	if _, err := files.Stat("/folder"); err != nil {
		t.Fatalf("refused move changed source: %v", err)
	}
	if _, err := files.Stat("/folder/new"); !os.IsNotExist(err) {
		t.Fatalf("refused move created destination: %v", err)
	}
}

func (f aiRemoteMappedFS) mapPath(name string) string {
	return filepath.Join(f.root, strings.TrimPrefix(name, "/"))
}
func (f aiRemoteMappedFS) OpenFile(name string, flag int) (filesystem.File, error) {
	return f.Filesystem.OpenFile(f.mapPath(name), flag)
}
func (f aiRemoteMappedFS) ReadDir(name string) ([]fs.DirEntry, error) {
	return f.Filesystem.ReadDir(f.mapPath(name))
}
func (f aiRemoteMappedFS) Stat(name string) (fs.FileInfo, error) {
	return f.Filesystem.Stat(f.mapPath(name))
}
func (f aiRemoteMappedFS) Lstat(name string) (fs.FileInfo, error) {
	return f.Filesystem.Lstat(f.mapPath(name))
}
func (f aiRemoteMappedFS) MkdirAll(name string) error {
	return f.Filesystem.MkdirAll(f.mapPath(name))
}
func (f aiRemoteMappedFS) Remove(name string) error {
	return f.Filesystem.Remove(f.mapPath(name))
}
func (f aiRemoteMappedFS) Rename(oldName, newName string) error {
	return f.Filesystem.Rename(f.mapPath(oldName), f.mapPath(newName))
}

func TestRemoteAIFileToolsUseRemoteFilesystem(t *testing.T) {
	localRoot := t.TempDir()
	remoteFS := aiRemoteMappedFS{Filesystem: filesystem.Local(), root: localRoot}
	workspace := &aitypes.WorkspaceContext{
		Filesystem: remoteFS, ProjectRoot: "/project", Location: "remote-one", Remote: true,
	}
	agt := &directoryTestAgent{
		pathTestAgent: pathTestAgent{projectRoot: "/project", workspace: workspace},
		renderer:      directoryTestRenderer{},
	}

	writeTool := &Write{agent: agt, enabled: true}
	output, err := writeTool.writeFiles(context.Background(), "-- remote.txt --\nremote contents\n")
	if err != nil || strings.Contains(output, "ERROR") {
		t.Fatalf("remote write = %q, %v", output, err)
	}
	readTool := &ReadFiles{agent: agt, enabled: true}
	readOutput, err := readTool.callRequest(context.Background(), &readFilesInputT{Files: []readFileInputT{{Path: "remote.txt"}}})
	if err != nil || !strings.Contains(readOutput, "remote contents") {
		t.Fatalf("remote read = %q, %v", readOutput, err)
	}
	directoryTool := &Directory{agent: agt, enabled: true}
	listOutput, err := directoryTool.CallStructured(context.Background(), &directoryInputT{})
	if err != nil || !strings.Contains(listOutput, "remote.txt") {
		t.Fatalf("remote directory = %q, %v", listOutput, err)
	}
	grepTool := &Grep{agent: agt, enabled: true}
	searchOutput, err := grepTool.CallStructured(context.Background(), &grepInputT{Query: "remote", Options: grepOptionsInputT{}})
	if err != nil || !strings.Contains(searchOutput, "remote.txt") {
		t.Fatalf("remote grep = %q, %v", searchOutput, err)
	}
	deleteTool := &DeleteFile{agent: agt, enabled: true}
	output, err = deleteTool.removeContext(context.Background(), "remote.txt")
	if err != nil || strings.Contains(output, "ERROR") {
		t.Fatalf("remote delete = %q, %v", output, err)
	}

	patchTool := &PatchFile{agent: agt, enabled: true}
	output, err = patchTool.apply(context.Background(), &patchInputT{
		File: "patch.txt", Edits: []patchEditT{{Old: "before", New: "after"}},
	})
	if err != nil || !strings.Contains(output, "ERROR") {
		t.Fatalf("remote patch missing-file result = %q, %v", output, err)
	}
	writeTool = &Write{agent: agt, enabled: true}
	output, err = writeTool.writeFiles(context.Background(), "-- patch.txt --\nbefore\n")
	if err != nil || strings.Contains(output, "ERROR") {
		t.Fatalf("prepare remote patch = %q, %v", output, err)
	}
	output, err = patchTool.apply(context.Background(), &patchInputT{
		File: "patch.txt", Edits: []patchEditT{{Old: "before", New: "after"}},
	})
	if err != nil || strings.Contains(output, "ERROR") {
		t.Fatalf("remote patch = %q, %v", output, err)
	}

	insertTool := &InsertLines{agent: agt, enabled: true}
	output, err = insertTool.apply(context.Background(), &insertLinesInputT{
		File: "patch.txt", Inserts: []insertT{{Line: 1, Text: "inserted"}},
	})
	if err != nil || strings.Contains(output, "ERROR") {
		t.Fatalf("remote insert = %q, %v", output, err)
	}

	createTool := &CreateDirectory{agent: agt, enabled: true}
	output, err = createTool.createContext(context.Background(), "nested/dir")
	if err != nil || strings.Contains(output, "ERROR") {
		t.Fatalf("remote create directory = %q, %v", output, err)
	}
	deleteDirTool := &DeleteDirectory{agent: agt, enabled: true}
	output, err = deleteDirTool.removeContext(context.Background(), "nested/dir")
	if err != nil || strings.Contains(output, "ERROR") {
		t.Fatalf("remote delete directory = %q, %v", output, err)
	}

	renameTool := &RenamePath{agent: agt, enabled: true}
	output, err = renameTool.renameContext(context.Background(), "patch.txt", "moved.txt")
	if err != nil || strings.Contains(output, "ERROR") {
		t.Fatalf("remote rename = %q, %v", output, err)
	}
}

func TestFilesystemManagementToolsDefaultEnabledAndRequireApproval(t *testing.T) {
	root := t.TempDir()
	agt := &directoryTestAgent{
		pathTestAgent: pathTestAgent{projectRoot: root},
		renderer:      directoryTestRenderer{},
	}
	tools := []aitypes.Tool{&CreateDirectory{}, &DeleteDirectory{}, &DeleteFile{}, &RenamePath{}}
	for _, prototype := range tools {
		tool, err := prototype.New(agt)
		if err != nil {
			t.Fatalf("%s.New(): %v", prototype.Name(), err)
		}
		if !tool.Enabled() {
			t.Errorf("%s is disabled by default", tool.Name())
		}
		permissions, ok := tool.(interface {
			DefaultPermissions() aitypes.DefaultPermissions
		})
		if !ok || permissions.DefaultPermissions().Invocation != "askPermission" {
			t.Errorf("%s does not require approval by default", tool.Name())
		}
	}
}

func TestCreateDirectoryCreatesNestedPathAndDescribesIt(t *testing.T) {
	root := t.TempDir()
	agt := &directoryTestAgent{
		pathTestAgent: pathTestAgent{projectRoot: root},
		renderer:      directoryTestRenderer{},
	}
	tool := &CreateDirectory{agent: agt, enabled: true}
	request := &createDirectoryInputT{Path: "nested/new"}
	description := tool.CallDescription(context.Background(), request)
	if !strings.Contains(description, "nested/new") || !strings.Contains(description, "will be created") {
		t.Fatalf("authorization description = %q", description)
	}
	result, err := tool.create(request.Path)
	if err != nil || strings.Contains(result, "ERROR") {
		t.Fatalf("create directory = %q, %v", result, err)
	}
	if info, err := os.Stat(filepath.Join(root, "nested", "new")); err != nil || !info.IsDir() {
		t.Fatalf("created directory status = %v, %v", info, err)
	}
}

func TestDeleteFileRemovesOnlyRegularFiles(t *testing.T) {
	root := t.TempDir()
	agt := &directoryTestAgent{
		pathTestAgent: pathTestAgent{projectRoot: root},
		renderer:      directoryTestRenderer{},
	}
	filename := filepath.Join(root, "delete-me.txt")
	if err := os.WriteFile(filename, []byte("contents"), 0600); err != nil {
		t.Fatal(err)
	}
	tool := &DeleteFile{agent: agt, enabled: true}
	result, err := tool.remove("delete-me.txt")
	if err != nil || strings.Contains(result, "ERROR") {
		t.Fatalf("delete file = %q, %v", result, err)
	}
	if _, err := os.Stat(filename); !os.IsNotExist(err) {
		t.Fatalf("file still exists or stat failed unexpectedly: %v", err)
	}
	result, err = tool.remove(".")
	if err != nil || !strings.Contains(result, "non-regular file") {
		t.Fatalf("directory delete-file attempt = %q, %v", result, err)
	}
}

func TestDeleteDirectoryRemovesEmptyOnlyAndProtectsProjectRoot(t *testing.T) {
	root := t.TempDir()
	agt := &directoryTestAgent{
		pathTestAgent: pathTestAgent{projectRoot: root},
		renderer:      directoryTestRenderer{},
	}
	tool := &DeleteDirectory{agent: agt, enabled: true}
	empty := filepath.Join(root, "empty")
	if err := os.Mkdir(empty, 0755); err != nil {
		t.Fatal(err)
	}
	description := tool.CallDescription(context.Background(), &deleteDirectoryInputT{Path: "empty"})
	if !strings.Contains(description, "must be empty") {
		t.Fatalf("authorization description = %q", description)
	}
	if result, err := tool.remove("empty"); err != nil || strings.Contains(result, "ERROR") {
		t.Fatalf("delete empty directory = %q, %v", result, err)
	}
	if _, err := os.Stat(empty); !os.IsNotExist(err) {
		t.Fatalf("empty directory remains or stat failed: %v", err)
	}

	nonEmpty := filepath.Join(root, "non-empty")
	if err := os.Mkdir(nonEmpty, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nonEmpty, "keep.txt"), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if result, err := tool.remove("non-empty"); err != nil || !strings.Contains(result, "only empty directories") {
		t.Fatalf("delete non-empty directory = %q, %v", result, err)
	}
	if result, err := tool.remove(root); err != nil || !strings.Contains(result, "project root") {
		t.Fatalf("delete project root = %q, %v", result, err)
	}
}

func TestRenamePathMovesFilesAndDirectoriesAndCreatesDestinationParents(t *testing.T) {
	root := t.TempDir()
	agt := &directoryTestAgent{
		pathTestAgent: pathTestAgent{projectRoot: root},
		renderer:      directoryTestRenderer{},
	}
	tool := &RenamePath{agent: agt, enabled: true}
	file := filepath.Join(root, "file.txt")
	if err := os.WriteFile(file, []byte("file data"), 0600); err != nil {
		t.Fatal(err)
	}
	description := tool.CallDescription(context.Background(), &renamePathInputT{Source: "file.txt", Destination: "new/nested/file.txt"})
	if !strings.Contains(description, "new/nested") || !strings.Contains(description, "will be created") {
		t.Fatalf("rename authorization description = %q", description)
	}
	result, err := tool.rename("file.txt", "new/nested/file.txt")
	if err != nil || strings.Contains(result, "ERROR") {
		t.Fatalf("rename file = %q, %v", result, err)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("source file remains after rename: %v", err)
	}
	if contents, err := os.ReadFile(filepath.Join(root, "new", "nested", "file.txt")); err != nil || string(contents) != "file data" {
		t.Fatalf("renamed file contents = %q, %v", contents, err)
	}

	directory := filepath.Join(root, "tree")
	if err := os.Mkdir(directory, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "keep.txt"), []byte("tree data"), 0600); err != nil {
		t.Fatal(err)
	}
	result, err = tool.rename("tree", "moved/tree")
	if err != nil || strings.Contains(result, "ERROR") {
		t.Fatalf("rename directory = %q, %v", result, err)
	}
	if contents, err := os.ReadFile(filepath.Join(root, "moved", "tree", "keep.txt")); err != nil || string(contents) != "tree data" {
		t.Fatalf("renamed directory contents = %q, %v", contents, err)
	}
}

func TestRenamePathRefusesExistingDestinationSymlinksProjectRootAndSelfMove(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	agt := &directoryTestAgent{
		pathTestAgent: pathTestAgent{projectRoot: root},
		renderer:      directoryTestRenderer{},
	}
	tool := &RenamePath{agent: agt, enabled: true}
	if err := os.WriteFile(filepath.Join(root, "source.txt"), []byte("source"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "target.txt"), []byte("target"), 0600); err != nil {
		t.Fatal(err)
	}
	if result, err := tool.rename("source.txt", "target.txt"); err != nil || !strings.Contains(result, "destination already exists") {
		t.Fatalf("existing destination rename = %q, %v", result, err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "outside-link")); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	if result, err := tool.rename("source.txt", "outside-link/new.txt"); err != nil || !strings.Contains(result, "outside the project root") {
		t.Fatalf("outside symlink destination rename = %q, %v", result, err)
	}
	if result, err := tool.rename(root, "renamed-root"); err != nil || !strings.Contains(result, "project root") {
		t.Fatalf("project root rename = %q, %v", result, err)
	}
	if err := os.Mkdir(filepath.Join(root, "tree"), 0755); err != nil {
		t.Fatal(err)
	}
	if result, err := tool.rename("tree", "tree/child/new-tree"); err != nil || !strings.Contains(result, "into itself") {
		t.Fatalf("directory self-move = %q, %v", result, err)
	}
}
