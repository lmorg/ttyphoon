package notes

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/lmorg/ttyphoon/config"
	"github.com/lmorg/ttyphoon/types"
	"github.com/lmorg/ttyphoon/utils/filesystem"
)

type FileContext struct {
	PathProjectRoot string `json:"projectRoot"`
	PathGlobalNotes string `json:"globalNotes"`
	PathUserNotes   string `json:"userNotes"`
	GroupName       string `json:"groupName"`
	RemoteLocation  string `json:"remoteLocation,omitempty"`
	RemoteHome      string `json:"remoteHome,omitempty"`
	RemoteHost      string `json:"remoteHost,omitempty"`
	RemoteIdentity  string `json:"remoteIdentity,omitempty"`
}

type ListFilesReturnT struct {
	PathProjectRoot string
	PathGlobalNotes string
	PathUserNotes   string
	GroupName       string // tmux window name (tab name)
	Files           []string
	Err             error
	Truncated       bool
	Entries         int
}

const MAX_FILES = 5_000

func ListFiles(ctx context.Context, renderer types.Renderer) *ListFilesReturnT {
	tile := renderer.ActiveTile()
	return ScanFiles(ctx, ResolveFileContext(tile))
}

func ResolveFileContext(tile types.Tile) FileContext {
	if tile == nil {
		return FileContext{}
	}
	return ResolveDirectoryContext(tile.Pwd(), tile.GroupName())
}

func ResolveDirectoryContext(pwd, group string) FileContext {
	global := DirGlobal()
	projectRoot := ""
	if pwd != "" {
		projectRoot = DirProjectRoot(pwd)
	}
	return FileContext{
		PathProjectRoot: projectRoot,
		PathGlobalNotes: global,
		PathUserNotes:   global + group + "/",
		GroupName:       group,
	}
}

func FileContextRoots(roots FileContext) []string {
	paths := []string{}
	seen := make(map[string]bool)
	pathsToIndex := []string{roots.PathUserNotes, roots.PathGlobalNotes}
	if roots.RemoteLocation == "" {
		pathsToIndex = append([]string{roots.PathProjectRoot}, pathsToIndex...)
	}
	for _, path := range pathsToIndex {
		root := indexRoot(path)
		if root != "" && !seen[root] {
			paths = append(paths, root)
			seen[root] = true
		}
	}
	return paths
}

func ScanFiles(ctx context.Context, roots FileContext) *ListFilesReturnT {
	if ctx == nil {
		ctx = context.Background()
	}
	ulf := &ListFilesReturnT{
		PathProjectRoot: roots.PathProjectRoot,
		PathGlobalNotes: roots.PathGlobalNotes,
		PathUserNotes:   roots.PathUserNotes,
		GroupName:       roots.GroupName,
	}
	if err := ctx.Err(); err != nil {
		ulf.Err = err
		return ulf
	}

	ulf.Files = append(ulf.Files, listFiles(ulf.PathGlobalNotes, "GLOBAL")...)
	ulf.Files = append(ulf.Files, listFiles(ulf.PathUserNotes, "NOTES")...)
	//files = append(files, listFiles(a.historyDir, "HISTORY")...)

	if roots.RemoteLocation != "" {
		ulf.Err = errors.New("remote project listing is not available yet")
		return ulf
	}
	if ulf.PathProjectRoot == "" {
		ulf.Err = ctx.Err()
		if ulf.Err != nil {
			ulf.Files = nil
		}
		return ulf
	}

	if config.Config.Notes.ExcludeDirectories[filepath.Base(ulf.PathProjectRoot)] {
		ulf.Entries = 1
		return ulf
	}
	result := ScanDirectoryTree(ctx, filesystem.Local(), ulf.PathProjectRoot, filepath.Join)
	ulf.Err, ulf.Truncated, ulf.Entries = result.Err, result.Truncated, result.Entries
	if result.Err != nil {
		ulf.Files = nil
		return ulf
	}
	for _, file := range result.Files {
		ulf.Files = append(ulf.Files, "$PROJECT"+string(filepath.Separator)+file)
	}

	return ulf
}
