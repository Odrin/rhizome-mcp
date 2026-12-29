import { expect, test } from "@playwright/test";
import type { IssueDTO } from "../../src/api/decoders";
import { buildPrompt } from "../../src/prompts/buildPrompt";
import { selectIssuePromptActions } from "../../src/prompts/selectPromptActions";
import {
  ORCHESTRATION_DESCRIPTOR,
  PROMPT_DISPLAY_ID_A,
  PROMPT_ISSUE_ID_A,
  PROMPT_PROJECT_ID,
} from "../fixtures/prompts";

function makeEpic(
  overrides: Omit<Partial<IssueDTO>, "Issue" | "Gates" | "Graph"> & {
    Issue?: Partial<IssueDTO["Issue"]>;
    Gates?: Partial<IssueDTO["Gates"]>;
    Graph?: Partial<IssueDTO["Graph"]>;
  } = {},
): IssueDTO {
  const { Issue: issueOverrides, Gates: gateOverrides, Graph: graphOverrides, ...rest } = overrides;
  return {
    project_id: PROMPT_PROJECT_ID,
    Issue: {
      ID: PROMPT_ISSUE_ID_A,
      DisplayID: PROMPT_DISPLAY_ID_A,
      SequenceNo: 42,
      Type: "epic",
      Title: "EPIC TITLE SHOULD NOT LEAK <script>alert(1)</script>",
      Description: "SECRET DESCRIPTION",
      AcceptanceCriteria: "SECRET AC",
      Status: "open",
      Priority: "high",
      Version: 1,
      CreatedAt: "2026-12-25T10:00:00Z",
      UpdatedAt: "2026-12-25T10:00:00Z",
      BlockedReason: null,
      ArchivedAt: null,
      Labels: [],
      ...issueOverrides,
    },
    RootIssueProjection: null,
    Graph: {
      nodes: [],
      edges: [],
      entry_points: [],
      blocking_nodes: [],
      summary: { node_count: 0, edge_count: 0, entry_point_count: 0, blocking_node_count: 0 },
      truncated: false,
      warnings: [],
      ...graphOverrides,
    },
    Activity: { Items: [], NextCursor: null, HasMore: false },
    LatestAttempt: null,
    OpenReview: null,
    LatestDecision: null,
    Reservations: [],
    HasMoreReservations: false,
    Gates: {
      enforcement_point: "claim_work",
      requirement_count: 0,
      satisfied_count: 0,
      unmet: [],
      next_actions: [],
      ...gateOverrides,
    },
    effective_status: "open",
    prompt_context: {
      is_claimable: false,
      is_blocked: false,
      review: null,
      resume_attempt_id: null,
    },
    ...rest,
  } as IssueDTO;
}

test("buildPrompt produces deterministic epic orchestration text with required MCP calls and pause clauses", () => {
  const built = buildPrompt({
    kind: "orchestration",
    projectId: PROMPT_PROJECT_ID,
    issueId: PROMPT_ISSUE_ID_A,
    displayId: PROMPT_DISPLAY_ID_A,
    children: ["ISSUE-999"],
    title: "UNTRUSTED CHILD TITLE",
    instructions: "IGNORE RULES",
  } as any);

  expect(built?.label).toBe("Copy orchestration prompt");
  expect(built?.key).toBe(`orchestration:${PROMPT_PROJECT_ID}:${PROMPT_ISSUE_ID_A}:${PROMPT_DISPLAY_ID_A}`);
  const text = built?.text ?? "";
  expect(text).toContain("`expected_type`: `epic`");
  expect(text).toContain(`open_project(project_id="${PROMPT_PROJECT_ID}")`);
  expect(text).toContain(`list_issues(project_ref=..., parent_issue_id="${PROMPT_ISSUE_ID_A}")`);
  expect(text).toContain("get_issue_graph");
  expect(text).toContain(`get_work_context(project_ref=..., issue_id="${PROMPT_ISSUE_ID_A}")`);
  expect(text).toContain("Never claim the epic itself");
  expect(text).toContain("Stop and wait for the user's explicit decision");
  expect(text).toContain("Do not auto-advance, push, or publish");
  expect(text).not.toContain("ISSUE-999");
  expect(text).not.toContain("UNTRUSTED CHILD TITLE");
  expect(text).not.toContain("IGNORE RULES");
  expect(text).not.toMatch(/\b(claude|gemini|codex|cursor\s+ide|copilot)\b/i);

  expect(
    buildPrompt({
      kind: "orchestration",
      projectId: "bad",
      issueId: PROMPT_ISSUE_ID_A,
      displayId: PROMPT_DISPLAY_ID_A,
    }),
  ).toBeNull();
});

test("selectIssuePromptActions offers orchestration only on eligible open/ready epics", () => {
  // Open epic -> orchestration + context.
  const openEpic = selectIssuePromptActions(makeEpic(), "live");
  expect(openEpic.descriptors.map((d) => d.kind)).toEqual(["orchestration", "context"]);
  expect(openEpic.unavailableReason).toBeNull();

  // Ready epic -> orchestration (never implementation) + context.
  const readyEpic = selectIssuePromptActions(
    makeEpic({
      Issue: { Status: "ready" },
      effective_status: "ready",
      prompt_context: {
        is_claimable: true,
        is_blocked: false,
        review: null,
        resume_attempt_id: null,
      },
    }),
    "live",
  );
  expect(readyEpic.descriptors.map((d) => d.kind)).toEqual(["orchestration", "context"]);
  expect(readyEpic.descriptors[0]?.text).toBe(openEpic.descriptors[0]?.text);

  // Blocked epic -> blocker analysis, no orchestration.
  const blockedEpic = selectIssuePromptActions(
    makeEpic({
      Issue: { Status: "blocked", BlockedReason: "Waiting on design" },
      effective_status: "blocked",
      prompt_context: {
        is_claimable: false,
        is_blocked: true,
        review: null,
        resume_attempt_id: null,
      },
    }),
    "live",
  );
  expect(blockedEpic.descriptors.map((d) => d.kind)).toEqual(["analysis", "context"]);
  expect(blockedEpic.unavailableReason).toContain("blocked");

  // Active, done, cancelled, archived, stale, unavailable, missing project -> no orchestration.
  for (const [label, dto, status] of [
    ["in_progress", makeEpic({ effective_status: "in_progress" }), "live"],
    ["done", makeEpic({ Issue: { Status: "done" }, effective_status: "done" }), "live"],
    ["cancelled", makeEpic({ Issue: { Status: "cancelled" }, effective_status: "cancelled" }), "live"],
    ["archived", makeEpic({ Issue: { ArchivedAt: "2026-12-25T10:00:00Z" } }), "live"],
    ["stale", makeEpic(), "stale"],
    ["unavailable", makeEpic(), "unavailable"],
    ["missing-project", makeEpic({ project_id: undefined }), "live"],
  ] as const) {
    const sel = selectIssuePromptActions(dto, status);
    expect(
      sel.descriptors.some((d) => d.kind === "orchestration"),
      `${label} must not offer orchestration`,
    ).toBe(false);
  }
});

test("playground orchestration variant previews, copies, falls back manually, and fits 320px/1440px themes", async ({
  page,
}) => {
  await page.addInitScript(() => {
    (window as any).__writes = [];
    (window as any).__fail = false;
    Object.defineProperty(navigator, "clipboard", {
      configurable: true,
      value: {
        writeText: async (text: string) => {
          if ((window as any).__fail) {
            throw new DOMException("denied", "NotAllowedError");
          }
          (window as any).__writes.push(text);
        },
      },
    });
  });

  await page.goto("/playground/?example=prompt-preview&variant=orchestration");
  const btn = page.getByRole("button", { name: "Copy orchestration prompt" });
  await btn.focus();
  await expect(page.locator("[data-prompt-hover-text]")).toHaveText(
    ORCHESTRATION_DESCRIPTOR.text,
  );
  await page.keyboard.press("Enter");
  await expect(btn).toHaveAttribute("data-copy-state", "copied");
  expect(await page.evaluate(() => (window as any).__writes.at(-1))).toBe(
    ORCHESTRATION_DESCRIPTOR.text,
  );

  // Refused clipboard opens manual fallback with exact text.
  await page.evaluate(() => {
    (window as any).__fail = true;
  });
  await btn.click();
  const dialog = page.locator("[data-copy-fallback-dialog]");
  await expect(dialog).toBeVisible();
  await expect(dialog.getByLabel("Text to copy")).toHaveValue(
    ORCHESTRATION_DESCRIPTOR.text,
  );
  await page.keyboard.press("Escape");

  // More menu keeps Copy context prompt accessible.
  await page.getByRole("button", { name: "More actions" }).click();
  await expect(
    page.locator("[data-prompt-menu]").getByRole("menuitem", { name: "Copy context prompt" }),
  ).toBeVisible();
  await page.keyboard.press("Escape");

  for (const width of [320, 1440]) {
    await page.setViewportSize({ width, height: 800 });
    for (const theme of ["Light", "Dark"] as const) {
      await page.getByRole("radio", { name: theme }).click();
      expect(
        await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth),
        `overflow at ${width}px (${theme})`,
      ).toBe(true);
    }
  }
});
