//go:build linux

package connect

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func linuxTestACL(ownerPermissions uint32) []byte {
	acl := make([]byte, 4+5*8)
	binary.LittleEndian.PutUint32(acl, 2)
	entries := [][3]uint32{
		{1, ownerPermissions, ^uint32(0)},
		{2, 0, 65534},
		{4, 4, ^uint32(0)},
		{16, 4, ^uint32(0)},
		{32, 4, ^uint32(0)},
	}
	for i, entry := range entries {
		offset := 4 + i*8
		binary.LittleEndian.PutUint16(acl[offset:], uint16(entry[0]))
		binary.LittleEndian.PutUint16(acl[offset+2:], uint16(entry[1]))
		binary.LittleEndian.PutUint32(acl[offset+4:], entry[2])
	}
	return acl
}

func TestConnectConfigPreservesLinuxACL(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(`{"mcpServers":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	file, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	acl := linuxTestACL(6)
	aclErr := unix.Fsetxattr(int(file.Fd()), linuxAccessACL, acl, 0)
	closeErr := file.Close()
	if aclErr != nil || closeErr != nil {
		t.Fatalf("set ACL: %v; close: %v", aclErr, closeErr)
	}
	config := map[string]interface{}{"mcpServers": map[string]interface{}{"rhizome-mcp": map[string]interface{}{"command": "rhizome-mcp"}}}
	if err := mergeAndWriteJSONConfig(path, config, "mcpServers", "rhizome-mcp"); err != nil {
		t.Fatal(err)
	}
	file, err = os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	got, err := readLinuxACL(file)
	if err != nil || !bytes.Equal(got, acl) {
		t.Fatalf("ACL changed: %x != %x, err=%v", got, acl, err)
	}
}

func TestConnectNewLinuxConfigClearsInheritedACL(t *testing.T) {
	dir := t.TempDir()
	if err := unix.Setxattr(dir, "system.posix_acl_default", linuxTestACL(7), 0); err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(dir, "config.json")
	config := map[string]interface{}{"mcpServers": map[string]interface{}{"rhizome-mcp": map[string]interface{}{"command": "rhizome-mcp"}}}
	if err := mergeAndWriteJSONConfig(path, config, "mcpServers", "rhizome-mcp"); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	got, err := readLinuxACL(file)
	if err != nil || got != nil {
		t.Fatalf("new config inherited ACL: %x, err=%v", got, err)
	}
	info, err := file.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("new config mode=%v", info.Mode().Perm())
	}
}

func TestConnectNewLinuxConfigRejectsRestrictiveDefaultACL(t *testing.T) {
	dir := t.TempDir()
	if err := unix.Setxattr(dir, "system.posix_acl_default", linuxTestACL(6), 0); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config.json")
	config := map[string]interface{}{"mcpServers": map[string]interface{}{"rhizome-mcp": map[string]interface{}{"command": "rhizome-mcp"}}}
	err := mergeAndWriteJSONConfig(path, config, "mcpServers", "rhizome-mcp")
	if err == nil || !strings.Contains(err.Error(), "config staging directory is not private") {
		t.Fatalf("expected restrictive ACL refusal, got %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("refusal left files in config directory: %v, %v", entries, err)
	}
}

func TestLinuxStagingCannotBeOpenedBeforeSecurityIsApplied(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root bypasses file access checks")
	}
	dir := t.TempDir()
	if err := unix.Setxattr(dir, "system.posix_acl_default", linuxTestACL(7), 0); err != nil {
		t.Fatal(err)
	}
	parent, err := openConfigDirectory(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer parent.Close()
	stage, err := parent.createStage(false)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := stage.Close(); err != nil {
			t.Error(err)
		}
	}()
	probe, err := os.Open(filepath.Join(dir, stage.dirName, stage.fileName))
	if err == nil {
		if err := probe.Close(); err != nil {
			t.Error(err)
		}
		t.Fatal("staging file can be opened before its target ACL is applied")
	}
	if !os.IsPermission(err) {
		t.Fatalf("open staging file: %v", err)
	}
}
