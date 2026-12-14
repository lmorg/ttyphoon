package printing

import (
	"context"
	"errors"
	"unsafe"
)

func Print(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return printWindow(ctx, nil)
}

func PrintForWindow(ctx context.Context, nativeWindow unsafe.Pointer) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if nativeWindow == nil {
		return errors.New("printing requires an available native window")
	}
	return printWindow(ctx, nativeWindow)
}
