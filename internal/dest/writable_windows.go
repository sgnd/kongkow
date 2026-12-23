package dest

import "os"

// canMakeIn says whether this user may make a folder in dir. Windows
// folder rights are access lists, which Go does not read; this checks the
// read-only attribute, and a publish that is refused still says why.
func canMakeIn(dir string) bool {
	fi, err := os.Stat(dir)
	return err == nil && fi.Mode().Perm()&0o200 != 0
}
