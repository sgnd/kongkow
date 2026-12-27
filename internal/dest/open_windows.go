//go:build windows

package dest

import (
	"errors"
	"io/fs"
	"os"
)

// openNew makes the file at path, which must not exist, and refuses a
// reparse point (a link) there.
func openNew(path string) (*os.File, error) {
	if fi, err := os.Lstat(path); err == nil {
		if fi.Mode()&(fs.ModeSymlink|fs.ModeIrregular) != 0 {
			return nil, errors.New("the path is a link")
		}
		return nil, os.ErrExist
	}
	return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
}
