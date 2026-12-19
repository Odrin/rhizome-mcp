//go:build windows

package main

import (
	"os"
	"path/filepath"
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
