//go:build linux && amd64

package settings

import (
	"os"
	"syscall"
	"unsafe"
)

const codePatchingSupported = true
const supportsProtectedHandle = false

// patchCode temporarily replaces the machine code at target and returns a function that restores it.
func patchCode(target uintptr, replacement []byte) func() {
	pageSize := uintptr(os.Getpagesize())
	page := target & ^(pageSize - 1)
	length := int(target + uintptr(len(replacement)) - page)
	memory := unsafe.Slice((*byte)(unsafe.Pointer(page)), length)
	original := append([]byte(nil), memory...)
	if err := syscall.Mprotect(memory, syscall.PROT_READ|syscall.PROT_WRITE|syscall.PROT_EXEC); err != nil {
		return nil
	}
	copy(memory[target-page:], replacement)
	return func() {
		restore := unsafe.Slice((*byte)(unsafe.Pointer(page)), length)
		if err := syscall.Mprotect(restore, syscall.PROT_READ|syscall.PROT_WRITE|syscall.PROT_EXEC); err != nil {
			return
		}
		copy(restore, original)
		_ = syscall.Mprotect(restore, syscall.PROT_READ|syscall.PROT_EXEC)
	}
}

func protectHandle(*os.File) func() { return nil }

func openWriteFailingFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|os.O_CREATE, 0o600)
}
