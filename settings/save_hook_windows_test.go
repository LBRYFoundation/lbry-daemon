//go:build windows && amd64

package settings

import (
	"os"
	"syscall"
	"unsafe"
)

const codePatchingSupported = true
const supportsProtectedHandle = true

// patchCode temporarily replaces the machine code at target and returns a function that restores it.
func patchCode(target uintptr, replacement []byte) func() {
	original := append([]byte(nil), unsafe.Slice((*byte)(unsafe.Pointer(target)), len(replacement))...)
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	virtualProtect := kernel32.NewProc("VirtualProtect")
	flushInstructionCache := kernel32.NewProc("FlushInstructionCache")
	var oldProtect uint32
	ok, _, _ := virtualProtect.Call(target, uintptr(len(replacement)), 0x40, uintptr(unsafe.Pointer(&oldProtect)))
	if ok == 0 {
		return nil
	}
	copy(unsafe.Slice((*byte)(unsafe.Pointer(target)), len(replacement)), replacement)
	flushInstructionCache.Call(^uintptr(0), target, uintptr(len(replacement)))
	return func() {
		var ignored uint32
		ok, _, _ := virtualProtect.Call(target, uintptr(len(replacement)), 0x40, uintptr(unsafe.Pointer(&ignored)))
		if ok == 0 {
			return
		}
		copy(unsafe.Slice((*byte)(unsafe.Pointer(target)), len(replacement)), original)
		flushInstructionCache.Call(^uintptr(0), target, uintptr(len(replacement)))
		virtualProtect.Call(target, uintptr(len(replacement)), uintptr(oldProtect), uintptr(unsafe.Pointer(&ignored)))
	}
}

// protectHandle marks a handle as protected from Close so Close fails while I/O still works.
// The returned function unprotects and closes the handle.
func protectHandle(f *os.File) func() {
	handle := f.Fd()
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	setHandleInformation := kernel32.NewProc("SetHandleInformation")
	ok, _, _ := setHandleInformation.Call(handle, 2, 2)
	if ok == 0 {
		return nil
	}
	return func() {
		setHandleInformation.Call(handle, 2, 0)
		_ = syscall.CloseHandle(syscall.Handle(handle))
	}
}

func openWriteFailingFile(path string) (*os.File, error) {
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	handle, err := syscall.CreateFile(
		name,
		syscall.GENERIC_READ,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE,
		nil,
		syscall.CREATE_ALWAYS,
		syscall.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(handle), path), nil
}
