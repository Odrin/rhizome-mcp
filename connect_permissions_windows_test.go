//go:build windows

package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestWindowsRenameInformationLayout(t *testing.T) {
	var info fileRenameInformationEx
	if unsafe.Sizeof(windows.Handle(0)) != 8 || unsafe.Offsetof(info.Flags) != 0 ||
		unsafe.Offsetof(info.RootDirectory) != 8 || unsafe.Offsetof(info.FileNameLength) != 16 ||
		unsafe.Offsetof(info.FileName) != 20 || unsafe.Sizeof(windowsFileID{}) != 24 {
		t.Fatal("Windows file information has an unexpected native layout")
	}
}

func TestWindowsFileIdentityUsesFullFileID(t *testing.T) {
	dir := t.TempDir()
	firstPath := filepath.Join(dir, "first")
	secondPath := filepath.Join(dir, "second")
	if err := os.WriteFile(firstPath, []byte("first"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secondPath, []byte("second"), 0o600); err != nil {
		t.Fatal(err)
	}
	first, err := os.Open(firstPath)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := os.Open(secondPath)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if same, err := sameWindowsFile(windows.Handle(first.Fd()), windows.Handle(first.Fd())); err != nil || !same {
		t.Fatalf("same handle identity = %v, %v", same, err)
	}
	if same, err := sameWindowsFile(windows.Handle(first.Fd()), windows.Handle(second.Fd())); err != nil || same {
		t.Fatalf("distinct file identity = %v, %v", same, err)
	}
}

func TestWindowsDirectoryDACLRejectsUntrustedMutation(t *testing.T) {
	trusted, err := trustedWindowsDirectorySIDs()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		sddl    string
		wantErr bool
	}{
		{"D:P(A;;FA;;;SY)(A;;FR;;;WD)", false},
		{"D:P(A;;FA;;;SY)(A;;0x2;;;WD)", true},
		{"D:P(D;;FA;;;WD)(A;;FA;;;SY)", false},
	} {
		descriptor, err := windows.SecurityDescriptorFromString(tc.sddl)
		if err != nil {
			t.Fatal(err)
		}
		dacl, _, err := descriptor.DACL()
		if err != nil {
			t.Fatal(err)
		}
		const mutationRights = windows.GENERIC_ALL | windows.GENERIC_WRITE | windows.DELETE |
			windows.WRITE_DAC | windows.WRITE_OWNER | 0x2 | 0x4 | 0x40
		err = validateWindowsDirectoryDACL(descriptor, dacl, trusted, mutationRights)
		if (err != nil) != tc.wantErr {
			t.Errorf("%s: error = %v, wantErr %v", tc.sddl, err, tc.wantErr)
		}
	}
}

func TestWindowsAncestorDACLRejectsUntrustedSecurityChanges(t *testing.T) {
	trusted, err := trustedWindowsDirectorySIDs()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		sddl    string
		wantErr bool
	}{
		{"D:P(A;;FA;;;SY)(A;;0x2;;;WD)", false},
		{"D:P(A;;FA;;;SY)(A;;0x40000;;;WD)", true},
		{"D:P(A;;FA;;;SY)(A;;0x40;;;WD)", true},
	} {
		descriptor, err := windows.SecurityDescriptorFromString(tc.sddl)
		if err != nil {
			t.Fatal(err)
		}
		dacl, _, err := descriptor.DACL()
		if err != nil {
			t.Fatal(err)
		}
		const securityRights = windows.GENERIC_ALL | windows.DELETE | windows.WRITE_DAC | windows.WRITE_OWNER | 0x40
		err = validateWindowsDirectoryDACL(descriptor, dacl, trusted, securityRights)
		if (err != nil) != tc.wantErr {
			t.Errorf("%s: error = %v, wantErr %v", tc.sddl, err, tc.wantErr)
		}
	}
}

func TestWindowsConfigPathSupportsNativeAndSlashForms(t *testing.T) {
	path := t.TempDir()
	for _, candidate := range []string{path, filepath.ToSlash(path), "."} {
		if _, _, err := resolveWindowsConfigPath(candidate); err != nil {
			t.Errorf("%q: %v", candidate, err)
		}
	}
}

func TestWindowsConfigTransactionRejectsParentJunction(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "target")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "junction")
	output, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput()
	if err != nil {
		t.Fatalf("create junction: %v: %s", err, output)
	}
	dir, err := openConfigDirectory(link)
	if err == nil {
		if err := dir.Close(); err != nil {
			t.Error(err)
		}
		t.Fatal("junction parent was accepted")
	}
}

func TestConnectConfigPreservesWindowsACL(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(`{"mcpServers":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	descriptor, err := windows.SecurityDescriptorFromString("D:P(D;;FR;;;AN)(A;;FA;;;" + user.User.Sid.String() + ")")
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := descriptor.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}
	const identity = windows.OWNER_SECURITY_INFORMATION | windows.GROUP_SECURITY_INFORMATION | windows.DACL_SECURITY_INFORMATION
	before, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, identity)
	if err != nil {
		t.Fatal(err)
	}
	config := map[string]interface{}{"mcpServers": map[string]interface{}{"rhizome-mcp": map[string]interface{}{"command": "rhizome-mcp"}}}
	if err := mergeAndWriteJSONConfig(path, config, "mcpServers", "rhizome-mcp"); err != nil {
		skipUnavailableWindowsAudit(t, err)
		t.Fatal(err)
	}
	after, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, identity)
	if err != nil {
		t.Fatal(err)
	}
	if before.String() == "" || after.String() != before.String() {
		t.Fatalf("security changed: %q != %q", before, after)
	}
}

func TestConnectConfigPreservesInheritedWindowsACL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"mcpServers":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	const identity = windows.OWNER_SECURITY_INFORMATION | windows.GROUP_SECURITY_INFORMATION | windows.DACL_SECURITY_INFORMATION
	before, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, identity)
	if err != nil {
		t.Fatal(err)
	}
	config := map[string]interface{}{"mcpServers": map[string]interface{}{"rhizome-mcp": map[string]interface{}{"command": "rhizome-mcp"}}}
	if err := mergeAndWriteJSONConfig(path, config, "mcpServers", "rhizome-mcp"); err != nil {
		skipUnavailableWindowsAudit(t, err)
		t.Fatal(err)
	}
	after, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, identity)
	if err != nil {
		t.Fatal(err)
	}
	if before.String() == "" || after.String() != before.String() {
		t.Fatalf("inherited security changed: %q != %q", before, after)
	}
}

func TestWindowsStagingCannotBeOpenedBeforeSecurityIsApplied(t *testing.T) {
	dir, err := openConfigDirectory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := dir.Close(); err != nil {
			t.Error(err)
		}
	}()
	stage, err := dir.createStage(false)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := stage.Close(); err != nil {
			t.Error(err)
		}
	}()
	probe, err := os.Open(filepath.Join(dir.path, stage.fileName))
	if err == nil {
		if err := probe.Close(); err != nil {
			t.Error(err)
		}
		t.Fatal("staging file can be opened before its target ACL is applied")
	}
	if !errors.Is(err, os.ErrPermission) && !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		t.Fatalf("open staging file: %v", err)
	}
}

func TestWindowsPrivateStagingCleanup(t *testing.T) {
	dir, err := openConfigDirectory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := dir.Close(); err != nil {
			t.Error(err)
		}
	}()
	stage, err := dir.createStage(false)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir.path, stage.fileName)
	if _, err := stage.file.WriteString("private"); err != nil {
		t.Fatal(err)
	}
	if err := setNewConfigSecurity(stage.file); err != nil {
		t.Fatal(err)
	}
	probe, err := os.Open(path)
	if err == nil {
		if err := probe.Close(); err != nil {
			t.Error(err)
		}
		t.Fatal("staging file became accessible before publication")
	}
	if !errors.Is(err, os.ErrPermission) && !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		t.Fatalf("open staging file after ACL restoration: %v", err)
	}
	closeErr := stage.Close()
	if closeErr != nil {
		t.Fatalf("remove staging: %v", closeErr)
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("staging file remains after cleanup: %v", err)
	}
}

func TestWindowsRejectsEncryptedReplacementStaging(t *testing.T) {
	if err := validateWindowsStagingEncryption(windows.FILE_ATTRIBUTE_ENCRYPTED | windows.FILE_ATTRIBUTE_ARCHIVE); err == nil {
		t.Fatal("encrypted staging was accepted for an unencrypted source")
	}
	if err := validateWindowsStagingEncryption(windows.FILE_ATTRIBUTE_ARCHIVE); err != nil {
		t.Fatalf("unencrypted staging was rejected: %v", err)
	}
}

func TestWindowsStreamMetadataValidation(t *testing.T) {
	streamInfo := func(name string) []byte {
		units := utf16.Encode([]rune(name))
		buf := make([]byte, 24+len(units)*2)
		binary.LittleEndian.PutUint32(buf[4:8], uint32(len(units)*2))
		for i, unit := range units {
			binary.LittleEndian.PutUint16(buf[24+i*2:], unit)
		}
		return buf
	}
	for _, name := range []string{"", "::$DATA"} {
		if err := validateWindowsStreamInfo(streamInfo(name)); err != nil {
			t.Errorf("default stream %q: %v", name, err)
		}
	}
	if err := validateWindowsStreamInfo(streamInfo(":private:$DATA")); err == nil {
		t.Fatal("named stream was accepted")
	}
	malformed := make([]byte, 24)
	binary.LittleEndian.PutUint32(malformed[4:8], ^uint32(0))
	if err := validateWindowsStreamInfo(malformed); err == nil {
		t.Fatal("invalid stream length was accepted")
	}
}

func TestWindowsNamedStreamsFailClosed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	original := []byte(`{"mcpServers":{}}`)
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	streamPath := path + ":rhizome-test"
	if err := os.WriteFile(streamPath, []byte("metadata"), 0o600); err != nil {
		t.Fatalf("create named stream: %v", err)
	}
	config := map[string]interface{}{"mcpServers": map[string]interface{}{"rhizome-mcp": map[string]interface{}{"command": "rhizome-mcp"}}}
	err := mergeAndWriteJSONConfig(path, config, "mcpServers", "rhizome-mcp")
	if err == nil || !strings.Contains(err.Error(), "named config data streams") {
		t.Fatalf("expected named stream refusal, got %v", err)
	}
	if data, err := os.ReadFile(path); err != nil || !bytes.Equal(data, original) {
		t.Fatalf("named stream refusal changed config: %q, %v", data, err)
	}
	if data, err := os.ReadFile(streamPath); err != nil || string(data) != "metadata" {
		t.Fatalf("named stream refusal changed stream: %q, %v", data, err)
	}
}

func TestWindowsAuditUnavailableFailsClosed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	original := []byte(`{"mcpServers":{}}`)
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	file, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	auditErr := checkWindowsSourceAudit(file)
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if auditErr == nil {
		t.Skip("process can inspect the audit ACL")
	}
	if !strings.Contains(auditErr.Error(), "audit ACL") {
		t.Fatalf("unexpected audit inspection error: %v", auditErr)
	}
	config := map[string]interface{}{"mcpServers": map[string]interface{}{"rhizome-mcp": map[string]interface{}{"command": "rhizome-mcp"}}}
	err = mergeAndWriteJSONConfig(path, config, "mcpServers", "rhizome-mcp")
	if err == nil || !strings.Contains(err.Error(), "audit ACL") {
		t.Fatalf("expected audit ACL refusal, got %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(after, original) {
		t.Fatalf("audit refusal changed original: %s (%v)", after, err)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("audit refusal created staging files: %v", entries)
	}
}

func TestWindowsAuditEntriesFailClosed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	original := []byte(`{"mcpServers":{}}`)
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	file, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	auditErr := checkWindowsSourceAudit(file)
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if auditErr != nil {
		t.Skipf("process cannot set audit ACLs: %v", auditErr)
	}
	descriptor, err := windows.SecurityDescriptorFromString("S:(AU;SA;FR;;;WD)")
	if err != nil {
		t.Fatal(err)
	}
	sacl, _, err := descriptor.SACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.SACL_SECURITY_INFORMATION, nil, nil, nil, sacl); err != nil {
		t.Fatal(err)
	}
	config := map[string]interface{}{"mcpServers": map[string]interface{}{"rhizome-mcp": map[string]interface{}{"command": "rhizome-mcp"}}}
	err = mergeAndWriteJSONConfig(path, config, "mcpServers", "rhizome-mcp")
	if err == nil || !strings.Contains(err.Error(), "cannot safely preserve config audit ACL") {
		t.Fatalf("expected audit ACL refusal, got %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(after, original) {
		t.Fatalf("audit refusal changed original: %s (%v)", after, err)
	}
}

func TestWindowsPrivilegedExistingConfigUpdate(t *testing.T) {
	const childEnv = "RHIZOME_TEST_WINDOWS_AUDIT_CHILD"
	if os.Getenv(childEnv) != "1" {
		executable, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(executable, "-test.run=^TestWindowsPrivilegedExistingConfigUpdate$", "-test.v")
		cmd.Env = append(os.Environ(), childEnv+"=1")
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("privileged Windows config test failed: %v\n%s", err, output)
		}
		if strings.Contains(string(output), "--- SKIP:") {
			t.Skip("Windows security privilege is unavailable")
		}
		return
	}
	enabled, err := enableWindowsAuditPrivilege()
	if err != nil {
		t.Fatal(err)
	}
	if !enabled {
		if os.Getenv("CI") != "" {
			t.Fatal("CI must provide SeSecurityPrivilege to verify privileged Windows config updates")
		}
		t.Skip("process token does not have SeSecurityPrivilege")
	}
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"mcpServers":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	const identity = windows.OWNER_SECURITY_INFORMATION | windows.GROUP_SECURITY_INFORMATION | windows.DACL_SECURITY_INFORMATION
	before, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, identity)
	if err != nil {
		t.Fatal(err)
	}
	config := map[string]interface{}{"mcpServers": map[string]interface{}{"rhizome-mcp": map[string]interface{}{"command": "rhizome-mcp"}}}
	if err := mergeAndWriteJSONConfig(path, config, "mcpServers", "rhizome-mcp"); err != nil {
		t.Fatalf("privileged config update: %v", err)
	}
	after, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, identity)
	if err != nil {
		t.Fatal(err)
	}
	if before.String() == "" || after.String() != before.String() {
		t.Fatalf("security changed: %q != %q", before, after)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	audit, err := windows.SecurityDescriptorFromString("S:(AU;SA;FR;;;WD)")
	if err != nil {
		t.Fatal(err)
	}
	sacl, _, err := audit.SACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.SACL_SECURITY_INFORMATION, nil, nil, nil, sacl); err != nil {
		t.Fatal(err)
	}
	err = mergeAndWriteJSONConfig(path, config, "mcpServers", "rhizome-mcp")
	if err == nil || !strings.Contains(err.Error(), "cannot safely preserve config audit ACL") {
		t.Fatalf("expected audit ACL refusal, got %v", err)
	}
	if afterData, err := os.ReadFile(path); err != nil || !bytes.Equal(afterData, data) {
		t.Fatalf("audit refusal changed config: %q, %v", afterData, err)
	}
}

func enableWindowsAuditPrivilege() (enabled bool, resultErr error) {
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ADJUST_PRIVILEGES|windows.TOKEN_QUERY, &token); err != nil {
		return false, err
	}
	defer func() { resultErr = errors.Join(resultErr, token.Close()) }()
	name, err := windows.UTF16PtrFromString("SeSecurityPrivilege")
	if err != nil {
		return false, err
	}
	var luid windows.LUID
	if err := windows.LookupPrivilegeValue(nil, name, &luid); err != nil {
		return false, err
	}
	privileges := windows.Tokenprivileges{
		PrivilegeCount: 1,
		Privileges:     [1]windows.LUIDAndAttributes{{Luid: luid, Attributes: windows.SE_PRIVILEGE_ENABLED}},
	}
	if err := windows.AdjustTokenPrivileges(token, false, &privileges, 0, nil, nil); err != nil {
		return false, err
	}
	var size uint32
	if err := windows.GetTokenInformation(token, windows.TokenPrivileges, nil, 0, &size); err != nil && !errors.Is(err, windows.ERROR_INSUFFICIENT_BUFFER) {
		return false, err
	}
	if size < 4 || size > 1<<20 {
		return false, errors.New("invalid Windows token privilege data size")
	}
	data := make([]byte, size)
	if err := windows.GetTokenInformation(token, windows.TokenPrivileges, &data[0], size, &size); err != nil {
		return false, err
	}
	count := binary.LittleEndian.Uint32(data[:4])
	if uint64(count) > uint64((len(data)-4)/12) {
		return false, errors.New("invalid Windows token privilege data")
	}
	for i := uint32(0); i < count; i++ {
		entry := data[4+int(i)*12:]
		if binary.LittleEndian.Uint32(entry[:4]) == luid.LowPart &&
			int32(binary.LittleEndian.Uint32(entry[4:8])) == luid.HighPart &&
			binary.LittleEndian.Uint32(entry[8:12])&windows.SE_PRIVILEGE_ENABLED != 0 {
			return true, nil
		}
	}
	return false, nil
}

func TestConnectNewWindowsConfigHasPrivateACL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	config := map[string]interface{}{"mcpServers": map[string]interface{}{"rhizome-mcp": map[string]interface{}{"command": "rhizome-mcp"}}}
	if err := mergeAndWriteJSONConfig(path, config, "mcpServers", "rhizome-mcp"); err != nil {
		t.Fatal(err)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	expected, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;" + user.User.Sid.String() + ")")
	if err != nil {
		t.Fatal(err)
	}
	actual, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	if expected.String() == "" || actual.String() != expected.String() {
		t.Fatalf("new config ACL is not private: %q; want %q", actual, expected)
	}
}
