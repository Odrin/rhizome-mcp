package repository

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"testing"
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

// Inspect the root package's resolved embed files. The integration suite
// checks the catalog and resource bytes through the executable's MCP server.
func TestEmbeddedSkillCatalog(t *testing.T) {
	cmd := exec.Command("go", "list", "-json", ".")
	cmd.Dir = filepath.Join("..", "..")
	output, err := cmd.Output()
	if err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			t.Fatalf("list executable package: %v\n%s", err, exit.Stderr)
		}
		t.Fatalf("list executable package: %v", err)
	}
	var pkg struct {
		EmbedFiles []string
	}
	if err := json.Unmarshal(output, &pkg); err != nil {
		t.Fatalf("decode executable package: %v", err)
	}
	want := make([]string, 0, len(approvedEmbeddedSkillPaths))
	for _, path := range approvedEmbeddedSkillPaths {
		want = append(want, ".github/skills/"+path)
	}
	sort.Strings(want)
	sort.Strings(pkg.EmbedFiles)
	if !slices.Equal(pkg.EmbedFiles, want) {
		t.Fatalf("embedded file set differs:\n got %v\nwant %v", pkg.EmbedFiles, want)
	}
}

func TestEmbeddedSkillCatalogMatchesCanonicalSet(t *testing.T) {
	t.Chdir(filepath.Join("..", ".."))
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
	if !slices.Equal(canonicalPaths, wantPaths) {
		t.Fatalf("canonical skill set differs:\n got %v\nwant %v", canonicalPaths, wantPaths)
	}
}
