//go:build linux || darwin

package runtime

import "golang.org/x/sys/unix"

func checkDatabaseWritableAccess(path string) error {
	return unix.Faccessat(unix.AT_FDCWD, path, unix.W_OK, unix.AT_EACCESS)
}
