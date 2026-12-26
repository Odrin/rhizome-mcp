//go:build windows

package connect

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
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
		err = validateWindowsDACL(descriptor, dacl, trusted, mutationRights, true)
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
		err = validateWindowsDACL(descriptor, dacl, trusted, securityRights, true)
		if (err != nil) != tc.wantErr {
			t.Errorf("%s: error = %v, wantErr %v", tc.sddl, err, tc.wantErr)
		}
	}
}

func TestWindowsPrivateConfigDACL(t *testing.T) {
	user, err := currentWindowsUserSID()
	if err != nil {
		t.Fatal(err)
	}
	userSID := user.String()
	otherSID := "SY"
	if user.IsWellKnown(windows.WinLocalSystemSid) {
		otherSID = "BA"
	}
	for _, tc := range []struct {
		name    string
		sddl    string
		wantErr bool
	}{
		{"owner only", "O:" + userSID + "D:P(A;;FA;;;" + userSID + ")", false},
		{"owner rights", "O:" + userSID + "D:P(A;;FA;;;OW)", false},
		{"deny everyone", "O:" + userSID + "D:P(D;;FA;;;WD)(A;;FA;;;" + userSID + ")", false},
		{"everyone read", "O:" + userSID + "D:P(A;;FA;;;" + userSID + ")(A;;FR;;;WD)", true},
		{"other privileged access", "O:" + userSID + "D:P(A;;FA;;;" + userSID + ")(A;;FA;;;" + otherSID + ")", true},
		{"inherit-only grant", "O:" + userSID + "D:P(A;;FA;;;" + userSID + ")(A;IO;FR;;;WD)", true},
		{"unprotected", "O:" + userSID + "D:(A;;FA;;;" + userSID + ")", true},
		{"other owner", "O:" + otherSID + "D:P(A;;FA;;;" + userSID + ")", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			descriptor, err := windows.SecurityDescriptorFromString(tc.sddl)
			if err != nil {
				t.Fatal(err)
			}
			err = validateWindowsPrivateConfigDACL(descriptor, user)
			if (err != nil) != tc.wantErr {
				t.Fatalf("error = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}

func TestNewWindowsConfigDACLChecksAccessNotSDDL(t *testing.T) {
	user, err := currentWindowsUserSID()
	if err != nil {
		t.Fatal(err)
	}
	owner := "O:" + user.String()
	full := "(A;;FA;;;" + user.String() + ")"
	for _, tc := range []struct {
		name    string
		sddl    string
		wantErr bool
	}{
		{"protected with auto-inheritance metadata", owner + "D:PAI" + full, false},
		{"unprotected", owner + "D:AI" + full, true},
		{"inherited grant", owner + "D:P(A;ID;FA;;;" + user.String() + ")", true},
		{"read only", owner + "D:P(A;;FR;;;" + user.String() + ")", true},
		{"owner rights alias", owner + "D:P(A;;FA;;;OW)", true},
		{"shared", owner + "D:P" + full + "(A;;FR;;;WD)", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			descriptor, err := windows.SecurityDescriptorFromString(tc.sddl)
			if err != nil {
				t.Fatal(err)
			}
			if err := validateNewWindowsConfigDACL(descriptor, user); (err != nil) != tc.wantErr {
				t.Fatalf("new config DACL validation = %v, want error %v", err, tc.wantErr)
			}
		})
	}
}

func setWindowsTestConfigDACL(t *testing.T, path, sddl string, protected bool) {
	t.Helper()
	user, err := currentWindowsUserSID()
	if err != nil {
		t.Fatal(err)
	}
	descriptor, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := descriptor.DACL()
	if err != nil {
		t.Fatal(err)
	}
	flags := windows.SECURITY_INFORMATION(windows.OWNER_SECURITY_INFORMATION | windows.DACL_SECURITY_INFORMATION)
	if protected {
		flags |= windows.PROTECTED_DACL_SECURITY_INFORMATION
	} else {
		flags |= windows.UNPROTECTED_DACL_SECURITY_INFORMATION
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, flags, user, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}
}

func setTestConfigPrivate(t *testing.T, path string) {
	t.Helper()
	user, err := currentWindowsUserSID()
	if err != nil {
		t.Fatal(err)
	}
	setWindowsTestConfigDACL(t, path, "D:P(A;;FA;;;"+user.String()+")", true)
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
	user, err := currentWindowsUserSID()
	if err != nil {
		t.Fatal(err)
	}
	setWindowsTestConfigDACL(t, path, "D:P(D;;FR;;;AN)(A;;FA;;;"+user.String()+")", true)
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

func TestConnectConfigRejectsInheritedWindowsACL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	original := []byte(`{"mcpServers":{}}`)
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	user, err := currentWindowsUserSID()
	if err != nil {
		t.Fatal(err)
	}
	setWindowsTestConfigDACL(t, path, "D:(A;;FA;;;"+user.String()+")", false)
	const identity = windows.OWNER_SECURITY_INFORMATION | windows.GROUP_SECURITY_INFORMATION | windows.DACL_SECURITY_INFORMATION
	before, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, identity)
	if err != nil {
		t.Fatal(err)
	}
	config := map[string]interface{}{"mcpServers": map[string]interface{}{"rhizome-mcp": map[string]interface{}{"command": "rhizome-mcp"}}}
	err = mergeAndWriteJSONConfig(path, config, "mcpServers", "rhizome-mcp")
	if err != nil {
		skipUnavailableWindowsAudit(t, err)
	}
	if err == nil || !strings.Contains(err.Error(), "config DACL must be protected from inheritance") {
		t.Fatalf("expected unprotected DACL refusal, got %v", err)
	}
	after, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, identity)
	if err != nil {
		t.Fatal(err)
	}
	if before.String() == "" || after.String() != before.String() {
		t.Fatalf("refusal changed security: %q != %q", before, after)
	}
	if data, err := os.ReadFile(path); err != nil || !bytes.Equal(data, original) {
		t.Fatalf("refusal changed config: %q, %v", data, err)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil || len(entries) != 1 {
		t.Fatalf("refusal created staging files: %v, %v", entries, err)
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
	closed := false
	defer func() {
		if !closed {
			if err := stage.Close(); err != nil {
				t.Error(err)
			}
		}
	}()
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
	closed = true
	if err := stage.Close(); err != nil {
		t.Fatalf("remove staging: %v", err)
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("staging file remains after cleanup: %v", err)
	}
}

func TestWindowsCrashLeavesPrivateStaging(t *testing.T) {
	const childEnv = "RHIZOME_TEST_WINDOWS_CRASH_DIR"
	if dirPath := os.Getenv(childEnv); dirPath != "" {
		enabled, err := enableWindowsAuditPrivilege()
		if err != nil {
			t.Fatal(err)
		}
		if !enabled {
			if os.Getenv("CI") != "" {
				t.Fatal("CI must provide SeSecurityPrivilege to verify crash staging")
			}
			if _, err := fmt.Fprintln(os.Stdout, "SKIP:Windows security privilege is unavailable"); err != nil {
				t.Fatal(err)
			}
			return
		}
		dir, err := openConfigDirectory(dirPath)
		if err != nil {
			t.Fatal(err)
		}
		source, err := dir.openSource("config.json")
		if err != nil {
			t.Fatal(err)
		}
		security, err := captureConfigSecurity(source)
		if err != nil {
			t.Fatal(err)
		}
		stage, err := dir.createStage(true)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := stage.file.WriteString("staged secret"); err != nil {
			t.Fatal(err)
		}
		if err := security.restore(stage.file); err != nil {
			t.Fatal(err)
		}
		if _, err := fmt.Fprintln(os.Stdout, "READY:"+stage.fileName); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Minute)
		t.Fatal("parent did not terminate crash test subprocess")
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	original := []byte(`{"mcpServers":{}}`)
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	setTestConfigPrivate(t, path)
	const identity = windows.OWNER_SECURITY_INFORMATION | windows.DACL_SECURITY_INFORMATION
	expected, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, identity)
	if err != nil {
		t.Fatal(err)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable, "-test.run=^TestWindowsCrashLeavesPrivateStaging$")
	cmd.Env = append(os.Environ(), childEnv+"="+dir)
	cmd.Stderr = os.Stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
				t.Errorf("terminate crash test subprocess: %v", err)
			}
			if err := cmd.Wait(); err == nil {
				t.Error("terminated subprocess exited successfully")
			}
		}
	}()
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		t.Fatalf("read crash test readiness: %v; output=%q", err, line)
	}
	line = strings.TrimSpace(line)
	if strings.HasPrefix(line, "SKIP:") {
		if err := cmd.Wait(); err != nil {
			t.Fatalf("crash test subprocess: %v", err)
		}
		t.Skip(strings.TrimPrefix(line, "SKIP:"))
	}
	name := strings.TrimPrefix(line, "READY:")
	if !strings.HasPrefix(line, "READY:") || filepath.Base(name) != name || !strings.HasPrefix(name, ".rhizome-config-") {
		t.Fatalf("unexpected crash test readiness %q", line)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err == nil {
		t.Fatal("terminated subprocess exited successfully")
	}
	if data, err := os.ReadFile(path); err != nil || !bytes.Equal(data, original) {
		t.Fatalf("crash changed original config: %q, %v", data, err)
	}
	stagePath := filepath.Join(dir, name)
	if data, err := os.ReadFile(stagePath); err != nil || string(data) != "staged secret" {
		t.Fatalf("crash staging contents: %q, %v", data, err)
	}
	actual, err := windows.GetNamedSecurityInfo(stagePath, windows.SE_FILE_OBJECT, identity)
	if err != nil {
		t.Fatal(err)
	}
	user, err := currentWindowsUserSID()
	if err != nil {
		t.Fatal(err)
	}
	if err := validateWindowsPrivateConfigDACL(actual, user); err != nil {
		t.Fatalf("crash staging is not private: %v", err)
	}
	if actual.String() != expected.String() {
		t.Fatalf("crash staging security = %q, want %q", actual, expected)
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
	setTestConfigPrivate(t, path)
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
	for _, tc := range []struct {
		name      string
		sddl      string
		protected bool
		want      string
	}{
		{"shared", "D:P(A;;FA;;;" + currentUserSID(t) + ")(A;;FR;;;WD)", true, "config DACL is not private"},
		{"unprotected", "D:(A;;FA;;;" + currentUserSID(t) + ")", false, "config DACL must be protected from inheritance"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "config.json")
			original := []byte(`{"mcpServers":{}}`)
			if err := os.WriteFile(path, original, 0o600); err != nil {
				t.Fatal(err)
			}
			setWindowsTestConfigDACL(t, path, tc.sddl, tc.protected)
			err := mergeAndWriteJSONConfig(path, config, "mcpServers", "rhizome-mcp")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected private staging refusal, got %v", err)
			}
			if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, original) {
				t.Fatalf("refusal changed config: %q, %v", got, err)
			}
			entries, err := os.ReadDir(dir)
			if err != nil || len(entries) != 1 {
				t.Fatalf("refusal created staging files: %v, %v", entries, err)
			}
		})
	}
}

func currentUserSID(t *testing.T) string {
	t.Helper()
	user, err := currentWindowsUserSID()
	if err != nil {
		t.Fatal(err)
	}
	return user.String()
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
	user, err := currentWindowsUserSID()
	if err != nil {
		t.Fatal(err)
	}
	actual, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	if err := validateNewWindowsConfigDACL(actual, user); err != nil {
		t.Fatalf("published config ACL is not private: %v", err)
	}
}
