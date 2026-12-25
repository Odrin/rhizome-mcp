//go:build windows

package connect

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

func validateWindowsStagingEncryption(attributes uint32) error {
	if attributes&windows.FILE_ATTRIBUTE_ENCRYPTED != 0 {
		return errors.New("cannot replace an unencrypted config with encrypted staging")
	}
	return nil
}

func currentWindowsUserSID() (*windows.SID, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	if user.User.Sid == nil || !user.User.Sid.IsValid() {
		return nil, errors.New("current user security identifier is unavailable")
	}
	return user.User.Sid, nil
}

func validateWindowsPrivateConfigDACL(descriptor *windows.SECURITY_DESCRIPTOR, user *windows.SID) error {
	if descriptor == nil || user == nil || !user.IsValid() {
		return errors.New("config security descriptor or current user is unavailable")
	}
	owner, _, err := descriptor.Owner()
	if err != nil {
		return err
	}
	if owner == nil || !owner.IsValid() || !owner.Equals(user) {
		return errors.New("config must be owned by the current user for private staging")
	}
	control, _, err := descriptor.Control()
	if err != nil {
		return err
	}
	if control&windows.SE_DACL_PRESENT == 0 || control&windows.SE_DACL_PROTECTED == 0 {
		return errors.New("config DACL must be protected from inheritance for private staging")
	}
	dacl, _, err := descriptor.DACL()
	if err != nil {
		return err
	}
	if dacl == nil {
		return errors.New("config DACL must not be null for private staging")
	}
	err = validateWindowsDACL(descriptor, dacl, []*windows.SID{user}, ^windows.ACCESS_MASK(0), false)
	runtime.KeepAlive(descriptor)
	if err != nil {
		return fmt.Errorf("config DACL is not private: %w", err)
	}
	return nil
}

func validateNewWindowsConfigDACL(descriptor *windows.SECURITY_DESCRIPTOR, user *windows.SID) error {
	if err := validateWindowsPrivateConfigDACL(descriptor, user); err != nil {
		return err
	}
	dacl, _, err := descriptor.DACL()
	if err != nil {
		return err
	}
	// Windows can add auto-inheritance metadata to the descriptor. Verify
	// the single explicit full-access ACE, not its SDDL serialization.
	if dacl.AceCount != 1 {
		return errors.New("new config must have exactly one access-control entry")
	}
	var ace *windows.ACCESS_ALLOWED_ACE
	if err := windows.GetAce(dacl, 0, &ace); err != nil {
		return err
	}
	const fileAllAccess = windows.STANDARD_RIGHTS_REQUIRED | windows.SYNCHRONIZE | 0x1ff // FILE_ALL_ACCESS
	matches := ace != nil && ace.Header.AceType == windows.ACCESS_ALLOWED_ACE_TYPE &&
		ace.Header.AceFlags == 0 && ace.Mask == fileAllAccess &&
		(*windows.SID)(unsafe.Add(unsafe.Pointer(ace), unsafe.Offsetof(ace.SidStart))).Equals(user)
	runtime.KeepAlive(descriptor)
	if !matches {
		return errors.New("new config must grant full access only to the current user")
	}
	return nil
}

func setNewConfigSecurity(temp *os.File) error {
	user, err := currentWindowsUserSID()
	if err != nil {
		return err
	}
	expected, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;" + user.String() + ")")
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
	actual, err := windows.GetSecurityInfo(windows.Handle(temp.Fd()), windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	return validateNewWindowsConfigDACL(actual, user)
}

func captureConfigSecurity(file *os.File) (configSecurity, error) {
	handle := windows.Handle(file.Fd())
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		return configSecurity{}, err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_ENCRYPTED != 0 {
		return configSecurity{}, errors.New("cannot safely replace an encrypted config file")
	}
	if err := rejectWindowsNamedStreams(handle); err != nil {
		return configSecurity{}, err
	}
	const identity = windows.OWNER_SECURITY_INFORMATION | windows.GROUP_SECURITY_INFORMATION | windows.DACL_SECURITY_INFORMATION
	descriptor, err := windows.GetSecurityInfo(handle, windows.SE_FILE_OBJECT, identity)
	if err != nil {
		return configSecurity{}, err
	}
	if descriptor == nil {
		return configSecurity{}, errors.New("config security descriptor is unavailable")
	}
	dacl, _, err := descriptor.DACL()
	if err != nil {
		return configSecurity{}, err
	}
	control, _, err := descriptor.Control()
	if err != nil {
		return configSecurity{}, err
	}
	expected := descriptor.String()
	if expected == "" {
		return configSecurity{}, errors.New("cannot serialize config security descriptor")
	}
	policy, err := windowsConfigPolicy(handle)
	if err != nil {
		return configSecurity{}, err
	}
	auditPolicy, err := captureWindowsSourceAuditPolicy(file)
	if err != nil {
		return configSecurity{}, err
	}
	expectedDescriptor, err := windowsSecurityDescriptorBytes(descriptor)
	if err != nil {
		return configSecurity{}, err
	}
	originalOwner, _, err := descriptor.Owner()
	if err != nil {
		return configSecurity{}, err
	}
	originalGroup, _, err := descriptor.Group()
	if err != nil {
		return configSecurity{}, err
	}
	if dacl == nil || originalOwner == nil || originalGroup == nil {
		return configSecurity{}, errors.New("config owner, group or DACL is unavailable")
	}
	user, err := currentWindowsUserSID()
	if err != nil {
		return configSecurity{}, err
	}
	if err := validateWindowsPrivateConfigDACL(descriptor, user); err != nil {
		return configSecurity{}, err
	}

	restore := func(temp *os.File) error {
		tempHandle := windows.Handle(temp.Fd())
		if err := checkWindowsAudit(tempHandle); err != nil {
			return err
		}
		var tempInfo windows.ByHandleFileInformation
		if err := windows.GetFileInformationByHandle(tempHandle, &tempInfo); err != nil {
			return err
		}
		if tempInfo.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 ||
			tempInfo.FileAttributes&windows.FILE_ATTRIBUTE_DEVICE != 0 ||
			tempInfo.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			return errors.New("temporary config is not a regular non-reparse file")
		}
		if err := validateWindowsStagingEncryption(tempInfo.FileAttributes); err != nil {
			return err
		}
		if err := rejectWindowsNamedStreams(tempHandle); err != nil {
			return err
		}
		current, err := windows.GetSecurityInfo(tempHandle, windows.SE_FILE_OBJECT, identity)
		if err != nil {
			return err
		}
		if current == nil {
			return errors.New("temporary config security descriptor is unavailable")
		}
		tempOwner, _, err := current.Owner()
		if err != nil {
			return err
		}
		tempGroup, _, err := current.Group()
		if err != nil {
			return err
		}
		if tempOwner == nil || !tempOwner.IsValid() || !tempOwner.Equals(originalOwner) ||
			tempGroup == nil || !tempGroup.IsValid() || !tempGroup.Equals(originalGroup) {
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
	}

	verify := func() error {
		currentAudit, err := captureWindowsSourceAuditPolicy(file)
		if err != nil {
			return err
		}
		if !bytes.Equal(auditPolicy, currentAudit) {
			return errors.New("config audit policy changed during update")
		}
		current, err := windows.GetSecurityInfo(handle, windows.SE_FILE_OBJECT, identity)
		if err != nil {
			return err
		}
		if current == nil {
			return errors.New("config security descriptor is unavailable")
		}
		currentDescriptor, err := windowsSecurityDescriptorBytes(current)
		if err != nil {
			return err
		}
		if !bytes.Equal(expectedDescriptor, currentDescriptor) || current.String() != expected {
			return errors.New("config security descriptor changed during update")
		}
		owner, _, err := current.Owner()
		if err != nil {
			return err
		}
		group, _, err := current.Group()
		if err != nil {
			return err
		}
		if owner == nil || group == nil || !owner.Equals(originalOwner) || !group.Equals(originalGroup) {
			return errors.New("config owner or group changed during update")
		}
		var currentInfo windows.ByHandleFileInformation
		if err := windows.GetFileInformationByHandle(handle, &currentInfo); err != nil {
			return err
		}
		if currentInfo.FileAttributes&windows.FILE_ATTRIBUTE_ENCRYPTED != 0 {
			return errors.New("config encryption status changed during update")
		}
		if currentInfo.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 ||
			currentInfo.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 ||
			currentInfo.FileAttributes&windows.FILE_ATTRIBUTE_DEVICE != 0 {
			return errors.New("config file status changed during update")
		}
		if err := rejectWindowsNamedStreams(handle); err != nil {
			return err
		}
		currentPolicy, err := windowsConfigPolicy(handle)
		if err != nil {
			return err
		}
		if !bytes.Equal(policy, currentPolicy) {
			return errors.New("config integrity or resource policy changed during update")
		}
		return nil
	}
	return configSecurity{restore: restore, verify: verify}, nil
}

func rejectWindowsNamedStreams(handle windows.Handle) error {
	for size := 4096; size <= 1<<20; size *= 2 {
		buf := make([]byte, size)
		err := windows.GetFileInformationByHandleEx(handle, windows.FileStreamInfo, &buf[0], uint32(len(buf)))
		if errors.Is(err, windows.ERROR_MORE_DATA) || errors.Is(err, windows.ERROR_INSUFFICIENT_BUFFER) {
			continue
		}
		if errors.Is(err, windows.ERROR_HANDLE_EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("cannot inspect config data streams: %w", err)
		}
		return validateWindowsStreamInfo(buf)
	}
	return errors.New("config data stream metadata exceeds maximum size")
}

func validateWindowsStreamInfo(buf []byte) error {
	const headerSize = 24
	seenDefault := false
	for offset := 0; ; {
		if len(buf)-offset < headerSize {
			return errors.New("invalid config data stream metadata")
		}
		nextValue := binary.LittleEndian.Uint32(buf[offset : offset+4])
		nameLengthValue := binary.LittleEndian.Uint32(buf[offset+4 : offset+8])
		if nameLengthValue%2 != 0 ||
			uint64(nameLengthValue) > uint64(len(buf)-offset-headerSize) {
			return errors.New("invalid config data stream metadata")
		}
		nameLength := int(nameLengthValue)
		units := make([]uint16, nameLength/2)
		for i := range units {
			units[i] = binary.LittleEndian.Uint16(buf[offset+headerSize+i*2:])
		}
		name := string(utf16.Decode(units))
		if seenDefault || (name != "" && !strings.EqualFold(name, "::$DATA")) {
			return errors.New("cannot safely preserve named config data streams")
		}
		seenDefault = true
		if nextValue == 0 {
			return nil
		}
		if nextValue%8 != 0 || uint64(nextValue) < uint64(headerSize+nameLength) ||
			uint64(nextValue) >= uint64(len(buf)-offset) {
			return errors.New("invalid config data stream metadata")
		}
		offset += int(nextValue)
	}
}

func checkWindowsSourceAudit(file *os.File) error {
	_, err := captureWindowsSourceAuditPolicy(file)
	return err
}

func openWindowsSourceAuditHandle(file *os.File) (windows.Handle, error) {
	reopen := windows.NewLazySystemDLL("kernel32.dll").NewProc("ReOpenFile")
	handle, _, callErr := reopen.Call(file.Fd(),
		uintptr(windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES|windows.ACCESS_SYSTEM_SECURITY),
		uintptr(windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE),
		uintptr(windows.FILE_FLAG_OPEN_REPARSE_POINT))
	if windows.Handle(handle) == windows.InvalidHandle {
		if callErr == nil || errors.Is(callErr, windows.ERROR_SUCCESS) {
			return 0, errors.New("cannot inspect config audit ACL; Windows returned no error")
		}
		if errors.Is(callErr, windows.ERROR_PRIVILEGE_NOT_HELD) || errors.Is(callErr, windows.ERROR_ACCESS_DENIED) {
			return 0, fmt.Errorf("cannot inspect config audit ACL; security privilege or access is required: %w", callErr)
		}
		return 0, fmt.Errorf("cannot inspect config audit ACL: %w", callErr)
	}
	return windows.Handle(handle), nil
}

func checkWindowsAudit(handle windows.Handle) error {
	_, err := windowsAuditPolicy(handle)
	return err
}

func captureWindowsSourceAuditPolicy(file *os.File) (result []byte, resultErr error) {
	handle, err := openWindowsSourceAuditHandle(file)
	if err != nil {
		return nil, err
	}
	defer func() { resultErr = errors.Join(resultErr, windows.CloseHandle(handle)) }()
	same, err := sameWindowsFile(windows.Handle(file.Fd()), handle)
	if err != nil {
		return nil, err
	}
	if !same {
		return nil, errors.New("config file changed before audit inspection")
	}
	return windowsAuditPolicy(handle)
}

func windowsAuditPolicy(handle windows.Handle) ([]byte, error) {
	descriptor, err := windows.GetSecurityInfo(handle, windows.SE_FILE_OBJECT, windows.SACL_SECURITY_INFORMATION)
	if err != nil {
		return nil, fmt.Errorf("cannot inspect config audit ACL: %w", err)
	}
	if descriptor == nil {
		return nil, errors.New("config audit security descriptor is unavailable")
	}
	sacl, _, err := descriptor.SACL()
	if errors.Is(err, windows.ERROR_OBJECT_NOT_FOUND) {
		return []byte("absent"), nil
	}
	if err != nil {
		return nil, err
	}
	if sacl != nil && sacl.AceCount != 0 {
		return nil, errors.New("cannot safely preserve config audit ACL")
	}
	return windowsSecurityDescriptorBytes(descriptor)
}

func windowsSecurityDescriptorBytes(descriptor *windows.SECURITY_DESCRIPTOR) ([]byte, error) {
	if descriptor == nil {
		return nil, errors.New("security descriptor is unavailable")
	}
	length := descriptor.Length()
	if length == 0 || length > 1<<20 {
		return nil, fmt.Errorf("invalid security descriptor size %d", length)
	}
	return bytes.Clone(unsafe.Slice((*byte)(unsafe.Pointer(descriptor)), int(length))), nil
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
