//go:build linux

package connect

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

func verifyConfigDirectory(dir *os.File) error {
	var stat unix.Stat_t
	if err := unix.Fstat(int(dir.Fd()), &stat); err != nil {
		return err
	}
	if stat.Mode&0o022 != 0 || stat.Uid != uint32(os.Geteuid()) {
		return errors.New("config directory must be owned by the current user and not writable by others")
	}
	var fs unix.Statfs_t
	if err := unix.Fstatfs(int(dir.Fd()), &fs); err != nil {
		return err
	}
	switch uint64(fs.Type) {
	case unix.EXT4_SUPER_MAGIC, unix.XFS_SUPER_MAGIC, unix.BTRFS_SUPER_MAGIC, unix.TMPFS_MAGIC, unix.OVERLAYFS_SUPER_MAGIC:
	default:
		return errors.New("config directory filesystem does not support verified security semantics")
	}
	attributes, err := readLinuxSecurityAttributes(dir)
	if err != nil {
		return err
	}
	if _, ok := attributes["system.nfs4_acl"]; ok {
		return errors.New("config directory uses unsupported NFSv4 access controls")
	}
	return nil
}

func makePrivateConfigDirectory(parent int, name string) (*os.File, error) {
	if err := unix.Mkdirat(parent, name, 0o700); err != nil {
		return nil, err
	}
	fd, err := unix.Openat(parent, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, errors.Join(err, errors.New("created config staging directory may remain"))
	}
	return os.NewFile(uintptr(fd), name), nil
}

func verifyPrivateConfigDirectory(dir *os.File) error {
	var stat unix.Stat_t
	if err := unix.Fstat(int(dir.Fd()), &stat); err != nil {
		return err
	}
	if stat.Uid != uint32(os.Geteuid()) || stat.Mode&0o777 != 0o700 {
		return errors.New("config staging directory is not private")
	}
	if err := clearLinuxACL(dir); err != nil {
		return err
	}
	if err := unix.Fremovexattr(int(dir.Fd()), "system.posix_acl_default"); err != nil && !errors.Is(err, unix.ENODATA) {
		return err
	}
	return nil
}

func createPrivateConfigFile(dir int, name string) (*os.File, error) {
	fd, err := unix.Openat(dir, name, unix.O_RDWR|unix.O_CREAT|unix.O_EXCL|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), name)
	if err := clearLinuxACL(file); err != nil {
		return nil, errors.Join(err, unlinkOpenedConfigEntry(dir, name, fd, 0), file.Close())
	}
	return file, nil
}

func publishConfigFile(stageDir int, stageName string, parent int, name string, existing bool) error {
	if existing {
		return unix.Renameat(stageDir, stageName, parent, name)
	}
	return unix.Renameat2(stageDir, stageName, parent, name, unix.RENAME_NOREPLACE)
}

func setNewConfigSecurity(temp *os.File) error {
	return temp.Chmod(0o600)
}

func captureConfigSecurity(file *os.File) (configSecurity, error) {
	info, err := file.Stat()
	if err != nil {
		return configSecurity{}, err
	}
	if info.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0 {
		return configSecurity{}, errors.New("cannot preserve special config permission bits")
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return configSecurity{}, fmt.Errorf("file ownership is unavailable")
	}
	acl, err := readLinuxACL(file)
	if err != nil {
		return configSecurity{}, err
	}
	policy, err := readLinuxSecurityAttributes(file)
	if err != nil {
		return configSecurity{}, err
	}
	uid, gid := int(stat.Uid), int(stat.Gid)
	restore := func(temp *os.File) error {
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
		if err := temp.Chmod(0o600); err != nil {
			return err
		}
		currentPolicy, err := readLinuxSecurityAttributes(temp)
		if err != nil {
			return err
		}
		if !maps.EqualFunc(policy, currentPolicy, bytes.Equal) {
			return fmt.Errorf("cannot preserve config security attributes")
		}
		if acl == nil {
			err = temp.Chmod(info.Mode().Perm())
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
		currentInfo, err := temp.Stat()
		if err != nil {
			return err
		}
		if currentInfo.Mode().Perm() != info.Mode().Perm() {
			return fmt.Errorf("cannot preserve config permissions")
		}
		return nil
	}
	verify := func() error {
		current, err := file.Stat()
		if err != nil {
			return err
		}
		currentStat, ok := current.Sys().(*syscall.Stat_t)
		if !ok || int(currentStat.Uid) != uid || int(currentStat.Gid) != gid || current.Mode() != info.Mode() {
			return errors.New("config ownership or permissions changed during update")
		}
		currentACL, err := readLinuxACL(file)
		if err != nil {
			return err
		}
		currentPolicy, err := readLinuxSecurityAttributes(file)
		if err != nil {
			return err
		}
		if !bytes.Equal(acl, currentACL) || !maps.EqualFunc(policy, currentPolicy, bytes.Equal) {
			return errors.New("config security changed during update")
		}
		return nil
	}
	return configSecurity{restore: restore, verify: verify}, nil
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
	return readUnixSecurityAttributes(file, func(name string) bool {
		return strings.HasPrefix(name, "security.") || name == "system.nfs4_acl"
	})
}
