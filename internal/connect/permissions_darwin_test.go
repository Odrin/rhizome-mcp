//go:build darwin

package connect

import (
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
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

func TestDarwinRejectsDirectoryACLGrantingMutation(t *testing.T) {
	dir := t.TempDir()
	if output, err := exec.Command("/bin/chmod", "+a", "everyone allow add_file", dir).CombinedOutput(); err != nil {
		t.Fatalf("set directory ACL: %v: %s", err, output)
	}
	parent, err := openConfigDirectory(dir)
	if err == nil {
		if err := parent.Close(); err != nil {
			t.Error(err)
		}
		t.Fatal("directory ACL granting untrusted mutation was accepted")
	}
}

func TestDarwinThreadDirectoryIsIsolatedAndReset(t *testing.T) {
	original, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	dir := testConfigDirectory(t, t.TempDir())
	err = withDarwinDirectory(int(dir.file.Fd()), func() error {
		other := make(chan string, 1)
		go func() {
			current, err := os.Getwd()
			if err != nil {
				other <- ""
				return
			}
			other <- current
		}()
		if got := <-other; got != original {
			return fmt.Errorf("other goroutine cwd = %q, want %q", got, original)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := os.Getwd(); err != nil || got != original {
		t.Fatalf("cwd after thread reset = %q, %v", got, err)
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

func TestConnectRejectsUnpreservedDarwinSecurityAttributes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	original := []byte(`{"mcpServers":{}}`)
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := unix.Setxattr(path, "com.apple.quarantine", []byte("0081;00000000;rhizome-test;"), 0); err != nil {
		t.Fatal(err)
	}
	config := map[string]interface{}{"mcpServers": map[string]interface{}{"rhizome-mcp": map[string]interface{}{"command": "rhizome-mcp"}}}
	if err := mergeAndWriteJSONConfig(path, config, "mcpServers", "rhizome-mcp"); err == nil {
		t.Fatal("config update discarded a security attribute")
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != string(original) {
		t.Fatalf("rejected update changed original: %q, %v", data, err)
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
