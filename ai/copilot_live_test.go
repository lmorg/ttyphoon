package ai

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/adrg/xdg"
	"github.com/google/uuid"
	"github.com/lmorg/ttyphoon/ai/agent"
	"github.com/lmorg/ttyphoon/config"
	"github.com/lmorg/ttyphoon/types"
	"github.com/lmorg/ttyphoon/utils/file"
)

type copilotTestTile struct {
	types.Tile
	workspace string
}

func (tile copilotTestTile) Id() string          { return tile.workspace }
func (tile copilotTestTile) GroupName() string   { return tile.workspace }
func (tile copilotTestTile) GetTerm() types.Term { return copilotTestTerm{tile: tile} }

type copilotTestTerm struct {
	types.Term
	tile types.Tile
}

func (term copilotTestTerm) Tile() types.Tile { return term.tile }

type copilotTestRenderer struct{ types.Renderer }

func (copilotTestRenderer) ActiveTile() types.Tile { return copilotTestTile{workspace: "inactive"} }

func TestCopilotDefaultToolsLive(t *testing.T) {
	if os.Getenv("TTYPHOON_COPILOT_LIVE_TEST") != "1" {
		t.Skip("set TTYPHOON_COPILOT_LIVE_TEST=1 to run the authenticated SDK test")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	workspace := "copilot-test-" + uuid.NewString()
	dbPath := filepath.Join(file.DocumentsDir(home), "session."+workspace+".db")
	if _, err := os.Stat(dbPath); !os.IsNotExist(err) {
		t.Fatalf("test session path already exists or is inaccessible: %v", err)
	}
	t.Cleanup(func() {
		for _, path := range []string{dbPath, dbPath + "-wal", dbPath + "-shm"} {
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				t.Errorf("remove test session: %v", err)
			}
		}
	})
	oldDirs, oldFiles := xdg.ConfigDirs, config.Config.Ai.EnvFiles
	xdg.ConfigDirs, config.Config.Ai.EnvFiles = []string{t.TempDir()}, nil
	t.Cleanup(func() { xdg.ConfigDirs, config.Config.Ai.EnvFiles = oldDirs, oldFiles })

	services := config.Config.Ai.Services()
	const key = "copilot-live-test"
	previous, existed := services[key]
	services[key] = &config.AIServiceT{Label: key, Provider: agent.LLM_COPILOT, Models: []string{"auto"}, DefaultModel: "auto"}
	t.Cleanup(func() {
		if existed {
			services[key] = previous
		} else {
			delete(services, key)
		}
	})
	tile := copilotTestTile{workspace: workspace}
	agent.New(copilotTestRenderer{}, tile)
	owner := agent.Get(tile.Id())
	if err := owner.SetServiceModelFromSelection(key + ": auto"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	response, err := owner.RunLLMWithStream(ctx, "Without using tools, reply with only the word cobalt.", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.ToLower(response), "cobalt") {
		t.Fatalf("unexpected response: %q", response)
	}
}
