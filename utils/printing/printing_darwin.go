//go:build darwin && cgo

package printing

/*
#cgo CFLAGS: -fblocks
#cgo LDFLAGS: -framework Cocoa -framework WebKit
int ttyphoon_print_window(void *nativeWindow);
*/
import "C"

import (
	"context"
	"fmt"
	"unsafe"
)

func printWindow(_ context.Context, nativeWindow unsafe.Pointer) error {
	switch result := int(C.ttyphoon_print_window(nativeWindow)); result {
	case 0:
		return nil
	case 1:
		return fmt.Errorf("macOS printing requires an active application webview")
	case 2:
		return fmt.Errorf("native webview printing requires macOS 11 or later")
	default:
		return fmt.Errorf("could not start the native macOS print operation (code %d)", result)
	}
}
