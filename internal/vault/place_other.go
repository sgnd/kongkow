//go:build !windows

package vault

import (
	"os"
	"path/filepath"
)

// placeFile gives the file tmp, already flushed to disk, the name path, and
// flushes the folder so the new name is on disk too.
func placeFile(tmp, path string) error {
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	return syncDir(filepath.Dir(path))
}

func syncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}
