//go:build windows

package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

func createPrivateConfigTemp(dir string, existing bool) (*os.File, error) {
	descriptor, err := windows.SecurityDescriptorFromString("D:P")
	if err != nil {
		return nil, err
	}
	attributes := windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: descriptor,
	}
	for range 10 {
		path, err := newConfigTempPath(dir)
		if err != nil {
			return nil, err
		}
		name, err := windows.UTF16PtrFromString(path)
		if err != nil {
			return nil, err
		}
		access := uint32(windows.GENERIC_READ | windows.GENERIC_WRITE | windows.DELETE | windows.WRITE_DAC | windows.READ_CONTROL)
		if existing {
			access |= windows.ACCESS_SYSTEM_SECURITY
		}
		handle, err := windows.CreateFile(name, access,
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

func removeOpenConfigTemp(temp *os.File) error {
	disposition := byte(1)
	if err := windows.SetFileInformationByHandle(windows.Handle(temp.Fd()), windows.FileDispositionInfo, &disposition, 1); err != nil {
		return fmt.Errorf("remove temporary config file: %w", err)
	}
	return nil
}

func privateWindowsDescriptor() (*windows.SECURITY_DESCRIPTOR, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	if user.User.Sid == nil {
		return nil, errors.New("current user security identifier is unavailable")
	}
	return windows.SecurityDescriptorFromString("D:P(A;;FA;;;" + user.User.Sid.String() + ")")
}

func setNewConfigSecurity(temp *os.File) error {
	expected, err := privateWindowsDescriptor()
	if err != nil {
		return err
	}
	dacl, _, err := expected.DACL()
	if err != nil {
		return err
	}
	if err := windows.SetSecurityInfo(windows.Handle(temp.Fd()), windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		return err
	}
	actual, err := windows.GetSecurityInfo(windows.Handle(temp.Fd()), windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	if actual == nil || expected.String() == "" || actual.String() != expected.String() {
		return errors.New("new config does not have a private access-control list")
	}
	return nil
}

func captureConfigSecurity(file *os.File) (func(*os.File) error, error) {
	handle := windows.Handle(file.Fd())
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		return nil, err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_ENCRYPTED != 0 {
		return nil, errors.New("cannot safely replace an encrypted config file")
	}
	if err := checkWindowsSourceAudit(file); err != nil {
		return nil, err
	}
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
		if err := checkWindowsAudit(tempHandle); err != nil {
			return err
		}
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

func checkWindowsSourceAudit(file *os.File) (resultErr error) {
	name, err := windows.UTF16PtrFromString(file.Name())
	if err != nil {
		return err
	}
	handle, err := windows.CreateFile(name, windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES|windows.ACCESS_SYSTEM_SECURITY,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return fmt.Errorf("cannot inspect config audit ACL; security privilege is required: %w", err)
	}
	auditFile := os.NewFile(uintptr(handle), file.Name())
	defer func() { resultErr = errors.Join(resultErr, auditFile.Close()) }()
	original, err := file.Stat()
	if err != nil {
		return err
	}
	auditInfo, err := auditFile.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(original, auditInfo) {
		return errors.New("config file changed before audit inspection")
	}
	return checkWindowsAudit(handle)
}

func checkWindowsAudit(handle windows.Handle) error {
	descriptor, err := windows.GetSecurityInfo(handle, windows.SE_FILE_OBJECT, windows.SACL_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("cannot inspect config audit ACL: %w", err)
	}
	if descriptor == nil {
		return errors.New("config audit security descriptor is unavailable")
	}
	sacl, _, err := descriptor.SACL()
	if errors.Is(err, windows.ERROR_OBJECT_NOT_FOUND) {
		return nil
	}
	if err != nil {
		return err
	}
	if sacl != nil && sacl.AceCount != 0 {
		return errors.New("cannot safely preserve config audit ACL")
	}
	return nil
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
