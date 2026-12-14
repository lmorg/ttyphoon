package mainwindow

import (
	"github.com/lmorg/ttyphoon/utils/printing"
	runtime "github.com/lmorg/ttyphoon/utils/wailsruntime"
)

func (a *WApp) WindowPrint() error {
	return printing.Print(a.ctx)
}

func (a *WApp) WindowPrintForWindow(windowID string) error {
	window, err := a.notesWindowForDialog(windowID)
	if err != nil {
		return err
	}
	ctx := runtime.WithRuntime(a.ctx, &wailsDesktopRuntime{app: a.wailsApp, window: window})
	return printing.PrintForWindow(ctx, window.NativeWindow())
}
