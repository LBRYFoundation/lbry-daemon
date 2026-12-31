//go:build windows

package stream

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"unsafe"
)

// Some Windows device paths can be opened but their handle cannot be stat'ed.
// Find one so that the Stat error branch in CreateFromFile can be exercised.
func TestCreateFromFileStatError(t *testing.T) {
	candidates := []string{
		`\\.\GLOBALROOT\Device\KsecDD`,
		`\\.\GLOBALROOT\Device\Beep`,
	}
	for _, path := range candidates {
		file, err := os.Open(path)
		if err != nil {
			continue
		}
		_, statErr := file.Stat()
		file.Close()
		if statErr == nil {
			continue
		}
		if _, err := CreateFromFile(path, nil, nil); err == nil {
			t.Errorf("CreateFromFile(%q) succeeded, want an error", path)
		}
		return
	}
	t.Skip("no openable device whose Stat fails on this Windows system")
}

var (
	procLockFileEx   = syscall.NewLazyDLL("kernel32.dll").NewProc("LockFileEx")
	procUnlockFileEx = syscall.NewLazyDLL("kernel32.dll").NewProc("UnlockFileEx")
)

// A mandatory byte-range lock makes ReadFile on another handle fail with a
// non-EOF error, exercising the read error branch in CreateFromFile.
func TestCreateFromFileReadError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "locked.bin")
	if err := os.WriteFile(path, []byte("hello world"), 0o600); err != nil {
		t.Fatal(err)
	}
	locker, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer locker.Close()

	var overlapped syscall.Overlapped
	r1, _, e1 := procLockFileEx.Call(
		locker.Fd(),
		uintptr(2), // LOCKFILE_EXCLUSIVE_LOCK
		0,
		^uintptr(0),
		^uintptr(0),
		uintptr(unsafe.Pointer(&overlapped)),
	)
	if r1 == 0 {
		t.Fatalf("LockFileEx: %v", e1)
	}
	defer procUnlockFileEx.Call(
		locker.Fd(),
		0,
		^uintptr(0),
		^uintptr(0),
		uintptr(unsafe.Pointer(&overlapped)),
	)

	if _, err := CreateFromFile(path, nil, nil); err == nil {
		t.Error("CreateFromFile read a locked file")
	}
}
