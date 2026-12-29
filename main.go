package main

import "rhizome-mcp/internal/command"

// Version information is injected at build time via ldflags.
// If not injected (e.g., in local builds), fallback values are used.
var (
	version = "dev"     // injected via -X main.version=...
	commit  = "none"    // injected via -X main.commit=...
	date    = "unknown" // injected via -X main.date=...
)

func main() {
	command.Run(version, commit, date, embeddedSkillsFS)
}
