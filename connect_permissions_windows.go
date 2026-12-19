//go:build windows

package main

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

func createPrivateConfigTemp(dir string) (*os.File, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	if user.User.Sid == nil {
		return nil, errors.New("current user security identifier is unavailable")
	}
	descriptor, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;" + user.User.Sid.String() + ")")
	if err != nil {
		return nil, err
	}
	attributes := windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: descriptor,
	}
	for range 10 {
		var random [16]byte
		if _, err := rand.Read(random[:]); err != nil {
			return nil, err
		}
		path := filepath.Join(dir, ".rhizome-config-"+hex.EncodeToString(random[:]))
		name, err := windows.UTF16PtrFromString(path)
		if err != nil {
			return nil, err
		}
		handle, err := windows.CreateFile(name,
			windows.GENERIC_READ|windows.GENERIC_WRITE|windows.DELETE|windows.WRITE_DAC|windows.READ_CONTROL,
			windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
			&attributes, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL, 0)
		if errors.Is(err, windows.ERROR_FILE_EXISTS) || errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
			continue
		}
		if err != nil {
			return nil, err
		}
		return os.NewFile(uintptr(handle), path), nil
	}
	return nil, errors.New("could not create a unique config staging file")
}

func captureConfigSecurity(file *os.File) (func(*os.File) error, error) {
	handle := windows.Handle(file.Fd())
	const identity = windows.OWNER_SECURITY_INFORMATION | windows.GROUP_SECURITY_INFORMATION | windows.DACL_SECURITY_INFORMATION
	descriptor, err := windows.GetSecurityInfo(handle, windows.SE_FILE_OBJECT, identity)
	if err != nil {
		return nil, err
	}
	if descriptor == nil {
		return nil, errors.New("config security descriptor is unavailable")
	}
	dacl, _, err := descriptor.DACL()
	if err != nil {
		return nil, err
	}
	control, _, err := descriptor.Control()
	if err != nil {
		return nil, err
	}
	expected := descriptor.String()
	if expected == "" {
		return nil, errors.New("cannot serialize config security descriptor")
	}
	policy, err := windowsConfigPolicy(handle)
	if err != nil {
		return nil, err
	}
	return func(temp *os.File) error {
		tempHandle := windows.Handle(temp.Fd())
		current, err := windows.GetSecurityInfo(tempHandle, windows.SE_FILE_OBJECT, identity)
		if err != nil {
			return err
		}
		if current == nil {
			return errors.New("temporary config security descriptor is unavailable")
		}
		originalOwner, _, err := descriptor.Owner()
		if err != nil {
			return err
		}
		tempOwner, _, err := current.Owner()
		if err != nil {
			return err
		}
		originalGroup, _, err := descriptor.Group()
		if err != nil {
			return err
		}
		tempGroup, _, err := current.Group()
		if err != nil {
			return err
		}
		if originalOwner == nil || tempOwner == nil || !originalOwner.Equals(tempOwner) ||
			originalGroup == nil || tempGroup == nil || !originalGroup.Equals(tempGroup) {
			return errors.New("cannot preserve config owner and group")
		}
		tempPolicy, err := windowsConfigPolicy(tempHandle)
		if err != nil {
			return err
		}
		if !bytes.Equal(policy, tempPolicy) {
			return errors.New("cannot preserve config integrity or resource policy")
		}
		flags := windows.SECURITY_INFORMATION(windows.DACL_SECURITY_INFORMATION)
		if control&windows.SE_DACL_PROTECTED != 0 {
			flags |= windows.PROTECTED_DACL_SECURITY_INFORMATION
		} else {
			flags |= windows.UNPROTECTED_DACL_SECURITY_INFORMATION
		}
		if err := windows.SetSecurityInfo(tempHandle, windows.SE_FILE_OBJECT, flags, nil, nil, dacl, nil); err != nil {
			return err
		}
		actual, err := windows.GetSecurityInfo(tempHandle, windows.SE_FILE_OBJECT, identity)
		if err != nil {
			return err
		}
		if actual == nil {
			return errors.New("temporary config security descriptor is unavailable")
		}
		if actual.String() != expected {
			return errors.New("config security descriptor changed during replacement")
		}
		return nil
	}, nil
}

func windowsConfigPolicy(handle windows.Handle) ([]byte, error) {
	const policy = windows.LABEL_SECURITY_INFORMATION | windows.ATTRIBUTE_SECURITY_INFORMATION | windows.SCOPE_SECURITY_INFORMATION
	descriptor, err := windows.GetSecurityInfo(handle, windows.SE_FILE_OBJECT, policy)
	if err != nil {
		return nil, err
	}
	if descriptor == nil {
		return nil, errors.New("config policy descriptor is unavailable")
	}
	length := descriptor.Length()
	if length == 0 || length > 1<<20 {
		return nil, fmt.Errorf("invalid config policy descriptor size %d", length)
	}
	return bytes.Clone(unsafe.Slice((*byte)(unsafe.Pointer(descriptor)), int(length))), nil
}
