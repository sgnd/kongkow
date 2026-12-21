//go:build unix

package bypass

import (
	"syscall"

	"golang.org/x/sys/unix"
)

// bypassesUnix are ways past the rule that only a Unix build has; the test
// reads this file on every system but Windows.
func bypassesUnix(x string) {
	_, _, _ = syscall.Syscall(syscall.SYS_WRITE, 2, 0, 0)    // bypass
	_, _, _ = syscall.RawSyscall(syscall.SYS_WRITE, 2, 0, 0) // bypass
	_, _ = unix.Writev(2, [][]byte{[]byte(x)})               // bypass
	_, _ = unix.Write(2, []byte(x))                          // bypass
	_, _ = unix.Pwrite(2, []byte(x), 0)                      // bypass
}
