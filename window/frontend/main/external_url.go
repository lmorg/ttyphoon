package mainwindow

import (
	"log"

	"github.com/lmorg/ttyphoon/ai/mcp_client"
	"github.com/lmorg/ttyphoon/types"
	ttyphoon_url "github.com/lmorg/ttyphoon/utils/ttyphoon_url"
	renderwebkit "github.com/lmorg/ttyphoon/window/backend/renderer_webkit"
)

func (a *WApp) HandleExternalTTYphoonURL(raw string) {
	external, allowed, err := ttyphoon_url.IsAllowedExternalURL(raw)
	if err != nil {
		a.notifyExternalTTYphoonURLWarning("Malformed external ttyphoon URL is not allowed")
		log.Printf("[warn] external URL: %v", err)
		return
	}

	a.showExternalURLWindow()

	if allowed {
		if err := mcp_client.HandleExternalOAuthCallback(raw); err != nil {
			message := "External OAuth callback failed: " + err.Error()
			a.notifyExternalTTYphoonURLWarning(message)
			log.Printf("[warn] external URL: %s", message)
			return
		}
		log.Printf("[debug] external URL: received allowed OAuth callback path=%q", external.Path)
		return
	}

	message := "External ttyphoon action \"" + external.Action + "\" is not allowed"
	a.notifyExternalTTYphoonURLWarning(message)
	log.Printf("[warn] external URL: %s", message)
}

func (a *WApp) showExternalURLWindow() {
	a.setVisible(true)
	if a.mainWindow != nil {
		a.mainWindow.Restore()
		a.mainWindow.Focus()
		return
	}
	if a.ctx != nil {
		a.WindowShow()
	}
}

func (a *WApp) notifyExternalTTYphoonURLWarning(message string) {
	if renderer, ok := renderwebkit.CurrentRenderer(); ok {
		renderer.DisplayNotification(types.NOTIFY_WARN, message)
		return
	}
	log.Printf("[warn] external URL notification unavailable: %s", message)
}
