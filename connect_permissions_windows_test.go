//go:build windows

package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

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
	temp, err := createPrivateConfigTemp(t.TempDir(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := removeOpenConfigTemp(temp); err != nil {
			t.Error(err)
		}
		if err := temp.Close(); err != nil {
			t.Error(err)
		}
	}()
	probe, err := os.Open(temp.Name())
	if err == nil {
		if err := probe.Close(); err != nil {
			t.Error(err)
		}
		t.Fatal("staging file can be opened before its target ACL is applied")
	}
	if !errors.Is(err, os.ErrPermission) {
		t.Fatalf("open staging file: %v", err)
	}
}

func TestWindowsPrivateStagingCleanup(t *testing.T) {
	temp, err := createPrivateConfigTemp(t.TempDir(), false)
	if err != nil {
		t.Fatal(err)
	}
	path := temp.Name()
	if _, err := temp.WriteString("private"); err != nil {
		t.Fatal(err)
	}
	removeErr := removeOpenConfigTemp(temp)
	closeErr := temp.Close()
	if removeErr != nil || closeErr != nil {
		t.Fatalf("remove staging: %v; close: %v", removeErr, closeErr)
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("staging file remains after cleanup: %v", err)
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
