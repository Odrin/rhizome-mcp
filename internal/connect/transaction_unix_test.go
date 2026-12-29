//go:build darwin || linux

package connect

import (
	"os"
	"path/filepath"
	"testing"
)

func TestConfigTransactionDoesNotRemoveSubstitutedStagingDirectory(t *testing.T) {
	root := t.TempDir()
	dir := testConfigDirectory(t, root)
	stage, err := dir.createStage(false)
	if err != nil {
		t.Fatal(err)
	}

	closed := false
	t.Cleanup(func() {
		if !closed {
			if err := stage.Close(); err != nil {
				t.Error(err)
			}
		}
	})
	if _, err := stage.file.WriteString("staged"); err != nil {
		t.Fatal(err)
	}
	if err := setNewConfigSecurity(stage.file); err != nil {
		t.Fatal(err)
	}
	originalName := filepath.Join(root, stage.dirName)
	moved := filepath.Join(root, "moved-staging")
	if err := os.Rename(originalName, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(originalName, 0o700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(originalName, "foreign")
	if err := os.WriteFile(marker, []byte("foreign"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := stage.publish("config.json", false); err != nil {
		t.Fatal(err)
	}
	err = stage.Close()
	closed = true
	if err == nil {
		t.Fatal("staging directory substitution was not reported")
	}
	if data, err := os.ReadFile(marker); err != nil || string(data) != "foreign" {
		t.Fatalf("foreign staging directory changed: %q, %v", data, err)
	}
	if err := os.Remove(moved); err != nil {
		t.Fatalf("remove moved empty staging directory: %v", err)
	}
}

func TestConfigTransactionRejectsSubstitutedStagingFile(t *testing.T) {
	root := t.TempDir()
	dir := testConfigDirectory(t, root)
	stage, err := dir.createStage(false)
	if err != nil {
		t.Fatal(err)
	}

	closed := false
	t.Cleanup(func() {
		if !closed {
			if err := stage.Close(); err != nil {
				t.Error(err)
			}
		}
	})
	stageDir := filepath.Join(root, stage.dirName)
	stagePath := filepath.Join(stageDir, stage.fileName)
	moved := filepath.Join(stageDir, "original")
	if err := os.Rename(stagePath, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stagePath, []byte("foreign"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := stage.publish("config.json", false); err == nil {
		t.Fatal("substituted staging file was published")
	}
	err = stage.Close()
	closed = true
	if err == nil {
		t.Fatal("substituted staging file was not reported during cleanup")
	}
	if data, err := os.ReadFile(stagePath); err != nil || string(data) != "foreign" {
		t.Fatalf("foreign staging file changed: %q, %v", data, err)
	}
	for _, path := range []string{stagePath, moved, stageDir} {
		if err := os.Remove(path); err != nil {
			t.Fatalf("remove test path %q: %v", path, err)
		}
	}
}

func TestConfigStagingDirectoryRemainsPrivateAfterACLRestoration(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "config.json")
	if err := os.WriteFile(path, []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := testConfigDirectory(t, root)
	source, err := dir.openSource("config.json")
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	security, err := captureConfigSecurity(source)
	if err != nil {
		t.Fatal(err)
	}
	stage, err := dir.createStage(true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := stage.Close(); err != nil {
			t.Error(err)
		}
	})
	if _, err := stage.file.WriteString("staged"); err != nil {
		t.Fatal(err)
	}
	if err := security.restore(stage.file); err != nil {
		t.Fatal(err)
	}
	if err := verifyPrivateConfigDirectory(stage.directory); err != nil {
		t.Fatalf("staging directory is not private after ACL restoration: %v", err)
	}
}
