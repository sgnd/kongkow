//go:build !windows

package dest

import "syscall"

// canMakeIn says whether this user may make a folder in dir: write and
// search rights, asked of the system without writing anything.
func canMakeIn(dir string) bool {
	const wOK, xOK = 2, 1 // access(2) modes
	return syscall.Access(dir, wOK|xOK) == nil
}
