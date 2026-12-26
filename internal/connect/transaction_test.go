//go:build darwin || linux || windows

package connect

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

func testConfigDirectory(t *testing.T, path string) *configDirectory {
	t.Helper()
	dir, err := openConfigDirectory(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := dir.Close(); err != nil {
			t.Error(err)
		}
	})
	return dir
}

func testConfigStage(t *testing.T, dir *configDirectory, data string) (*configStage, func() error) {
	t.Helper()
	stage, err := dir.createStage(false)
	if err != nil {
		t.Fatal(err)
	}
	closed := false
	closeStage := func() error {
		if closed {
			return nil
		}
		closed = true
		return stage.Close()
	}
	t.Cleanup(func() {
		if err := closeStage(); err != nil {
			t.Error(err)
		}
	})
	if _, err := stage.file.WriteString(data); err != nil {
		t.Fatal(err)
	}
	if err := setNewConfigSecurity(stage.file); err != nil {
		t.Fatal(err)
	}
	if err := stage.file.Sync(); err != nil {
		t.Fatal(err)
	}
	return stage, closeStage
}

func TestConfigTransactionDoesNotReplaceNewCompetitor(t *testing.T) {
	path := t.TempDir()
	dir := testConfigDirectory(t, path)
	if err := dir.sourceMatches("config.json", nil); err != nil {
		t.Fatal(err)
	}
	stage, _ := testConfigStage(t, dir, "staged")
	target := filepath.Join(path, "config.json")
	if err := os.WriteFile(target, []byte("competitor"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := stage.publish("config.json", false); err == nil {
		t.Fatal("publication replaced a concurrently created file")
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "competitor" {
		t.Fatalf("competitor changed: %q, %v", got, err)
	}
}

func TestConfigTransactionPinsRenamedParent(t *testing.T) {
	t.Run("before staging", func(t *testing.T) {
		testConfigTransactionPinsRenamedParent(t, false)
	})
	// Windows refuses to rename a directory containing an open file.
	if runtime.GOOS != "windows" {
		t.Run("after staging", func(t *testing.T) {
			testConfigTransactionPinsRenamedParent(t, true)
		})
	}
}

func testConfigTransactionPinsRenamedParent(t *testing.T, stageBeforeRename bool) {
	t.Helper()
	root := t.TempDir()
	path := filepath.Join(root, "parent")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	dir := testConfigDirectory(t, path)
	var stage *configStage
	var closeStage func() error
	if stageBeforeRename {
		stage, closeStage = testConfigStage(t, dir, "staged")
	}
	moved := filepath.Join(root, "moved")
	if err := os.Rename(path, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	foreign := filepath.Join(path, "config.json")
	if err := os.WriteFile(foreign, []byte("foreign"), 0o600); err != nil {
		t.Fatal(err)
	}
	if stage == nil {
		stage, closeStage = testConfigStage(t, dir, "staged")
	}
	if err := stage.publish("config.json", false); err != nil {
		t.Fatal(err)
	}
	if err := closeStage(); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(foreign); err != nil || string(got) != "foreign" {
		t.Fatalf("replacement directory changed: %q, %v", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(moved, "config.json")); err != nil || string(got) != "staged" {
		t.Fatalf("pinned directory not updated: %q, %v", got, err)
	}
}

func TestConfigTransactionRejectsSourceSymlinkAndHardlink(t *testing.T) {
	for _, kind := range []string{"symlink", "hardlink"} {
		t.Run(kind, func(t *testing.T) {
			path := t.TempDir()
			dir := testConfigDirectory(t, path)
			target := filepath.Join(path, "target")
			if err := os.WriteFile(target, []byte("original"), 0o600); err != nil {
				t.Fatal(err)
			}
			link := filepath.Join(path, "config.json")
			var err error
			if kind == "symlink" {
				err = os.Symlink(target, link)
			} else {
				err = os.Link(target, link)
			}
			if err != nil {
				t.Skipf("%s unavailable: %v", kind, err)
			}
			if file, err := dir.openSource("config.json"); err == nil {
				if err := file.Close(); err != nil {
					t.Error(err)
				}
				t.Fatalf("%s source was accepted", kind)
			}
			if got, err := os.ReadFile(target); err != nil || string(got) != "original" {
				t.Fatalf("linked target changed: %q, %v", got, err)
			}
		})
	}
}

func TestConfigTransactionRejectsSymlinkedParent(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "target")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	dir, err := openConfigDirectory(link)
	if err == nil {
		if err := dir.Close(); err != nil {
			t.Error(err)
		}
		t.Fatal("symlinked parent was accepted")
	}
}

func TestConfigTransactionDetectsSourceSubstitution(t *testing.T) {
	path := t.TempDir()
	name := "config.json"
	target := filepath.Join(path, name)
	if err := os.WriteFile(target, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := testConfigDirectory(t, path)
	source, err := dir.openSource(name)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	if err := os.Rename(target, filepath.Join(path, "original")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("competitor"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := dir.sourceMatches(name, source); err == nil {
		t.Fatal("source substitution was accepted")
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "competitor" {
		t.Fatalf("competitor changed: %q, %v", got, err)
	}
}

func TestConfigTransactionDetectsSourceChanges(t *testing.T) {
	path := t.TempDir()
	name := "config.json"
	target := filepath.Join(path, name)
	if err := os.WriteFile(target, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	setTestConfigPrivate(t, target)
	dir := testConfigDirectory(t, path)
	source, err := dir.openSource(name)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	data, err := io.ReadAll(source)
	if err != nil {
		t.Fatal(err)
	}
	security, err := captureConfigSecurity(source)
	if err != nil {
		skipUnavailableWindowsAudit(t, err)
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("modified"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := verifyConfigSource(dir, name, source, security, data); err == nil {
		t.Fatal("source content modification was accepted")
	}
}

func TestConfigTransactionDetectsSourcePermissionChanges(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows ACL changes are tested natively")
	}
	path := t.TempDir()
	name := "config.json"
	target := filepath.Join(path, name)
	if err := os.WriteFile(target, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := testConfigDirectory(t, path)
	source, err := dir.openSource(name)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	data, err := io.ReadAll(source)
	if err != nil {
		t.Fatal(err)
	}
	security, err := captureConfigSecurity(source)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(target, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := verifyConfigSource(dir, name, source, security, data); err == nil {
		t.Fatal("source permission change was accepted")
	}
}

func TestConfigTransactionRejectsUntrustedDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows directory access control is tested natively")
	}

	path := t.TempDir()
	if err := os.Chmod(path, 0o777); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(path, 0o700); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Error(err)
		}
	})
	dir, err := openConfigDirectory(path)
	if err == nil {
		dir.Close()
		t.Fatal("untrusted writable config directory was accepted")
	}
}

func TestConfigTransactionReadersNeverSeePartialJSON(t *testing.T) {
	const windowsSharingViolation syscall.Errno = 32
	var onlySharingViolation func(error) bool
	onlySharingViolation = func(err error) bool {
		if err == nil {
			return false
		}
		if joined, ok := err.(interface{ Unwrap() []error }); ok {
			children := joined.Unwrap()
			if len(children) == 0 {
				return false
			}
			for _, child := range children {
				if !onlySharingViolation(child) {
					return false
				}
			}
			return true
		}
		if wrapped := errors.Unwrap(err); wrapped != nil {
			return onlySharingViolation(wrapped)
		}
		return errors.Is(err, windowsSharingViolation)
	}
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"mcpServers":{"rhizome-mcp":{"command":"value-initial"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	setTestConfigPrivate(t, path)
	config := func(value string) map[string]interface{} {
		return map[string]interface{}{"mcpServers": map[string]interface{}{"rhizome-mcp": map[string]interface{}{"command": value}}}
	}
	if err := mergeAndWriteJSONConfig(path, config("value-0"), "mcpServers", "rhizome-mcp"); err != nil {
		skipUnavailableWindowsAudit(t, err)
		t.Fatal(err)
	}
	stop := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		for {
			select {
			case <-stop:
				done <- nil
				return
			default:
			}
			data, err := os.ReadFile(path)
			if runtime.GOOS == "windows" && onlySharingViolation(err) {
				continue
			}
			if err != nil {
				done <- err
				return
			}
			var parsed struct {
				Servers map[string]struct {
					Command string `json:"command"`
				} `json:"mcpServers"`
			}
			if err := json.Unmarshal(data, &parsed); err != nil {
				done <- err
				return
			}
			if !strings.HasPrefix(parsed.Servers["rhizome-mcp"].Command, "value-") {
				done <- fmt.Errorf("incomplete config: %s", data)
				return
			}
		}
	}()
	defer func() {
		close(stop)
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	for i := 1; i <= 30; i++ {
		if err := mergeAndWriteJSONConfig(path, config(fmt.Sprintf("value-%d", i)), "mcpServers", "rhizome-mcp"); err != nil {
			if runtime.GOOS == "windows" && onlySharingViolation(err) {
				continue
			}
			t.Fatal(err)
		}
	}
}
