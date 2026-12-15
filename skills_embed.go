package main

import (
	"embed"
	"io/fs"
)

// Exactly these nine canonical public-skill files are embedded. The catalog
// receives the fs.Sub view rooted at .github/skills.
//
//go:embed .github/skills/rhizome-task-workflow/SKILL.md
//go:embed .github/skills/rhizome-task-workflow/references/agent-workflow.md
//go:embed .github/skills/rhizome-task-workflow/references/issue-lifecycle.md
//go:embed .github/skills/rhizome-task-workflow/references/multi-agent-handoff.md
//go:embed .github/skills/rhizome-execution-plan/SKILL.md
//go:embed .github/skills/rhizome-execution-plan/references/execution-note.md
//go:embed .github/skills/rhizome-execution-plan/references/plan-map.md
//go:embed .github/skills/rhizome-execution-plan/references/routing.md
//go:embed .github/skills/rhizome-execution-plan/scripts/plan_snapshot.py
var embeddedSkillAssets embed.FS

func embeddedSkillsFS() (fs.FS, error) {
	return fs.Sub(embeddedSkillAssets, ".github/skills")
}
