//go:build darwin && !cgo

package printing

import (
	"context"
	"fmt"
	"unsafe"
)

func printWindow(_ context.Context, _ unsafe.Pointer) error {
	return fmt.Errorf("native macOS printing requires cgo")
}
