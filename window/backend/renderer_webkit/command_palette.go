package rendererwebkit

import (
	"context"
	"fmt"
	"time"

	"github.com/lmorg/ttyphoon/ai"
	"github.com/lmorg/ttyphoon/ai/agent"
	"github.com/lmorg/ttyphoon/ai/skills"
	"github.com/lmorg/ttyphoon/config"
	"github.com/lmorg/ttyphoon/hotkeys"
	"github.com/lmorg/ttyphoon/integrations"
	"github.com/lmorg/ttyphoon/types"
	"github.com/lmorg/ttyphoon/utils/file"
	"github.com/lmorg/ttyphoon/utils/notes"

	runtime "github.com/lmorg/ttyphoon/utils/wailsruntime"
)

type commandPaletteEvent struct {
	Title   string                 `json:"title"`
	Options []commandPaletteOption `json:"options"`
}

type commandPaletteOption struct {
	Title     string `json:"title"`
	Icon      rune   `json:"icon"`
	Separator bool   `json:"separator"`
}

func (wr *webkitRender) commandPaletteItems() []types.MenuItem {
	if wr.termWin == nil || wr.termWin.Active == nil {
		return nil
	}

	tile := wr.termWin.Active
	meta := agent.Get(tile.Id())

	menu := []types.MenuItem{
		{
			Title: "Application settings...",
			Fn:    wr.UpdateConfig,
			Icon:  0xf013,
		},
		{
			Title: fmt.Sprintf("Change theme (%s)...", config.Config.Terminal.ColorTheme),
			Fn:    wr.updateThemeMenu,
			Icon:  0xf53f,
		},
		{
			Title: "Bash integration (written to shell)",
			Fn:    func() { tile.GetTerm().Reply(integrations.Get("shell.bash")) },
			Icon:  0xf120,
		},
		{
			Title: "Zsh integration (written to shell)",
			Fn:    func() { tile.GetTerm().Reply(integrations.Get("shell.zsh")) },
			Icon:  0xf120,
		},
	}

	// Hotkeys:

	menu = append(menu, types.MenuItem{Title: types.MENU_SEPARATOR})
	for _, hk := range hotkeys.List() {
		if hk.Icon == 0 {
			continue
		}
		menu = append(menu, types.MenuItem{
			Title: hk.Description,
			Fn:    func() { hotkeys.KeyPressWithPrefix(hk.Prefix, hk.Hotkey) },
			Icon:  hk.Icon,
		})
	}

	// terminal tabs:

	menu = append(menu, types.MenuItem{Title: types.MENU_SEPARATOR})
	for _, tab := range wr.tmuxTabs() {
		menu = append(menu, types.MenuItem{
			Title: fmt.Sprintf("Switch to terminal tab: %s (%s)", tab.Name, tab.ID),
			Fn: func() {
				wr.ActivateTerminalPaneTab("__tmux__")
				_ = wr.tmux.SelectAndResizeWindow(tab.ID, wr.windowCells)
				hotkeys.TerminalFocus()
			},
			Icon: 0xf2d2,
		})
	}
	for _, tab := range wr.auxTerminalTabs {
		menu = append(menu, types.MenuItem{
			Title: fmt.Sprintf("Switch to terminal tab: %s", tab.Name),
			Fn:    func() { wr.ActivateTerminalPaneTab(tab.ID) },
			Icon:  0xf2d2,
		})
	}

	// Workspaces

	if len(config.Config.Workspaces.Terminals) > 0 {
		menu = append(menu, types.MenuItem{Title: types.MENU_SEPARATOR})
	}
	for name := range config.Config.Workspaces.Terminals {
		menu = append(menu, types.MenuItem{
			Title: "Start workspace: " + name,
			Fn:    func() { wr.tmux.WorkspaceStart(name) },
			Icon:  0xf5fc,
		})
	}

	// AI skills:

	projectRoot := ""
	if tile := wr.ActiveTile(); tile != nil {
		projectRoot = notes.DirProjectRoot(tile.Pwd())
	}
	skills := skills.ReadSkills(projectRoot)
	if len(skills) > 0 {
		menu = append(menu, types.MenuItem{Title: types.MENU_SEPARATOR})

		for _, skill := range skills {
			menu = append(menu, types.MenuItem{
				Title: fmt.Sprintf("AI Skill /%s: %s", skill.Name, skill.Description),
				Fn:    func() { askAiSkill(wr, skill) },
				Icon:  0xf544,
			})
		}
	}

	agt := agent.Get(tile.Id())
	if agt != nil {
		mcp := file.GetConfigFiles("mcp", ".json")
		if len(mcp) > 0 {
			menu = append(menu, types.MenuItem{Title: types.MENU_SEPARATOR})

			for i := range mcp {
				menu = append(menu, types.MenuItem{
					Title: fmt.Sprintf("MCP servers: %s", mcp[i]),
					Fn: func() {
						err := agt.StartServersFromJson(mcp[i])
						if err != nil {
							wr.DisplayNotification(types.NOTIFY_WARN, fmt.Sprintf("Cannot start MCP server from %s: %v", mcp[i], err))
						}
					},
					Icon: 0xf544,
				})
			}
		}
	}

	menu = append(menu, []types.MenuItem{
		{Title: types.MENU_SEPARATOR},
		{
			Title: fmt.Sprintf("AI: Change AI Model (%s %s)", meta.ServiceName(), meta.ModelName()),
			Fn:    func() { meta.SelectServiceModel(nil) },
			Icon:  0xe4f6,
		},
		{
			Title: "AI: Enable or disable specific AI tools...",
			Fn:    func() { meta.ChooseTools(nil) },
			Icon:  0xf7d9,
		},
		{
			Title: "AI: Start MCP servers...",
			Fn:    func() { meta.McpMenu(nil) },
			Icon:  0xf552,
		},
		{
			Title: "AI: Set Anthropic (Claude) API Key",
			Fn:    func() { ai.EnvAnthropic(wr, nil) },
			Icon:  0xf084,
		},
		{
			Title: "AI: Set OpenAI (ChatGPT) API Key",
			Fn:    func() { ai.EnvOpenAi(wr, nil) },
			Icon:  0xf084,
		},
	}...)

	// Notes document tabs and split views (ADR 0100 questions 14 and 17):

	menu = append(menu, types.MenuItem{Title: types.MENU_SEPARATOR})
	for _, command := range []struct{ title, name string }{
		{"Notes: Next tab (Cmd+Shift+])", "next"},
		{"Notes: Previous tab (Cmd+Shift+[)", "previous"},
		{"Notes: Close tab (Cmd+W)", "close"},
		{"Notes: Reopen closed tab (Cmd+Shift+T)", "reopen"},
		{"Notes: Split right (Cmd+\\)", "split-right"},
		{"Notes: Split down", "split-down"},
	} {
		menu = append(menu, types.MenuItem{
			Title: command.title,
			Fn: func() {
				runtime.EventsEmit(wr.wapp, "notesDocumentTabCommand", map[string]string{
					"windowID": "main",
					"command":  command.name,
				})
			},
			Icon: 0xf518,
		})
	}

	// Edit Files

	menu = append(menu, types.MenuItem{Title: types.MENU_SEPARATOR})
	timeout, _ := context.WithTimeout(context.Background(), 250*time.Millisecond)
	files := notes.ListFiles(timeout, wr).Files
	for i := range files {
		menu = append(menu, types.MenuItem{
			Title: "Edit: " + files[i],
			Fn:    func() { wr.NotesEditFile(files[i]) },
			Icon:  0xf044,
		})
	}

	return menu
}

// ShowCommandPalette emits the frontend event that opens the command palette UI
// with all available options. Frontend filtering is done locally.
func (wr *webkitRender) ShowCommandPalette() {
	if wr.wapp == nil {
		return
	}

	items := wr.commandPaletteItems()
	wr.SetCommandPaletteItems(items)

	options := make([]commandPaletteOption, 0, len(items))
	for i := range items {
		options = append(options, commandPaletteOption{
			Title:     items[i].Title,
			Icon:      items[i].Icon,
			Separator: items[i].Title == types.MENU_SEPARATOR,
		})
	}

	runtime.EventsEmit(wr.wapp, "commandPaletteOpen", commandPaletteEvent{
		Title:   "Command Palette",
		Options: options,
	})
}

// SetCommandPaletteItems caches the current item set so that highlight/select
// callbacks can reach the Go function closures (which are not serialisable).
func (wr *webkitRender) SetCommandPaletteItems(items []types.MenuItem) {
	wr.commandPalette = &contextMenuStub{items: items, renderer: wr}
}

// CommandPaletteSelect executes the item at index and clears the session.
func (wr *webkitRender) CommandPaletteSelect(index int) {
	if wr.commandPalette == nil {
		return
	}
	wr.commandPalette.Callback(index)
	wr.commandPalette = nil
}
