package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	mcp "rhizome-mcp/internal/adapters/mcp"
)

var approvedEmbeddedSkillPaths = []string{
	"rhizome-task-workflow/SKILL.md",
	"rhizome-task-workflow/references/agent-workflow.md",
	"rhizome-task-workflow/references/issue-lifecycle.md",
	"rhizome-task-workflow/references/multi-agent-handoff.md",
	"rhizome-execution-plan/SKILL.md",
	"rhizome-execution-plan/references/execution-note.md",
	"rhizome-execution-plan/references/plan-map.md",
	"rhizome-execution-plan/references/routing.md",
	"rhizome-execution-plan/scripts/plan_snapshot.py",
}

func TestEmbeddedSkillCatalog(t *testing.T) {
	skillFS, err := embeddedSkillsFS()
	if err != nil {
		t.Fatalf("embeddedSkillsFS: %v", err)
	}

	var embeddedPaths []string
	err = fs.WalkDir(skillFS, ".", func(filePath string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() {
			embeddedPaths = append(embeddedPaths, filepath.ToSlash(filePath))
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk embedded skills: %v", err)
	}
	sort.Strings(embeddedPaths)
	wantPaths := append([]string(nil), approvedEmbeddedSkillPaths...)
	sort.Strings(wantPaths)
	if !slicesEqual(embeddedPaths, wantPaths) {
		t.Fatalf("embedded file set differs:\n got %v\nwant %v", embeddedPaths, wantPaths)
	}

	catalog, err := mcp.NewSkillCatalog(skillFS)
	if err != nil {
		t.Fatalf("NewSkillCatalog: %v", err)
	}
	skills := catalog.List()
	if len(skills) != 2 {
		t.Fatalf("got %d skills, want 2", len(skills))
	}
	wantCounts := map[string]int{
		"skill://rhizome-execution-plan/SKILL.md": 5,
		"skill://rhizome-task-workflow/SKILL.md":  4,
	}
	seen := make(map[string]bool)
	for _, skill := range skills {
		if len(skill.Resources) != wantCounts[skill.URI] {
			t.Errorf("%s has %d resources, want %d", skill.URI, len(skill.Resources), wantCounts[skill.URI])
		}
		for _, resource := range skill.Resources {
			if !strings.HasPrefix(resource.URI, "skill://") {
				t.Fatalf("invalid resource URI %q", resource.URI)
			}
			relativePath := strings.TrimPrefix(resource.URI, "skill://")
			if seen[relativePath] {
				t.Fatalf("duplicate resource URI %q", resource.URI)
			}
			seen[relativePath] = true
			raw, err := os.ReadFile(filepath.Join(".github/skills", filepath.FromSlash(relativePath)))
			if err != nil {
				t.Fatalf("read canonical %s: %v", resource.URI, err)
			}
			file, ok := catalog.Read(resource.URI)
			if !ok {
				t.Fatalf("Read(%q) not found", resource.URI)
			}
			if !bytes.Equal(file.Data, raw) {
				t.Errorf("%s data differs from embedded bytes", resource.URI)
			}
			if int64(len(raw)) != resource.Size {
				t.Errorf("%s size = %d, want %d", resource.URI, resource.Size, len(raw))
			}
			wantDigest := fmt.Sprintf("sha256:%x", sha256.Sum256(file.Data))
			if resource.Digest != wantDigest {
				t.Errorf("%s digest = %q, want %q", resource.URI, resource.Digest, wantDigest)
			}
		}
	}
	if len(seen) != len(wantPaths) {
		t.Fatalf("manifest has %d distinct resources, want %d", len(seen), len(wantPaths))
	}
	for _, path := range wantPaths {
		if !seen[path] {
			t.Errorf("manifest missing %s", path)
		}
	}

	tempDir := t.TempDir()
	oldDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(tempDir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(oldDir)

	afterChange, err := mcp.NewSkillCatalog(skillFS)
	if err != nil {
		t.Fatalf("NewSkillCatalog after temp-directory change: %v", err)
	}
	if got, ok := afterChange.Read("skill://rhizome-task-workflow/SKILL.md"); !ok || len(got.Data) == 0 {
		t.Fatal("embedded skill unreadable after changing working directory")
	}
}

func TestEmbeddedSkillCatalogMatchesCanonicalSet(t *testing.T) {
	var canonicalPaths []string
	for _, skill := range []string{"rhizome-task-workflow", "rhizome-execution-plan"} {
		err := filepath.WalkDir(filepath.Join(".github/skills", skill), func(filePath string, entry os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() {
				return nil
			}
			rel, err := filepath.Rel(".github/skills", filePath)
			if err != nil {
				return err
			}
			canonicalPaths = append(canonicalPaths, filepath.ToSlash(rel))
			return nil
		})
		if err != nil {
			t.Fatalf("walk canonical skills: %v", err)
		}
	}
	sort.Strings(canonicalPaths)
	wantPaths := append([]string(nil), approvedEmbeddedSkillPaths...)
	sort.Strings(wantPaths)
	if !slicesEqual(canonicalPaths, wantPaths) {
		t.Fatalf("canonical skill set differs:\n got %v\nwant %v", canonicalPaths, wantPaths)
	}
}

func slicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
