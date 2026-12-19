//go:build linux

package main

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"os"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

const linuxAccessACL = "system.posix_acl_access"

func createPrivateConfigTemp(dir string) (*os.File, error) {
	temp, err := os.CreateTemp(dir, ".rhizome-config-*")
	if err != nil {
		return nil, err
	}
	if err := clearLinuxACL(temp); err != nil {
		return nil, cleanupPrivateConfigTemp(temp, err)
	}
	if err := temp.Chmod(0o600); err != nil {
		return nil, cleanupPrivateConfigTemp(temp, err)
	}
	return temp, nil
}

func captureConfigSecurity(file *os.File) (func(*os.File) error, error) {
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return nil, fmt.Errorf("file ownership is unavailable")
	}
	acl, err := readLinuxACL(file)
	if err != nil {
		return nil, err
	}
	policy, err := readLinuxSecurityAttributes(file)
	if err != nil {
		return nil, err
	}
	uid, gid := int(stat.Uid), int(stat.Gid)
	return func(temp *os.File) error {
		current, err := temp.Stat()
		if err != nil {
			return err
		}
		tempStat, ok := current.Sys().(*syscall.Stat_t)
		if !ok {
			return fmt.Errorf("temporary file ownership is unavailable")
		}
		if int(tempStat.Uid) != uid || int(tempStat.Gid) != gid {
			if err := temp.Chown(uid, gid); err != nil {
				return err
			}
		}
		if err := temp.Chmod(info.Mode().Perm()); err != nil {
			return err
		}
		if acl == nil {
			err = clearLinuxACL(temp)
		} else {
			err = unix.Fsetxattr(int(temp.Fd()), linuxAccessACL, acl, 0)
		}
		if err != nil {
			return err
		}
		currentACL, err := readLinuxACL(temp)
		if err != nil {
			return err
		}
		if !bytes.Equal(acl, currentACL) {
			return fmt.Errorf("cannot preserve config access-control list")
		}
		currentPolicy, err := readLinuxSecurityAttributes(temp)
		if err != nil {
			return err
		}
		if !maps.EqualFunc(policy, currentPolicy, bytes.Equal) {
			return fmt.Errorf("cannot preserve config security attributes")
		}
		return nil
	}, nil
}

func readLinuxACL(file *os.File) ([]byte, error) {
	size, err := unix.Fgetxattr(int(file.Fd()), linuxAccessACL, nil)
	if errors.Is(err, unix.ENODATA) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if size <= 0 || size > 1<<20 {
		return nil, fmt.Errorf("invalid access ACL size %d", size)
	}
	acl := make([]byte, size)
	n, err := unix.Fgetxattr(int(file.Fd()), linuxAccessACL, acl)
	if err != nil {
		return nil, err
	}
	return acl[:n], nil
}

func clearLinuxACL(file *os.File) error {
	err := unix.Fremovexattr(int(file.Fd()), linuxAccessACL)
	if errors.Is(err, unix.ENODATA) {
		return nil
	}
	return err
}

func readLinuxSecurityAttributes(file *os.File) (map[string][]byte, error) {
	fd := int(file.Fd())
	size, err := unix.Flistxattr(fd, nil)
	if err != nil {
		return nil, err
	}
	if size > 1<<20 {
		return nil, fmt.Errorf("security attribute list exceeds maximum size")
	}
	list := make([]byte, size)
	if size > 0 {
		n, err := unix.Flistxattr(fd, list)
		if err != nil {
			return nil, err
		}
		list = list[:n]
	}
	names := make(map[string]bool)
	for _, name := range strings.Split(string(list), "\x00") {
		if strings.HasPrefix(name, "security.") || name == "system.nfs4_acl" {
			names[name] = true
		}
	}
	result := make(map[string][]byte, len(names))
	for name := range names {
		size, err := unix.Fgetxattr(fd, name, nil)
		if err != nil {
			return nil, err
		}
		if size > 1<<20 {
			return nil, fmt.Errorf("security attribute %q exceeds maximum size", name)
		}
		value := make([]byte, size)
		if size > 0 {
			n, err := unix.Fgetxattr(fd, name, value)
			if err != nil {
				return nil, err
			}
			value = value[:n]
		}
		result[name] = value
	}
	return result, nil
}
