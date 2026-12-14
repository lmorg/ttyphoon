package window

import (
	"io/fs"
	"log"

	"github.com/lmorg/ttyphoon/app"
	"github.com/lmorg/ttyphoon/utils/about"
	ttyphoon_url "github.com/lmorg/ttyphoon/utils/ttyphoon_url"
	"github.com/lmorg/ttyphoon/window/frontend/browser"
	mainwindow "github.com/lmorg/ttyphoon/window/frontend/main"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

func StartWails(wailsAssets fs.FS, appIcon []byte) {
	if err := browser.InitializeUserAgent(); err != nil {
		panic(err)
	}
	wapp := mainwindow.NewWailsApp()
	wailsApp := application.New(application.Options{
		Name:        app.Name(),
		Description: app.TagLine(),
		Icon:        appIcon,
		Services:    []application.Service{application.NewService(wapp)},
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID: "com.lmorg.ttyphoon",
			OnSecondInstanceLaunch: func(data application.SecondInstanceData) {
				if raw, found := ttyphoon_url.FindExternalURL(data.Args); found {
					wapp.HandleExternalTTYphoonURL(raw)
				}
			},
		},
		Assets: application.AssetOptions{
			Handler: mainwindow.AssetHandler(wapp, application.AssetFileServerFS(wailsAssets)),
		},
		Linux:      application.LinuxOptions{ProgramName: app.Name()},
		Windows:    application.WindowsOptions{WndClass: app.Name()},
		OnShutdown: func() { mainwindow.Shutdown(wapp) },
	})
	wailsApp.Event.OnApplicationEvent(events.Common.ApplicationLaunchedWithUrl, func(event *application.ApplicationEvent) {
		raw := event.Context().URL()
		log.Printf("[debug] external URL: application launched with url=%q", raw)
		wapp.HandleExternalTTYphoonURL(raw)
	})

	menu := application.NewMenu()
	appMenu := menu.AddSubmenu(app.Name())
	appMenu.Add("About " + app.Name()).OnClick(func(*application.Context) {
		wapp.WindowShow()
		wailsApp.Event.Emit("showMarkdownModal", map[string]string{
			"id":       "about",
			"markdown": about.Markdown(),
		})
	})
	appMenu.AddSeparator()
	appMenu.AddRole(application.Quit)

	menu.AddRole(application.EditMenu)
	wailsApp.Menu.SetApplicationMenu(menu)

	mainwindow.NewWindow(wailsApp, wapp)
	if err := wailsApp.Run(); err != nil {
		panic(err)
	}
}
