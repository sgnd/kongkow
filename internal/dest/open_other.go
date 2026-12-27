//go:build !windows

package dest

import (
	"os"
	"syscall"
)

// openNew makes the file at path, which must not exist, and never
// follows a link there.
func openNew(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
}
