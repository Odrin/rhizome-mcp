# Contributing to rhizome-mcp

Thank you for your interest in contributing. This document explains how to build, test, and submit changes.

## Build

Build the native binary without CGO:

```bash
CGO_ENABLED=0 go build -o rhizome-mcp .
```

No external dependencies, Docker, or services are required. The binary is self-contained and portable.

To refresh the committed board UI assets, use the Node version in
`internal/adapters/cli/board_ui/.nvmrc` and npm 11.21.3. Run these commands
from the repository root.

```bash
npm --prefix internal/adapters/cli/board_ui ci
npm --prefix internal/adapters/cli/board_ui run build
```

## Test

Run the full test suite:

```bash
go test ./...
```

The real-process MCP workflow tests are isolated behind the `integration` build tag. These build a temporary server binary, initialize a fresh database, and test the full MCP lifecycle. Most of them live in the `integration` package, split into files by tested area (init, smoke/issue workflow, review, logical project round-trip, HTTP transport, connect, board); one test that needs unexported package-main internals stays in `integration_test.go` at the repository root:

```bash
go test -tags=integration ./...
```

Both test commands should pass before submitting a pull request.

CI enforces at least 80% coverage independently for each profile. To reproduce
the checks locally, generate both profiles and run the same checker:

```bash
go test ./... -covermode=atomic -coverpkg=./... -coverprofile=unit-coverage.out
go run github.com/vladopajic/go-test-coverage/v2@v2.14.0 --config .testcoverage.unit.yml
go test -tags=integration ./... -covermode=atomic -coverpkg=./... -coverprofile=integration-coverage.out
go run github.com/vladopajic/go-test-coverage/v2@v2.14.0 --config .testcoverage.integration.yml
```

The generated `*.out` profiles are ignored by Git.

CI publishes both README coverage badges to the dedicated `badges` branch
after coverage passes for the current tip of `main` on a push. The publisher
creates the branch on its first run and never writes badge updates to `main`.

### Skills maintenance

`.github/skills/` is the canonical source for public Agent Skills. Public
skills and plugin copies must remain consistent, while the maintainer-only
`rhizome-release` skill is excluded from the plugin and must never be exposed
by the MCP server.

For a generated `rhizome-task-workflow` guide reference, edit the canonical
source in `internal/adapters/mcp/guide_assets/`, not the copied file under
`.github/skills/rhizome-task-workflow/references/`. Then generate the canonical
workflow references:

```bash
go generate ./internal/adapters/mcp/...
```

For non-generated skill content, edit `.github/skills/` directly. After any
guide reference generation, run plugin synchronization as the next maintenance
step to refresh the plugin copy:

```bash
bash scripts/sync-plugin-skills.sh
```

Rebuild the server after skill or guide edits so embedded content is included:

```bash
go build .
```

The automated drift checks are:

```bash
go test . ./internal/adapters/mcp -run '^(TestPluginSkillsMatchCanonicalSkills|TestGuidesSkillReferencesMatchEmbeddedGuides)$' -count=1
```

The focused checks verify that plugin files match canonical skills (excluding
`rhizome-release`) and that guide references match `guide_assets`.
The generation and synchronization commands may modify files, so review their
diffs before submitting changes.

## Code style

- Follow the conventions documented in [AGENTS.md](AGENTS.md) and [AGENT_BRIEF.md](AGENT_BRIEF.md)
- Business logic belongs in application/domain layers; keep adapters (MCP, CLI, storage) thin
- Keep writes short and atomic; use optimistic concurrency for mutations
- Preserve all history; avoid deleting issues or events
- Inject time and dependencies; keep functions deterministic and testable

## Repository tracking

This repository uses `rhizome-mcp` itself for issue tracking and backlog management. Before starting work:

1. Check the configured MCP project for related issues and planning graphs
2. Claim an executable issue through MCP before editing
3. Use attempt notes to save checkpoints and handoffs
4. Call `finish_attempt` on completion with verification summary
5. Update issue status, blockers, and relations through MCP (not Markdown)

See [AGENTS.md](AGENTS.md) for the full workflow.

## Submitting changes

1. Create a feature branch from `main`
2. Make your changes and ensure tests pass
3. Keep commits focused and descriptive
4. Open a pull request with a clear summary of changes and testing performed
5. Link to the related MCP issue(s) in the PR description

## VS Code extension

The VS Code extension lives in `editors/vscode/` as a self-contained npm project.

```bash
cd editors/vscode
npm install
npm run watch      # esbuild in watch mode
```

Press F5 from that folder to launch an Extension Development Host. Run `npm run lint`, `npm run typecheck`, and `npm test` before submitting changes; `npm run package` produces an installable `.vsix`.

### Platform packaging

Published VSIXes bundle a platform-specific `rhizome-mcp` Go binary; see
`editors/vscode/scripts/package-platforms.mjs`'s header comment for the exact
input contract (binary naming) and the Go-binary-to-Marketplace-target
mapping. Run `npm run package:local` from `editors/vscode/` to cross-compile
the current platform's binary and produce one installable `.vsix` for manual
testing.

### Version policy

The Marketplace requires a plain `major.minor.patch`
version, but this project's git tags may carry a prerelease suffix
(`v1.0.0-beta.N`). The packaging script derives the extension's version from
the git tag. The release workflow also stamps `server.json` from the tag:
`release.yml` overwrites its `version` and `packages[0].version`, so the
value committed in `server.json` is a placeholder, not the released version.

- Beta tag `vMAJOR.MINOR.PATCH-beta.N` -> extension version
  `MAJOR.(MINOR*2+1).(PATCH*1000+N)`, published with `vsce package
  --pre-release`. Forcing the minor odd follows the Marketplace's documented
  convention for distinguishing its pre-release channel from stable.
- Stable tag `vMAJOR.MINOR.PATCH` (no `-beta.N`) -> extension version
  `MAJOR.MINOR.PATCH` verbatim, published without `--pre-release`. Once the
  server reaches a stable release, the extension's version locks step with
  the server's own version from then on; there is no more odd/even
  remapping after that point.

## Release verification

Every release run (`.github/workflows/release.yml`) verifies:

- Full `go test ./...` suite runs before binary upload
- Built binaries are smoke-tested (e.g., `./rhizome-mcp --version` verifies version string matches tag)
- npm launcher test suite runs before npm publish (catches regressions in the Node.js launcher wrapper)
- VS Code extension binaries are checked out from the tagged source (not `main`) on workflow_dispatch re-publish, ensuring version lockstep
- Aggregate release-status job fails the workflow if any publish step (npm, MCP Registry, Marketplace, Open VSX) fails, making partial failures visible

The [Release publication gate tests](.github/workflows/release_test.yml) run
when release workflows change. They check job dependencies and release-status
behavior without publishing anything.

## Documentation

- Specification changes go in the modular docs/ files indexed by [SPEC.md](SPEC.md), not README.md
- Product and technical decisions are recorded as MCP decisions (durable, versioned)
- Active backlog and implementation status live in MCP issues, not Markdown

See [SPEC.md](SPEC.md) for the specification index and [docs/06-deferred-and-open.md](docs/06-deferred-and-open.md) for known trade-offs and future work.

## Board UI and playground

The shipped board frontend lives in `internal/adapters/cli/board_ui/`. Prebuilt
assets under `dist/` are embedded in the Go binary, so a clean checkout builds
with only Go. To rebuild or test the frontend, use the Node version in
`internal/adapters/cli/board_ui/.nvmrc` and `npm@11.21.3`:

```bash
UI=internal/adapters/cli/board_ui
npm --prefix "$UI" ci
npm --prefix "$UI" run build
```

Install the Playwright Chromium binary once on a clean machine before running
either browser suite (matching the CI `board-ui` job):

```bash
(cd internal/adapters/cli/board_ui && npx --no-install playwright install --with-deps chromium)
```

On macOS and Windows, `(cd internal/adapters/cli/board_ui && npx --no-install playwright install chromium)` is
sufficient without Linux OS package dependencies.

For isolated component work without Go or a project database, start the Vite
Playground and open [http://127.0.0.1:4173/playground/](http://127.0.0.1:4173/playground/):

```bash
npm --prefix internal/adapters/cli/board_ui run playground
```

Stop the dev server manually with `Ctrl-C` before running the Playground
Playwright suite (its config sets `reuseExistingServer: false` and manages the
server lifecycle itself):

```bash
npm --prefix internal/adapters/cli/board_ui run test:playground
```

### Adding a typed Playground variant

For example, to add a typed `"review"` variant to the existing `search-hit`
example:

1. Add a fixture typed against `SearchHitItem` in
   `internal/adapters/cli/board_ui/playground/fixtures/search.ts`:

   ```ts
   import type { SearchHitItem } from "../../src/components/SearchHit.vue";

   export const searchHitFixtures: Record<string, SearchHitItem> = {
     // ...existing variants...
     review: {
       entity_type: "review",
       entity_id: "01REVIEW00000000000000001",
       title: "Cutover review request",
       snippet: "Pinned [implementation] target awaiting approval.",
       score: 0.91,
       issue_id: "01ISSUE000000000000000424",
       issue_display_id: "ISSUE-424",
     },
   };
   ```

2. Register `"review"` under `search-hit` in
   `internal/adapters/cli/board_ui/playground/catalog.ts`:

   ```ts
   {
     id: "search-hit",
     title: "Search hit",
     example: SearchHit,
     variants: [
       "display",
       "orphan",
       "decision",
       "reservation",
       "highlights",
       "malformed",
       "hostile",
       "long",
       "review",
     ],
   },
   ```

3. Keep the typed SFC wrapper in
   `internal/adapters/cli/board_ui/playground/examples/SearchHitExample.vue`
   pointing at `searchHitFixtures` (the props type stays checked by `vue-tsc`
   during `npm run build`):

   ```vue
   <script setup lang="ts">
   import { computed } from "vue";
   import SearchHit from "../../src/components/SearchHit.vue";
   import { searchHitFixtures } from "../fixtures/search";

   const props = defineProps<{ variant: string }>();
   const hit = computed(
     () => searchHitFixtures[props.variant] ?? searchHitFixtures.display!,
   );
   </script>

   <template>
     <ul class="example-list">
       <SearchHit :hit="hit" />
     </ul>
   </template>
   ```

4. Assert the new variant in
   `internal/adapters/cli/board_ui/playground/tests/search.spec.ts`
   (`catalog.spec.ts` automatically enumerates every registered entry too):

   ```ts
   await page.goto("/playground/?example=search-hit&variant=review");
   await expect(page.locator(".search-hit-type")).toHaveText("review");
   await expect(page.getByRole("link", { name: "View ISSUE-424" })).toHaveAttribute(
     "href",
     "/issues/ISSUE-424",
   );
   ```

### When to use the real Go board

Use `rhizome-mcp board --serve` and the full end-to-end suite when verifying
HTTP headers, ETags, SSE reconnect/coalescing, real SQLite search/truncation,
bootstrap validation, no-JS Go fallback, or offline `--output` snapshots:

```bash
npm --prefix internal/adapters/cli/board_ui run test:e2e
```
