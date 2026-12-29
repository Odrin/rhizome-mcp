//go:build windows

package connect

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

type configDirectory struct {
	file *os.File
	path string
}

type configStage struct {
	parent    *configDirectory
	file      *os.File
	fileName  string
	published bool
}

const fileRenameInformationExClass = 65

type fileRenameInformationEx struct {
	Flags          uint32
	RootDirectory  windows.Handle
	FileNameLength uint32
	FileName       [1]uint16
}

type windowsFileID struct {
	VolumeSerialNumber uint64
	ID                 [16]byte
}

func sameWindowsFile(first, second windows.Handle) (bool, error) {
	var firstID, secondID windowsFileID
	size := uint32(unsafe.Sizeof(firstID))
	if err := windows.GetFileInformationByHandleEx(first, windows.FileIdInfo, (*byte)(unsafe.Pointer(&firstID)), size); err != nil {
		return false, fmt.Errorf("inspect config file identity: %w", err)
	}
	if err := windows.GetFileInformationByHandleEx(second, windows.FileIdInfo, (*byte)(unsafe.Pointer(&secondID)), size); err != nil {
		return false, fmt.Errorf("inspect config file identity: %w", err)
	}
	if firstID.ID == [16]byte{} || secondID.ID == [16]byte{} {
		return false, errors.New("config file identity is unavailable")
	}
	return firstID == secondID, nil
}

func openConfigDirectory(path string) (*configDirectory, error) {
	absolute, components, err := resolveWindowsConfigPath(path)
	if err != nil {
		return nil, err
	}

	rootName, err := windows.UTF16PtrFromString(absolute[:2] + `\`)
	if err != nil {
		return nil, err
	}
	switch windows.GetDriveType(rootName) {
	case windows.DRIVE_FIXED, windows.DRIVE_REMOVABLE, windows.DRIVE_RAMDISK:
	default:
		return nil, errors.New("config directory must be on a supported local drive")
	}
	const directoryAccess = windows.FILE_TRAVERSE | windows.FILE_READ_ATTRIBUTES | windows.READ_CONTROL | windows.SYNCHRONIZE
	root, err := windows.CreateFile(rootName, directoryAccess,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, fmt.Errorf("open config directory root without following reparse points: %w", err)
	}
	if err := verifyWindowsDirectoryHandle(root); err != nil {
		return nil, errors.Join(err, windows.CloseHandle(root))
	}
	if err := verifyTrustedWindowsAncestor(root); err != nil {
		return nil, errors.Join(err, windows.CloseHandle(root))
	}

	current := root
	openedRoot := true
	for _, component := range components {
		next, openErr := openOrCreateWindowsDirectory(current, component)
		if openErr != nil {
			result := fmt.Errorf("open config directory %q without following reparse points: %w", component, openErr)
			return nil, errors.Join(result, windows.CloseHandle(current))
		}
		if err := verifyTrustedWindowsAncestor(next); err != nil {
			return nil, errors.Join(err, windows.CloseHandle(next), windows.CloseHandle(current))
		}
		if openedRoot {
			openedRoot = false
			if err := windows.CloseHandle(root); err != nil {
				return nil, errors.Join(fmt.Errorf("close config directory root: %w", err), windows.CloseHandle(next))
			}
		} else if err := windows.CloseHandle(current); err != nil {
			return nil, errors.Join(fmt.Errorf("close pinned config directory: %w", err), windows.CloseHandle(next))
		}
		current = next
	}

	if err := verifyTrustedWindowsDirectory(current); err != nil {
		return nil, errors.Join(err, windows.CloseHandle(current))
	}
	file := os.NewFile(uintptr(current), absolute)
	if file == nil {
		return nil, errors.Join(errors.New("retain config directory handle"), windows.CloseHandle(current))
	}
	return &configDirectory{file: file, path: absolute}, nil
}

func resolveWindowsConfigPath(path string) (string, []string, error) {
	if strings.ContainsRune(path, 0) {
		return "", nil, errors.New("config directory path contains a NUL character")
	}
	path = filepath.FromSlash(path)
	for _, component := range strings.Split(path, `\`) {
		if component == ".." {
			return "", nil, errors.New("unsafe config directory traversal")
		}
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", nil, err
	}
	absolute = filepath.Clean(absolute)
	if strings.ContainsRune(absolute, '/') {
		return "", nil, errors.New("unsupported config directory namespace")
	}
	if !filepath.IsAbs(absolute) || len(absolute) < 3 || absolute[1] != ':' || absolute[2] != '\\' {
		return "", nil, errors.New("unsupported config directory namespace")
	}
	drive := absolute[:2]
	if !((drive[0] >= 'A' && drive[0] <= 'Z') || (drive[0] >= 'a' && drive[0] <= 'z')) {
		return "", nil, errors.New("unsupported config directory namespace")
	}
	volume := filepath.VolumeName(absolute)
	if volume != drive {
		return "", nil, errors.New("unsupported config directory namespace")
	}

	rest := strings.TrimPrefix(absolute[2:], `\`)
	var components []string
	if rest != "" {
		for _, component := range strings.Split(rest, `\`) {
			if component == "" || component == "." || component == ".." {
				return "", nil, errors.New("unsafe config directory traversal")
			}
			if err := validateWindowsLeaf(component); err != nil {
				return "", nil, fmt.Errorf("unsafe config directory component: %w", err)
			}
			components = append(components, component)
		}
	}
	return absolute, components, nil
}

func validateWindowsLeaf(name string) error {
	if name == "" || len(utf16.Encode([]rune(name))) > 255 || !filepath.IsLocal(name) || strings.ContainsRune(name, 0) ||
		strings.ContainsAny(name, `\/:*?"<>|`) {
		return errors.New("invalid Windows leaf name")
	}
	if strings.TrimRight(name, " .") != name {
		return errors.New("reserved Windows leaf name")
	}
	trimmed := strings.TrimRight(name, " ")
	base := strings.SplitN(trimmed, ".", 2)[0]
	upper := strings.ToUpper(base)
	switch upper {
	case "CON", "PRN", "AUX", "NUL":
		return errors.New("reserved Windows leaf name")
	}
	if len(upper) == 4 && (strings.HasPrefix(upper, "COM") || strings.HasPrefix(upper, "LPT")) &&
		upper[3] >= '1' && upper[3] <= '9' {
		return errors.New("reserved Windows leaf name")
	}
	for _, r := range name {
		if r < 0x20 {
			return errors.New("control character in Windows leaf name")
		}
	}
	return nil
}

func openOrCreateWindowsDirectory(parent windows.Handle, name string) (windows.Handle, error) {
	objectName, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return 0, err
	}
	oa := &windows.OBJECT_ATTRIBUTES{
		Length:        uint32(unsafe.Sizeof(windows.OBJECT_ATTRIBUTES{})),
		RootDirectory: parent,
		ObjectName:    objectName,
		Attributes:    windows.OBJ_DONT_REPARSE | windows.OBJ_CASE_INSENSITIVE,
	}
	var iosb windows.IO_STATUS_BLOCK
	var allocation int64
	var handle windows.Handle
	const access = windows.FILE_TRAVERSE | windows.FILE_READ_ATTRIBUTES | windows.READ_CONTROL | windows.SYNCHRONIZE
	err = windows.NtCreateFile(&handle, access, oa, &iosb, &allocation, 0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		windows.FILE_OPEN,
		windows.FILE_DIRECTORY_FILE|windows.FILE_SYNCHRONOUS_IO_NONALERT|windows.FILE_OPEN_REPARSE_POINT,
		0, 0)
	if isWindowsNotFound(err) {
		err = windows.NtCreateFile(&handle, access, oa, &iosb, &allocation, 0,
			windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
			windows.FILE_CREATE,
			windows.FILE_DIRECTORY_FILE|windows.FILE_SYNCHRONOUS_IO_NONALERT|windows.FILE_OPEN_REPARSE_POINT,
			0, 0)
		if isWindowsAlreadyExists(err) {
			err = windows.NtCreateFile(&handle, access, oa, &iosb, &allocation, 0,
				windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
				windows.FILE_OPEN,
				windows.FILE_DIRECTORY_FILE|windows.FILE_SYNCHRONOUS_IO_NONALERT|windows.FILE_OPEN_REPARSE_POINT,
				0, 0)
		}
	}
	if err != nil {
		return 0, err
	}
	if err := verifyWindowsDirectoryHandle(handle); err != nil {
		return 0, errors.Join(err, windows.CloseHandle(handle))
	}
	return handle, nil
}

func verifyWindowsDirectoryHandle(handle windows.Handle) error {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		return fmt.Errorf("inspect config directory: %w", err)
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 ||
		info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 ||
		info.FileAttributes&windows.FILE_ATTRIBUTE_DEVICE != 0 {
		return errors.New("config directory is not a regular non-reparse directory")
	}
	return nil
}

func verifyTrustedWindowsAncestor(handle windows.Handle) error {
	const fileDeleteChild = 0x00000040
	return verifyWindowsDirectorySecurity(handle, windows.ACCESS_MASK(windows.GENERIC_ALL|windows.DELETE|
		windows.WRITE_DAC|windows.WRITE_OWNER|fileDeleteChild))
}

func verifyTrustedWindowsDirectory(handle windows.Handle) error {
	const fileAddFile = 0x00000002
	const fileAddSubdirectory = 0x00000004
	const fileDeleteChild = 0x00000040
	return verifyWindowsDirectorySecurity(handle, windows.ACCESS_MASK(windows.GENERIC_ALL|windows.GENERIC_WRITE|
		windows.DELETE|windows.WRITE_DAC|windows.WRITE_OWNER|fileAddFile|fileAddSubdirectory|fileDeleteChild))
}

func verifyWindowsDirectorySecurity(handle windows.Handle, dangerous windows.ACCESS_MASK) error {
	if err := verifyWindowsDirectoryHandle(handle); err != nil {
		return err
	}
	var fsFlags uint32
	if err := windows.GetVolumeInformationByHandle(handle, nil, 0, nil, nil, &fsFlags, nil, 0); err != nil {
		return fmt.Errorf("inspect config filesystem security: %w", err)
	}
	if fsFlags&windows.FILE_PERSISTENT_ACLS == 0 {
		return errors.New("config filesystem does not support persistent access-control lists")
	}
	const identity = windows.OWNER_SECURITY_INFORMATION | windows.DACL_SECURITY_INFORMATION
	descriptor, err := windows.GetSecurityInfo(handle, windows.SE_FILE_OBJECT, identity)
	if err != nil {
		return fmt.Errorf("inspect config directory security: %w", err)
	}
	if descriptor == nil {
		return errors.New("config directory security descriptor is unavailable")
	}
	control, _, err := descriptor.Control()
	if err != nil {
		return err
	}
	if control&windows.SE_DACL_PRESENT == 0 {
		return errors.New("config directory has no DACL")
	}
	dacl, _, err := descriptor.DACL()
	if err != nil {
		return fmt.Errorf("inspect config directory DACL: %w", err)
	}
	if dacl == nil {
		return errors.New("config directory has a null DACL")
	}
	owner, _, err := descriptor.Owner()
	if err != nil {
		return err
	}
	trusted, err := trustedWindowsDirectorySIDs()
	if err != nil {
		return err
	}
	if owner == nil || !owner.IsValid() {
		return errors.New("config directory owner SID is invalid")
	}
	trustedOwner := false
	for _, sid := range trusted {
		if owner.Equals(sid) {
			trustedOwner = true
			break
		}
	}
	if !trustedOwner {
		return errors.New("config directory is not owned by a trusted user or system principal")
	}
	err = validateWindowsDACL(descriptor, dacl, trusted, dangerous, true)
	runtime.KeepAlive(descriptor)
	if err != nil {
		return fmt.Errorf("config directory DACL: %w", err)
	}
	return nil
}

func trustedWindowsDirectorySIDs() ([]*windows.SID, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	if user.User.Sid == nil || !user.User.Sid.IsValid() {
		return nil, errors.New("current user security identifier is unavailable")
	}
	system, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil {
		return nil, err
	}
	admin, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return nil, err
	}
	installer, err := windows.StringToSid("S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464")
	if err != nil {
		return nil, err
	}
	return []*windows.SID{user.User.Sid, system, admin, installer}, nil
}

func validateWindowsDACL(descriptor *windows.SECURITY_DESCRIPTOR, dacl *windows.ACL, trusted []*windows.SID, dangerous windows.ACCESS_MASK, ignoreInheritOnly bool) error {
	sidOffset := unsafe.Offsetof(windows.ACCESS_ALLOWED_ACE{}.SidStart)
	descriptorStart := uintptr(unsafe.Pointer(descriptor))
	descriptorSize := int(descriptor.Length())
	aclStart := uintptr(unsafe.Pointer(dacl))
	if descriptorSize < 8 || aclStart < descriptorStart || aclStart-descriptorStart > uintptr(descriptorSize-8) {
		return errors.New("DACL is outside its security descriptor")
	}
	header := unsafe.Slice((*byte)(unsafe.Pointer(dacl)), 8)
	aclSize := int(binary.LittleEndian.Uint16(header[2:4]))
	if aclSize < len(header) || aclSize > descriptorSize-int(aclStart-descriptorStart) {
		return errors.New("DACL has invalid bounds")
	}
	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			return fmt.Errorf("invalid ACE: %w", err)
		}
		if ace == nil {
			return errors.New("DACL contains a null ACE")
		}
		aceStart := uintptr(unsafe.Pointer(ace))
		if aceStart < aclStart || aceStart-aclStart > uintptr(aclSize-4) {
			return errors.New("ACE is outside its DACL")
		}
		available := aclSize - int(aceStart-aclStart)
		if int(ace.Header.AceSize) > available || ace.Header.AceSize < uint16(sidOffset)+8 {
			return errors.New("ACE has invalid bounds")
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE && ace.Header.AceType != windows.ACCESS_DENIED_ACE_TYPE {
			return errors.New("DACL contains unsupported, conditional or object ACE")
		}
		sidPointer := unsafe.Add(unsafe.Pointer(ace), sidOffset)
		sidBytes := unsafe.Slice((*byte)(sidPointer), int(ace.Header.AceSize)-int(sidOffset))
		sidLength := 8 + int(sidBytes[1])*4
		if sidLength > len(sidBytes) {
			return errors.New("ACE SID has invalid bounds")
		}
		sid := (*windows.SID)(sidPointer)
		if !sid.IsValid() {
			return errors.New("DACL contains an invalid SID")
		}
		sidLen := sid.Len()
		if sidLen != sidLength {
			return errors.New("ACE SID has invalid bounds")
		}
		if ace.Header.AceType == windows.ACCESS_DENIED_ACE_TYPE {
			continue
		}
		if ignoreInheritOnly && ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0 {
			continue
		}
		trustedSID := false
		for _, trustedSid := range trusted {
			if sid.Equals(trustedSid) {
				trustedSID = true
				break
			}
		}
		if sid.IsWellKnown(windows.WinCreatorOwnerRightsSid) {
			trustedSID = true
		}
		if trustedSID {
			continue
		}
		if ace.Mask&dangerous != 0 {
			return errors.New("DACL grants unsafe rights to an untrusted SID")
		}
	}
	return nil
}

func (dir *configDirectory) Close() error {
	if dir == nil || dir.file == nil {
		return nil
	}
	return dir.file.Close()
}

func (dir *configDirectory) sync() error {
	// Windows provides no supported handle-based directory flush primitive
	// equivalent to fsync on the directory. Publication is not claimed to flush
	// the directory merely by this method.
	return nil
}

func (dir *configDirectory) openSource(name string) (*os.File, error) {
	if err := validateWindowsLeaf(name); err != nil {
		return nil, fmt.Errorf("invalid config destination name: %w", err)
	}
	objectName, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return nil, err
	}
	oa := &windows.OBJECT_ATTRIBUTES{
		Length:        uint32(unsafe.Sizeof(windows.OBJECT_ATTRIBUTES{})),
		RootDirectory: windows.Handle(dir.file.Fd()),
		ObjectName:    objectName,
		Attributes:    windows.OBJ_DONT_REPARSE | windows.OBJ_CASE_INSENSITIVE,
	}
	var iosb windows.IO_STATUS_BLOCK
	var allocation int64
	var handle windows.Handle
	err = windows.NtCreateFile(&handle,
		windows.GENERIC_READ|windows.GENERIC_WRITE|windows.READ_CONTROL|windows.SYNCHRONIZE,
		oa, &iosb, &allocation, 0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		windows.FILE_OPEN,
		windows.FILE_NON_DIRECTORY_FILE|windows.FILE_SYNCHRONOUS_IO_NONALERT|windows.FILE_OPEN_REPARSE_POINT,
		0, 0)
	if isWindowsNotFound(err) {
		return nil, &os.PathError{Op: "open config without following reparse points", Path: name, Err: os.ErrNotExist}
	}
	if err != nil {
		return nil, &os.PathError{Op: "open config without following reparse points", Path: name, Err: err}
	}
	file := os.NewFile(uintptr(handle), name)
	if file == nil {
		return nil, errors.Join(errors.New("retain config source handle"), windows.CloseHandle(handle))
	}
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		return nil, errors.Join(err, file.Close())
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 ||
		info.FileAttributes&windows.FILE_ATTRIBUTE_DEVICE != 0 ||
		info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 ||
		info.NumberOfLinks != 1 {
		return nil, errors.Join(errors.New("config destination must be a regular file with one link"), file.Close())
	}
	return file, nil
}

func (dir *configDirectory) sourceMatches(name string, source *os.File) error {
	if err := verifyTrustedWindowsDirectory(windows.Handle(dir.file.Fd())); err != nil {
		return fmt.Errorf("config directory changed during update: %w", err)
	}
	current, err := dir.openSource(name)
	if source == nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err == nil {
			return errors.Join(errors.New("config destination appeared during update"), current.Close())
		}
		return err
	}
	if err != nil {
		return fmt.Errorf("config destination changed during update: %w", err)
	}
	same, identityErr := sameWindowsFile(windows.Handle(source.Fd()), windows.Handle(current.Fd()))
	closeErr := current.Close()
	if identityErr != nil || closeErr != nil {
		return errors.Join(identityErr, closeErr)
	}
	if !same {
		return errors.New("config destination changed during update")
	}
	return nil
}

func (dir *configDirectory) createStage(existing bool) (*configStage, error) {
	user, err := currentWindowsUserSID()
	if err != nil {
		return nil, err
	}
	for range 10 {
		path, err := newConfigTempPath(".")
		if err != nil {
			return nil, err
		}
		name := filepath.Base(path)
		if err := validateWindowsLeaf(name); err != nil {
			continue
		}
		descriptor, err := windows.SecurityDescriptorFromString("O:" + user.String() + "D:P")
		if err != nil {
			return nil, err
		}
		oaName, err := windows.NewNTUnicodeString(name)
		if err != nil {
			return nil, err
		}
		oa := &windows.OBJECT_ATTRIBUTES{
			Length:             uint32(unsafe.Sizeof(windows.OBJECT_ATTRIBUTES{})),
			RootDirectory:      windows.Handle(dir.file.Fd()),
			ObjectName:         oaName,
			Attributes:         windows.OBJ_DONT_REPARSE | windows.OBJ_CASE_INSENSITIVE,
			SecurityDescriptor: descriptor,
		}
		access := uint32(windows.GENERIC_READ | windows.GENERIC_WRITE | windows.DELETE |
			windows.WRITE_DAC | windows.READ_CONTROL | windows.SYNCHRONIZE)
		if existing {
			access |= windows.ACCESS_SYSTEM_SECURITY
		}
		var iosb windows.IO_STATUS_BLOCK
		var allocation int64
		var handle windows.Handle
		err = windows.NtCreateFile(&handle, access, oa, &iosb, &allocation, 0, 0,
			windows.FILE_CREATE,
			windows.FILE_NON_DIRECTORY_FILE|windows.FILE_SYNCHRONOUS_IO_NONALERT|windows.FILE_OPEN_REPARSE_POINT,
			0, 0)
		if isWindowsAlreadyExists(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		file := os.NewFile(uintptr(handle), name)
		if file == nil {
			return nil, errors.Join(errors.New("retain config staging handle"), deleteWindowsStageHandle(handle), windows.CloseHandle(handle))
		}
		if err := verifyWindowsInitialStage(handle, existing); err != nil {
			result := errors.Join(err, deleteWindowsStageHandle(handle), file.Close())
			return nil, result
		}
		return &configStage{parent: dir, file: file, fileName: name}, nil
	}
	return nil, errors.New("could not create a unique config staging file")
}

func verifyWindowsInitialStage(handle windows.Handle, existing bool) error {
	if err := verifyWindowsStageStatus(handle); err != nil {
		return err
	}
	if existing {
		if err := checkWindowsAudit(handle); err != nil {
			return err
		}
		var info windows.ByHandleFileInformation
		if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
			return err
		}
		if err := validateWindowsStagingEncryption(info.FileAttributes); err != nil {
			return err
		}
	}
	const identity = windows.OWNER_SECURITY_INFORMATION | windows.DACL_SECURITY_INFORMATION
	descriptor, err := windows.GetSecurityInfo(handle, windows.SE_FILE_OBJECT, identity)
	if err != nil {
		return err
	}
	if descriptor == nil {
		return errors.New("temporary config security descriptor is unavailable")
	}
	user, err := currentWindowsUserSID()
	if err != nil {
		return err
	}
	owner, _, err := descriptor.Owner()
	if err != nil {
		return err
	}
	if owner == nil || !owner.IsValid() || !owner.Equals(user) {
		return errors.New("temporary config is not owned by the current user")
	}
	control, _, err := descriptor.Control()
	if err != nil {
		return err
	}
	if control&windows.SE_DACL_PRESENT == 0 || control&windows.SE_DACL_PROTECTED == 0 {
		return errors.New("temporary config DACL is not protected")
	}
	dacl, _, err := descriptor.DACL()
	if err != nil {
		return err
	}
	if dacl == nil {
		return errors.New("temporary config has a null DACL")
	}
	if dacl.AceCount != 0 {
		return errors.New("temporary config DACL is not empty")
	}
	return nil
}

func verifyWindowsStageStatus(handle windows.Handle) error {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		return err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 ||
		info.FileAttributes&windows.FILE_ATTRIBUTE_DEVICE != 0 ||
		info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 ||
		info.NumberOfLinks != 1 {
		return errors.New("config staging is not a regular non-reparse file")
	}
	return rejectWindowsNamedStreams(handle)
}

func deleteWindowsStageHandle(handle windows.Handle) error {
	flags := uint32(windows.FILE_DISPOSITION_DELETE | windows.FILE_DISPOSITION_POSIX_SEMANTICS)
	var iosb windows.IO_STATUS_BLOCK
	if err := windows.NtSetInformationFile(handle, &iosb, (*byte)(unsafe.Pointer(&flags)),
		uint32(unsafe.Sizeof(flags)), windows.FileDispositionInformationEx); err != nil {
		return fmt.Errorf("remove temporary config file by handle: %w", err)
	}
	return nil
}

func (stage *configStage) publish(name string, existing bool) error {
	if err := validateWindowsLeaf(name); err != nil {
		return err
	}
	if err := verifyTrustedWindowsDirectory(windows.Handle(stage.parent.file.Fd())); err != nil {
		return fmt.Errorf("config directory changed during update: %w", err)
	}
	if err := verifyWindowsStageStatus(windows.Handle(stage.file.Fd())); err != nil {
		return fmt.Errorf("config staging changed during update: %w", err)
	}
	if existing {
		var info windows.ByHandleFileInformation
		if err := windows.GetFileInformationByHandle(windows.Handle(stage.file.Fd()), &info); err != nil {
			return err
		}
		if err := validateWindowsStagingEncryption(info.FileAttributes); err != nil {
			return err
		}
	}
	if unsafe.Sizeof(windows.Handle(0)) != 8 {
		return errors.New("Windows FILE_RENAME_INFORMATION_EX is unsupported on this architecture")
	}
	nameUTF16, err := windows.UTF16FromString(name)
	if err != nil {
		return err
	}
	nameUTF16 = nameUTF16[:len(nameUTF16)-1]
	nameBytes := len(nameUTF16) * 2
	if nameBytes == 0 || nameBytes > 65534 {
		return errors.New("invalid config target name length")
	}
	dummy := fileRenameInformationEx{}
	bufferSize := int(unsafe.Offsetof(dummy.FileName)) + nameBytes
	buffer := make([]byte, bufferSize)
	info := (*fileRenameInformationEx)(unsafe.Pointer(&buffer[0]))
	info.RootDirectory = windows.Handle(stage.parent.file.Fd())
	info.FileNameLength = uint32(nameBytes)
	if existing {
		info.Flags = windows.FILE_RENAME_REPLACE_IF_EXISTS | windows.FILE_RENAME_POSIX_SEMANTICS
	}
	dst := unsafe.Slice((*uint16)(unsafe.Pointer(&info.FileName[0])), len(nameUTF16))
	copy(dst, nameUTF16)

	var iosb windows.IO_STATUS_BLOCK
	if err := windows.NtSetInformationFile(windows.Handle(stage.file.Fd()), &iosb,
		&buffer[0], uint32(bufferSize), fileRenameInformationExClass); err != nil {
		if status, ok := err.(windows.NTStatus); ok {
			err = status.Errno()
		}
		return fmt.Errorf("publish config file by handle: %w", err)
	}
	stage.published = true
	return nil
}

func (*configStage) sync() error {
	// Windows has no supported directory flush equivalent.
	return nil
}

func (stage *configStage) Close() error {
	if stage == nil || stage.file == nil {
		return nil
	}
	var result error
	handle := windows.Handle(stage.file.Fd())
	if !stage.published {
		if err := deleteWindowsStageHandle(handle); err != nil {
			result = errors.Join(result, err)
		}
	}
	if err := stage.file.Close(); err != nil {
		result = errors.Join(result, err)
	}
	return result
}

func isWindowsNotFound(err error) bool {
	if err == nil {
		return false
	}
	status, ok := err.(windows.NTStatus)
	if ok {
		return status == windows.STATUS_NO_SUCH_FILE ||
			status == windows.STATUS_OBJECT_NAME_NOT_FOUND ||
			status == windows.STATUS_OBJECT_PATH_NOT_FOUND
	}
	return errors.Is(err, os.ErrNotExist)
}

func isWindowsAlreadyExists(err error) bool {
	if err == nil {
		return false
	}
	status, ok := err.(windows.NTStatus)
	if ok {
		return status == windows.STATUS_OBJECT_NAME_COLLISION ||
			status == windows.STATUS_OBJECT_NAME_EXISTS
	}
	return errors.Is(err, os.ErrExist)
}
