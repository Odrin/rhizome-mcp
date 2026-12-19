//go:build darwin

package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

func createPrivateConfigTemp(dir string) (*os.File, error) {
	temp, err := os.CreateTemp(dir, ".rhizome-config-*")
	if err != nil {
		return nil, err
	}
	if err := writeDarwinSecurity(temp, []byte{8, 0, 0, 0, 0, 0, 0, 0}); err != nil {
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
	security, err := readDarwinSecurity(file)
	if err != nil {
		return nil, err
	}
	ownership, err := readDarwinOwnership(file)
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
		currentOwnership, err := readDarwinOwnership(temp)
		if err != nil {
			return err
		}
		if !bytes.Equal(ownership, currentOwnership) {
			return fmt.Errorf("cannot preserve config owner and group identities")
		}
		return nil
	}, nil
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
