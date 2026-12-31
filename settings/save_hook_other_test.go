//go:build !((windows || linux) && amd64)

package settings

import "os"

const codePatchingSupported = false
const supportsProtectedHandle = false

func patchCode(uintptr, []byte) func() { return nil }
func protectHandle(*os.File) func()     { return nil }

func openWriteFailingFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|os.O_CREATE, 0o600)
}
