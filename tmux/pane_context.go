package tmux

import (
	"fmt"
	"maps"

	"github.com/lmorg/ttyphoon/utils/cache"
)

var cachedPaneEnvVars = [...]string{"SSH_AGENT_PID", "SSH_AUTH_SOCK"}

func (info *paneInfo) contextCacheKey() string {
	if info.Socket == "" || info.ServerStart == "" || info.ServerStart == "0" || info.Id == "" || info.PanePid == "" || info.PanePid == "0" {
		return ""
	}
	return fmt.Sprintf("%q:%q:%q:%q", info.Socket, info.ServerStart, info.Id, info.PanePid)
}

func (pane *PaneT) ReportWorkingDirectory(pwd string) {
	if pane.contextKey == "" {
		return
	}
	key := pane.contextKey + ":pwd"
	var previous string
	if cache.Read(cache.NS_TMUX_PANE_CONTEXT, key, &previous) && previous == pwd {
		return
	}
	cache.Write(cache.NS_TMUX_PANE_CONTEXT, key, pwd, cache.Days(365))
}

func (pane *PaneT) ReportEnvironment(environment map[string]string) {
	selected := make(map[string]string, len(cachedPaneEnvVars))
	for _, name := range cachedPaneEnvVars {
		if value, ok := environment[name]; ok {
			selected[name] = value
		}
	}

	if pane.contextKey == "" {
		return
	}
	key := pane.contextKey + ":env"
	var previous map[string]string
	if cache.Read(cache.NS_TMUX_PANE_CONTEXT, key, &previous) && maps.Equal(previous, selected) {
		return
	}
	cache.Write(cache.NS_TMUX_PANE_CONTEXT, key, selected, cache.Days(365))
}
