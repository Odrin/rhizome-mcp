//go:build darwin

package connect

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"maps"
	"os"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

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
	fsName := string(bytes.TrimRight(fs.Fstypename[:], "\x00"))
	if fs.Flags&unix.MNT_LOCAL == 0 || (fsName != "apfs" && fsName != "hfs") {
		return errors.New("config directory filesystem does not support verified security semantics")
	}
	security, err := readDarwinSecurity(dir)
	if err != nil {
		return err
	}
	ownership, err := readDarwinOwnership(dir)
	if err != nil {
		return err
	}
	return verifyDarwinDirectoryACL(security, ownership[:16], false)
}

func verifyDarwinDirectoryACL(security, owner []byte, private bool) error {
	if len(security) < 8 {
		return errors.New("invalid config directory ACL")
	}
	offset := int(int32(binary.LittleEndian.Uint32(security[:4])))
	length := int(binary.LittleEndian.Uint32(security[4:8]))
	if length == 0 {
		return nil
	}
	if offset < 8 || length < 44 || offset > len(security) || length > len(security)-offset {
		return errors.New("invalid config directory ACL")
	}
	acl := security[offset : offset+length]
	count := binary.LittleEndian.Uint32(acl[36:40])
	if count == ^uint32(0) {
		return nil
	}
	if count > 128 || int(count) > (len(acl)-44)/24 {
		return errors.New("invalid config directory ACL")
	}
	const unsafeRights = (1 << 2) | (1 << 4) | (1 << 6) | (1 << 12) | (1 << 13) | (1 << 21) | (1 << 23)
	for i := uint32(0); i < count; i++ {
		ace := acl[44+int(i)*24 : 44+int(i+1)*24]
		flags := binary.LittleEndian.Uint32(ace[16:20])
		rights := binary.LittleEndian.Uint32(ace[20:24])
		if private || (flags&0xf == 1 && flags&(1<<8) == 0 && rights&unsafeRights != 0 && !bytes.Equal(ace[:16], owner)) {
			return errors.New("config directory ACL permits untrusted mutation")
		}
	}
	return nil
}

func makePrivateConfigDirectory(parent int, name string) (*os.File, error) {
	var security [44]byte
	binary.LittleEndian.PutUint32(security[0:4], 0x012cc16d)
	binary.LittleEndian.PutUint32(security[40:44], 1<<17)
	created := false
	fd := -1
	err := withDarwinDirectory(parent, func() error {
		path, err := unix.BytePtrFromString(name)
		if err != nil {
			return err
		}
		none := uintptr(^uint32(0) - 100)
		_, _, errno := syscall.Syscall6(unix.SYS_MKDIR_EXTENDED, uintptr(unsafe.Pointer(path)),
			none, none, 0o700, uintptr(unsafe.Pointer(&security[0])), 0)
		if errno != 0 {
			return errno
		}
		created = true
		fd, err = unix.Openat(parent, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
		if err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		if fd >= 0 {
			return nil, errors.Join(err, unlinkOpenedConfigEntry(parent, name, fd, unix.AT_REMOVEDIR), unix.Close(fd))
		}
		if created {
			return nil, errors.Join(err, errors.New("created config staging directory may remain"))
		}
		return nil, err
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
	security, err := readDarwinSecurity(dir)
	if err != nil {
		return err
	}
	return verifyDarwinDirectoryACL(security, nil, true)
}

func createPrivateConfigFile(dir int, name string) (*os.File, error) {
	var security [44]byte
	binary.LittleEndian.PutUint32(security[0:4], 0x012cc16d)
	binary.LittleEndian.PutUint32(security[40:44], 1<<17)
	fd := -1
	err := withDarwinDirectory(dir, func() error {
		path, err := unix.BytePtrFromString(name)
		if err != nil {
			return err
		}
		none := uintptr(^uint32(0) - 100)
		opened, _, errno := syscall.Syscall6(unix.SYS_OPEN_EXTENDED, uintptr(unsafe.Pointer(path)),
			uintptr(unix.O_RDWR|unix.O_CREAT|unix.O_EXCL|unix.O_CLOEXEC),
			none, none, 0, uintptr(unsafe.Pointer(&security[0])))
		if errno != 0 {
			return errno
		}
		fd = int(opened)
		return nil
	})
	if err != nil {
		if fd >= 0 {
			err = errors.Join(err, unlinkOpenedConfigEntry(dir, name, fd, 0), unix.Close(fd))
		}
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil
}

func withDarwinDirectory(dir int, operation func() error) error {
	result := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		var resultErr error
		switched := false
		defer func() {
			reusable := !switched
			if switched {
				_, _, errno := syscall.Syscall(unix.SYS___PTHREAD_FCHDIR, ^uintptr(0), 0, 0)
				if errno != 0 {
					resultErr = errors.Join(resultErr, fmt.Errorf("reset thread directory: %w", errno))
				} else {
					reusable = true
				}
			}
			if reusable {
				runtime.UnlockOSThread()
			}
			result <- resultErr
		}()
		_, _, errno := syscall.Syscall(unix.SYS___PTHREAD_FCHDIR, uintptr(dir), 0, 0)
		if errno != 0 {
			resultErr = errno
			return
		}
		switched = true
		dot, err := unix.Open(".", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
		if err != nil {
			resultErr = err
			return
		}
		var expected, actual unix.Stat_t
		expectedErr := unix.Fstat(dir, &expected)
		actualErr := unix.Fstat(dot, &actual)
		closeErr := unix.Close(dot)
		if expectedErr != nil || actualErr != nil || closeErr != nil {
			resultErr = errors.Join(expectedErr, actualErr, closeErr)
			return
		}
		if expected.Dev != actual.Dev || expected.Ino != actual.Ino {
			resultErr = errors.New("thread directory does not match pinned directory")
			return
		}
		resultErr = operation()
	}()
	return <-result
}

func publishConfigFile(stageDir int, stageName string, parent int, name string, existing bool) error {
	flags := uint32(unix.RENAME_NOFOLLOW_ANY)
	if !existing {
		flags |= unix.RENAME_EXCL
	}
	return unix.RenameatxNp(stageDir, stageName, parent, name, flags)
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
	if stat.Flags != 0 {
		return configSecurity{}, errors.New("cannot preserve config file flags")
	}
	security, err := readDarwinSecurity(file)
	if err != nil {
		return configSecurity{}, err
	}
	ownership, err := readDarwinOwnership(file)
	if err != nil {
		return configSecurity{}, err
	}
	attributes, err := readDarwinSecurityAttributes(file)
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
		currentOwnership, err := readDarwinOwnership(temp)
		if err != nil {
			return err
		}
		if !bytes.Equal(ownership, currentOwnership) {
			return fmt.Errorf("cannot preserve config owner and group identities")
		}
		if err := temp.Chmod(0o600); err != nil {
			return err
		}
		currentAttributes, err := readDarwinSecurityAttributes(temp)
		if err != nil {
			return err
		}
		if !maps.EqualFunc(attributes, currentAttributes, bytes.Equal) {
			return errors.New("cannot preserve config security attributes")
		}
		if err := writeDarwinSecurity(temp, security); err != nil {
			return err
		}
		currentSecurity, err := readDarwinSecurity(temp)
		if err != nil {
			return err
		}
		if !bytes.Equal(security, currentSecurity) {
			return fmt.Errorf("cannot preserve config access-control list")
		}
		if err := temp.Chmod(info.Mode().Perm()); err != nil {
			return err
		}
		currentSecurity, err = readDarwinSecurity(temp)
		if err != nil {
			return err
		}
		if !bytes.Equal(security, currentSecurity) {
			return fmt.Errorf("config access-control list changed during permission update")
		}
		return nil
	}
	verify := func() error {
		current, err := file.Stat()
		if err != nil {
			return err
		}
		currentStat, ok := current.Sys().(*syscall.Stat_t)
		if !ok || int(currentStat.Uid) != uid || int(currentStat.Gid) != gid ||
			currentStat.Flags != stat.Flags || current.Mode() != info.Mode() {
			return errors.New("config ownership or permissions changed during update")
		}
		currentSecurity, err := readDarwinSecurity(file)
		if err != nil {
			return err
		}
		currentOwnership, err := readDarwinOwnership(file)
		if err != nil {
			return err
		}
		currentAttributes, err := readDarwinSecurityAttributes(file)
		if err != nil {
			return err
		}
		if !bytes.Equal(security, currentSecurity) || !bytes.Equal(ownership, currentOwnership) ||
			!maps.EqualFunc(attributes, currentAttributes, bytes.Equal) {
			return errors.New("config security changed during update")
		}
		return nil
	}
	return configSecurity{restore: restore, verify: verify}, nil
}

func readDarwinSecurityAttributes(file *os.File) (map[string][]byte, error) {
	return readUnixSecurityAttributes(file, func(name string) bool {
		return name != ""
	})
}

func readDarwinOwnership(file *os.File) ([]byte, error) {
	attrs := unix.Attrlist{Bitmapcount: unix.ATTR_BIT_MAP_COUNT, Commonattr: unix.ATTR_CMN_UUID | unix.ATTR_CMN_GRPUUID}
	buf := make([]byte, 36)
	_, _, errno := syscall.Syscall6(unix.SYS_FGETATTRLIST, file.Fd(), uintptr(unsafe.Pointer(&attrs)), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), 0, 0)
	if errno != 0 {
		return nil, fmt.Errorf("read file owner identities: %w", errno)
	}
	if binary.LittleEndian.Uint32(buf) != uint32(len(buf)) {
		return nil, fmt.Errorf("invalid file owner identities")
	}
	return buf[4:], nil
}

func readDarwinSecurity(file *os.File) ([]byte, error) {
	attrs := unix.Attrlist{Bitmapcount: unix.ATTR_BIT_MAP_COUNT, Commonattr: unix.ATTR_CMN_EXTENDED_SECURITY}
	size := 4096
	for size <= 1<<20 {
		buf := make([]byte, size)
		_, _, errno := syscall.Syscall6(unix.SYS_FGETATTRLIST, file.Fd(), uintptr(unsafe.Pointer(&attrs)), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), 0, 0)
		if errno != 0 {
			return nil, fmt.Errorf("read file security: %w", errno)
		}
		length := int(binary.LittleEndian.Uint32(buf))
		if length > len(buf) {
			size = length
			continue
		}
		if length < 12 {
			return nil, fmt.Errorf("invalid file security metadata")
		}
		return buf[4:length], nil
	}
	return nil, fmt.Errorf("file security metadata exceeds maximum size")
}

func writeDarwinSecurity(file *os.File, security []byte) error {
	if len(security) < 8 {
		return fmt.Errorf("invalid file security metadata")
	}
	if binary.LittleEndian.Uint32(security[4:8]) == 0 {
		// Darwin's filesec NOACL marker removes inherited access entries.
		security = make([]byte, 52)
		binary.LittleEndian.PutUint32(security[0:4], 8)
		binary.LittleEndian.PutUint32(security[4:8], 44)
		binary.LittleEndian.PutUint32(security[8:12], 0x012cc16d)
		binary.LittleEndian.PutUint32(security[44:48], ^uint32(0))
	}
	attrs := unix.Attrlist{Bitmapcount: unix.ATTR_BIT_MAP_COUNT, Commonattr: unix.ATTR_CMN_EXTENDED_SECURITY}
	_, _, errno := syscall.Syscall6(unix.SYS_FSETATTRLIST, file.Fd(), uintptr(unsafe.Pointer(&attrs)), uintptr(unsafe.Pointer(&security[0])), uintptr(len(security)), 0, 0)
	if errno != 0 {
		return fmt.Errorf("write file security: %w", errno)
	}
	return nil
}
