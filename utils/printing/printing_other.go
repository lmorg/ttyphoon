//go:build !darwin

package printing

import (
	"context"
	"unsafe"

	runtime "github.com/lmorg/ttyphoon/utils/wailsruntime"
)

func printWindow(ctx context.Context, _ unsafe.Pointer) error {
	return runtime.WindowPrint(ctx)
}
