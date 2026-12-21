//go:build windows

package vault

import (
	"os"

	"golang.org/x/sys/windows"
)

// placeFile gives the file tmp, already flushed to disk, the name path.
// Windows cannot flush a folder: a folder opens only for reading, and
// FlushFileBuffers refuses a handle opened for reading ("Access is
// denied"). MoveFileEx with MOVEFILE_WRITE_THROUGH returns only once the
// new name is on disk, which is what the folder flush gives elsewhere.
//
// shortcut: a path longer than MAX_PATH fails here where os.Rename would
// add the \\?\ prefix; revisit if kongkow's data folder may be that deep.
func placeFile(tmp, path string) error {
	from, err := windows.UTF16PtrFromString(tmp)
	if err != nil {
		return &os.LinkError{Op: "rename", Old: tmp, New: path, Err: err}
	}
	to, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return &os.LinkError{Op: "rename", Old: tmp, New: path, Err: err}
	}
	if err := windows.MoveFileEx(from, to, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH); err != nil {
		return &os.LinkError{Op: "rename", Old: tmp, New: path, Err: err}
	}
	return nil
}
