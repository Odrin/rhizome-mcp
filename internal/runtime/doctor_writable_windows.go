//go:build windows

package runtime

import (
	"errors"

	"golang.org/x/sys/windows"
)

func checkDatabaseWritableAccess(path string) error {
	pathp, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	attrs, err := windows.GetFileAttributes(pathp)
	if err != nil {
		return err
	}
	if attrs&windows.FILE_ATTRIBUTE_READONLY != 0 {
		return errors.New("database file is read-only")
	}
	return nil
}
