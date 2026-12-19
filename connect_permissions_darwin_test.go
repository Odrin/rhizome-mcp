//go:build darwin

package main

import (
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestConnectConfigPreservesDarwinACL(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(`{"mcpServers":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if output, err := exec.Command("/bin/chmod", "+a", "user:nobody deny read", path).CombinedOutput(); err != nil {
		t.Fatalf("set ACL: %v: %s", err, output)
	}
	readSecurity := func() []byte {
		t.Helper()
		file, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		security, err := readDarwinSecurity(file)
		if err != nil {
			t.Fatal(err)
		}
		return security
	}
	before := readSecurity()
	config := map[string]interface{}{"mcpServers": map[string]interface{}{"rhizome-mcp": map[string]interface{}{"command": "rhizome-mcp"}}}
	if err := mergeAndWriteJSONConfig(path, config, "mcpServers", "rhizome-mcp"); err != nil {
		t.Fatal(err)
	}
	if after := readSecurity(); string(before) != string(after) {
		t.Fatalf("ACL changed: %x != %x", before, after)
	}
}

func TestConnectNewDarwinConfigClearsInheritedACL(t *testing.T) {
	dir := t.TempDir()
	if output, err := exec.Command("/bin/chmod", "+a", "everyone allow read,file_inherit", dir).CombinedOutput(); err != nil {
		t.Fatalf("set inherited ACL: %v: %s", err, output)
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
	security, err := readDarwinSecurity(file)
	if err != nil {
		t.Fatal(err)
	}
	aclLength := binary.LittleEndian.Uint32(security[4:8])
	if aclLength != 0 && (aclLength != 44 || len(security) < 52 || binary.LittleEndian.Uint32(security[44:48]) != 0) {
		t.Fatalf("new config inherited ACL: %x", security)
	}
}

func TestDarwinStagingCannotBeOpenedBeforeSecurityIsApplied(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root bypasses file access checks")
	}
	dir := t.TempDir()
	if output, err := exec.Command("/bin/chmod", "+a", "everyone allow read,file_inherit", dir).CombinedOutput(); err != nil {
		t.Fatalf("set inherited ACL: %v: %s", err, output)
	}
	temp, err := createPrivateConfigTemp(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := temp.Close(); err != nil {
			t.Error(err)
		}
		if err := os.Remove(temp.Name()); err != nil {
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
	if !os.IsPermission(err) {
		t.Fatalf("open staging file: %v", err)
	}
}

func TestConnectConfigPreservesInheritedDarwinACL(t *testing.T) {
	dir := t.TempDir()
	if output, err := exec.Command("/bin/chmod", "+a", "everyone allow read,file_inherit", dir).CombinedOutput(); err != nil {
		t.Fatalf("set inherited ACL: %v: %s", err, output)
	}
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(`{"mcpServers":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	before, readErr := readDarwinSecurity(file)
	closeErr := file.Close()
	if readErr != nil || closeErr != nil {
		t.Fatalf("read security: %v; close: %v", readErr, closeErr)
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
	after, err := readDarwinSecurity(file)
	if err != nil || string(before) != string(after) {
		t.Fatalf("inherited security changed: %x != %x, err=%v", before, after, err)
	}
}

func TestDarwinSecurityMetadataCopy(t *testing.T) {
	dir := t.TempDir()
	source, err := os.Create(filepath.Join(dir, "source"))
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	destination, err := os.Create(filepath.Join(dir, "destination"))
	if err != nil {
		t.Fatal(err)
	}
	defer destination.Close()
	if output, err := exec.Command("/bin/chmod", "+a", "everyone deny writeattr", source.Name()).CombinedOutput(); err != nil {
		t.Fatalf("set ACL: %v: %s", err, output)
	}
	security, err := readDarwinSecurity(source)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeDarwinSecurity(destination, security); err != nil {
		t.Fatalf("%v: metadata %x", err, security)
	}
	copied, err := readDarwinSecurity(destination)
	if err != nil {
		t.Fatal(err)
	}
	if string(copied) != string(security) {
		t.Fatalf("security mismatch: %x != %x", copied, security)
	}
}

func TestDarwinSecurityMetadataClearsInheritedACL(t *testing.T) {
	dir := t.TempDir()
	source, err := os.Create(filepath.Join(dir, "source"))
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	destination, err := os.Create(filepath.Join(dir, "destination"))
	if err != nil {
		t.Fatal(err)
	}
	defer destination.Close()
	if output, err := exec.Command("/bin/chmod", "+a", "everyone allow read", destination.Name()).CombinedOutput(); err != nil {
		t.Fatalf("set ACL: %v: %s", err, output)
	}
	security, err := readDarwinSecurity(source)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeDarwinSecurity(destination, security); err != nil {
		t.Fatalf("%v: metadata %x", err, security)
	}
	copied, err := readDarwinSecurity(destination)
	if err != nil {
		t.Fatal(err)
	}
	if string(copied) != string(security) {
		t.Fatalf("security mismatch: %x != %x", copied, security)
	}
}
