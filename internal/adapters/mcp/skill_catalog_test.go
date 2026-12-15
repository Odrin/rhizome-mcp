package mcp

import (
	"bytes"
	"testing"
	"testing/fstest"
)

func TestSkillCatalogContract(t *testing.T) {
	source := catalogFixture()
	catalog, err := NewSkillCatalog(source)
	if err != nil {
		t.Fatalf("NewSkillCatalog: %v", err)
	}

	uri := "skill://rhizome-task-workflow/SKILL.md"
	if _, ok := catalog.Get(uri); !ok {
		t.Fatalf("direct Get(%q) not found", uri)
	}
	skills := catalog.List()
	if len(skills) != 2 {
		t.Fatalf("got %d skills, want 2", len(skills))
	}
	if skills[0].URI > skills[1].URI {
		t.Fatalf("skills are not sorted: %q then %q", skills[0].URI, skills[1].URI)
	}
	wantCounts := map[string]int{
		"skill://rhizome-execution-plan/SKILL.md": 5,
		"skill://rhizome-task-workflow/SKILL.md":  4,
	}
	for _, skill := range skills {
		if len(skill.Resources) != wantCounts[skill.URI] {
			t.Errorf("%s: got %d resources, want %d", skill.URI, len(skill.Resources), wantCounts[skill.URI])
		}
		for i := 1; i < len(skill.Resources); i++ {
			if skill.Resources[i-1].URI >= skill.Resources[i].URI {
				t.Errorf("resources are not sorted for %s", skill.URI)
			}
		}
		name, _ := skill.Frontmatter["name"].(string)
		if name == "" {
			t.Errorf("%s has no name metadata", skill.URI)
		}
	}

	skill, ok := catalog.Get(uri)
	if !ok {
		t.Fatalf("Get(%q) not found", uri)
	}
	skill.Frontmatter["name"] = "mutated"
	skill.Frontmatter["nested"].(map[string]any)["list"].([]any)[0] = "mutated"
	skill.Resources[0].URI = "mutated"

	again, ok := catalog.Get(uri)
	if !ok {
		t.Fatal("second Get not found")
	}
	if again.Frontmatter["name"] != "rhizome-task-workflow" {
		t.Errorf("frontmatter mutation leaked: %v", again.Frontmatter["name"])
	}
	if again.Frontmatter["nested"].(map[string]any)["list"].([]any)[0] != "kept" {
		t.Errorf("nested frontmatter mutation leaked")
	}
	if again.Resources[0].URI == "mutated" {
		t.Errorf("resources mutation leaked")
	}

	fileURI := "skill://rhizome-task-workflow/references/agent-workflow.md"
	file, ok := catalog.Read(fileURI)
	if !ok {
		t.Fatalf("Read(%q) not found", fileURI)
	}
	want := source[fileURI[len("skill://"):]].Data
	if !bytes.Equal(file.Data, want) {
		t.Errorf("Read returned different bytes")
	}
	file.Data[0] ^= 0xff
	fileAgain, _ := catalog.Read(fileURI)
	if bytes.Equal(file.Data, fileAgain.Data) {
		t.Errorf("byte mutation leaked")
	}
}

func TestSkillCatalogRejectsInvalidAssets(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(fstest.MapFS)
	}{
		{"missing asset", func(source fstest.MapFS) {
			delete(source, "rhizome-task-workflow/references/agent-workflow.md")
		}},
		{"invalid utf8", func(source fstest.MapFS) {
			source["rhizome-task-workflow/references/agent-workflow.md"] = &fstest.MapFile{Data: []byte{0xff, 0xfe}}
		}},
		{"malformed frontmatter", func(source fstest.MapFS) {
			source["rhizome-task-workflow/SKILL.md"] = &fstest.MapFile{Data: []byte("---\nname: rhizome-task-workflow\n")}
		}},
		{"duplicate yaml key", func(source fstest.MapFS) {
			source["rhizome-task-workflow/SKILL.md"] = &fstest.MapFile{Data: []byte("---\nname: rhizome-task-workflow\nname: duplicate\ndescription: \"valid\"\n---\n")}
		}},
		{"non-string yaml key", func(source fstest.MapFS) {
			source["rhizome-task-workflow/SKILL.md"] = &fstest.MapFile{Data: []byte("---\nname: rhizome-task-workflow\ndescription: \"valid\"\n1: nested\n---\n")}
		}},
		{"wrong name", func(source fstest.MapFS) {
			source["rhizome-task-workflow/SKILL.md"] = &fstest.MapFile{Data: []byte("---\nname: wrong\ndescription: \"valid\"\n---\n")}
		}},
		{"wrong description type", func(source fstest.MapFS) {
			source["rhizome-task-workflow/SKILL.md"] = &fstest.MapFile{Data: []byte("---\nname: rhizome-task-workflow\ndescription: 123\n---\n")}
		}},
		{"oversized skill", func(source fstest.MapFS) {
			source["rhizome-execution-plan/scripts/plan_snapshot.py"] = &fstest.MapFile{Data: bytes.Repeat([]byte("x"), 16<<20)}
		}},
		{"non-json timestamp", func(source fstest.MapFS) {
			source["rhizome-task-workflow/SKILL.md"] = &fstest.MapFile{Data: []byte("---\nname: rhizome-task-workflow\ndescription: \"valid\"\ncreated: 2025-01-01\n---\n")}
		}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			source := catalogFixture()
			test.mutate(source)
			if _, err := NewSkillCatalog(source); err == nil {
				t.Fatal("NewSkillCatalog unexpectedly succeeded")
			}
		})
	}
}

func TestSkillCatalogURIAliasesAndNonASCII(t *testing.T) {
	source := catalogFixture()
	source["rhizome-task-workflow/references/agent-workflow.md"] = &fstest.MapFile{
		Data: []byte("héllo\n"),
	}
	source["rhizome-task-workflow/references/unapproved.md"] = &fstest.MapFile{Data: []byte("no")}
	catalog, err := NewSkillCatalog(source)
	if err != nil {
		t.Fatalf("NewSkillCatalog: %v", err)
	}

	aliases := []string{
		"skill://rhizome-task-workflow/../rhizome-task-workflow/SKILL.md",
		"skill://rhizome-task-workflow/%53KILL.md",
		"skill://rhizome-task-workflow/references/../references/agent-workflow.md",
		"rhizome://skills/rhizome-task-workflow/SKILL.md",
		"skill://rhizome-task-workflow/references/unapproved.md",
	}
	for _, uri := range aliases {
		if _, ok := catalog.Get(uri); ok {
			t.Errorf("Get accepted traversal/escaped alias %q", uri)
		}
		if _, ok := catalog.Read(uri); ok {
			t.Errorf("Read accepted traversal/escaped alias %q", uri)
		}
	}

	file, ok := catalog.Read("skill://rhizome-task-workflow/references/agent-workflow.md")
	if !ok {
		t.Fatal("literal file URI not found")
	}
	if file.MIMEType != "text/markdown" {
		t.Errorf("MIME = %q, want text/markdown", file.MIMEType)
	}
	if len(file.Data) != 7 {
		t.Errorf("non-ASCII raw byte length = %d, want 7", len(file.Data))
	}
	skill, ok := catalog.Get("skill://rhizome-task-workflow/SKILL.md")
	if !ok {
		t.Fatal("skill not found")
	}
	for _, resource := range skill.Resources {
		if resource.URI == file.URI {
			if resource.Size != 7 {
				t.Errorf("non-ASCII manifest size = %d, want 7", resource.Size)
			}
			return
		}
	}
	t.Fatal("non-ASCII file absent from manifest")
}

func catalogFixture() fstest.MapFS {
	return fstest.MapFS{
		"rhizome-task-workflow/SKILL.md":                          &fstest.MapFile{Data: []byte("---\nname: rhizome-task-workflow\ndescription: \"Task workflow\"\nargument-hint: \"Describe the task\"\nnested:\n  enabled: true\n  list:\n    - kept\n  count: 2\n---\n")},
		"rhizome-task-workflow/references/agent-workflow.md":      &fstest.MapFile{Data: []byte("# Agent\n")},
		"rhizome-task-workflow/references/issue-lifecycle.md":     &fstest.MapFile{Data: []byte("# Lifecycle\n")},
		"rhizome-task-workflow/references/multi-agent-handoff.md": &fstest.MapFile{Data: []byte("# Handoff\n")},
		"rhizome-execution-plan/SKILL.md":                         &fstest.MapFile{Data: []byte("---\nname: rhizome-execution-plan\ndescription: \"Execution plan\"\nargument-hint: \"Plan scope\"\n---\n")},
		"rhizome-execution-plan/references/execution-note.md":     &fstest.MapFile{Data: []byte("# Notes\n")},
		"rhizome-execution-plan/references/plan-map.md":           &fstest.MapFile{Data: []byte("# Map\n")},
		"rhizome-execution-plan/references/routing.md":            &fstest.MapFile{Data: []byte("# Routing\n")},
		"rhizome-execution-plan/scripts/plan_snapshot.py":         &fstest.MapFile{Data: []byte("#!/usr/bin/env python3\n")},
	}
}
