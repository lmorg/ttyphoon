package mainwindow

import (
	"github.com/lmorg/ttyphoon/types"
	"github.com/lmorg/ttyphoon/window/frontend/browser"
	"github.com/wailsapp/wails/v3/pkg/application"
)

type wailsDesktopRuntime struct {
	app    *application.App
	window application.Window
}

func (runtime *wailsDesktopRuntime) Emit(event string, data ...any) {
	runtime.app.Event.Emit(event, data...)
}

func (runtime *wailsDesktopRuntime) OpenURL(url string) error {
	return runtime.app.Browser.OpenURL(url)
}

func (runtime *wailsDesktopRuntime) OpenURLInNewWindow(rawURL string) error {
	return browser.Open(runtime.app, rawURL)
}

func (runtime *wailsDesktopRuntime) OpenManagedURLWindow(rawURL string) (func(), error) {
	return browser.OpenManaged(runtime.app, rawURL)
}

func (runtime *wailsDesktopRuntime) ShowWindow() {
	runtime.window.Show()
	runtime.window.Focus()
}

func (runtime *wailsDesktopRuntime) HideWindow() {
	runtime.window.Hide()
}

func (runtime *wailsDesktopRuntime) SetWindowTitle(title string) {
	runtime.window.SetTitle(title)
}

func (runtime *wailsDesktopRuntime) SetWindowSize(width, height int) {
	runtime.window.SetSize(width, height)
}

func (runtime *wailsDesktopRuntime) SetAlwaysOnTop(alwaysOnTop bool) {
	runtime.window.SetAlwaysOnTop(alwaysOnTop)
}

func (runtime *wailsDesktopRuntime) SaveFileDialog(options types.SaveDialogOptions) (string, error) {
	dialogOptions := &application.SaveFileDialogOptions{
		Title:     options.Title,
		Directory: options.DefaultDirectory,
		Filename:  options.DefaultFilename,
	}
	for _, filter := range options.Filters {
		dialogOptions.Filters = append(dialogOptions.Filters, application.FileFilter{
			DisplayName: filter.DisplayName,
			Pattern:     filter.Pattern,
		})
	}
	dialog := runtime.app.Dialog.SaveFileWithOptions(dialogOptions)
	if runtime.window != nil {
		dialog.AttachToWindow(runtime.window)
	}
	return dialog.PromptForSingleSelection()
}

func (runtime *wailsDesktopRuntime) PrintWindow() error {
	return runtime.window.Print()
}
