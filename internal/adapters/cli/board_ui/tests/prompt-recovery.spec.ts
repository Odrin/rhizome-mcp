import { BoardFixture, expect, test } from "./fixtures.js";

test("served issue detail shows resume prompt for checkpointed interrupted work and removes it on live claim", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "empty");
  const app = page.locator("#board-app");
  await page.addInitScript(() => {
    (window as any).__writes = [];
    Object.defineProperty(navigator, "clipboard", {
      configurable: true,
      value: {
        writeText: async (text: string) => {
          (window as any).__writes.push(text);
        },
      },
    });
  });

  try {
    await fixture.plan(
      [
        { ref: "res", type: "task", title: "Interrupted with checkpoint", status: "ready", priority: "high" },
        { ref: "nock", type: "task", title: "Interrupted without checkpoint", status: "ready", priority: "medium" },
        { ref: "fail", type: "task", title: "Failed attempt task", status: "ready", priority: "medium" },
      ],
      [],
    );

    // 1. Interrupted WITH checkpoint -> resumable.
    const claimRes = await fixture.call("claim_issue", { issue_id: "ISSUE-1", lease_seconds: 900 });
    await fixture.call("save_attempt_note", {
      attempt_id: claimRes.attempt.id,
      lease_token: claimRes.lease_token,
      kind: "checkpoint",
      content: "SECRET CHECKPOINT BODY DO NOT EMBED",
      next_steps: ["Continue step 2"],
    });
    await fixture.call("finish_attempt", {
      attempt_id: claimRes.attempt.id,
      lease_token: claimRes.lease_token,
      outcome: "interrupted",
      interruption_reason_code: "handoff",
      result_summary: "Handed off with checkpoint",
    });

    // 2. Interrupted WITHOUT checkpoint -> NOT resumable.
    const claimNock = await fixture.call("claim_issue", { issue_id: "ISSUE-2", lease_seconds: 900 });
    await fixture.call("finish_attempt", {
      attempt_id: claimNock.attempt.id,
      lease_token: claimNock.lease_token,
      outcome: "interrupted",
      interruption_reason_code: "handoff",
      result_summary: "No checkpoint saved",
    });

    // 3. Failed attempt -> NOT resumable.
    const claimFail = await fixture.call("claim_issue", { issue_id: "ISSUE-3", lease_seconds: 900 });
    await fixture.call("finish_attempt", {
      attempt_id: claimFail.attempt.id,
      lease_token: claimFail.lease_token,
      outcome: "failed",
      failure_reason_code: "tests_failed",
      result_summary: "Tests failed",
    });

    await page.goto(`${fixture.url}/issues/ISSUE-1`);
    await expect(app.locator(".connection")).toHaveText("Live");
    const resumeBtn = app.getByRole("button", { name: "Copy resume prompt" });
    await expect(resumeBtn).toBeVisible();
    await resumeBtn.focus();
    const preview = await page.locator("[data-prompt-hover-text]").innerText();
    expect(preview).toContain(claimRes.attempt.id);
    expect(preview).not.toContain("SECRET CHECKPOINT BODY");
    await resumeBtn.click();
    expect(await page.evaluate(() => (window as any).__writes.at(-1))).toBe(preview);

    // Implementation and context remain accessible in More actions.
    await app.getByRole("button", { name: "More actions" }).click();
    const menu = page.locator("[data-prompt-menu]");
    await expect(menu.getByRole("menuitem", { name: "Copy implementation prompt" })).toBeVisible();
    await expect(menu.getByRole("menuitem", { name: "Copy context prompt" })).toBeVisible();
    await page.keyboard.press("Escape");

    // Live takeover by another agent immediately removes Resume.
    await fixture.call("claim_issue", { issue_id: "ISSUE-1", lease_seconds: 900 });
    await expect(app.getByRole("button", { name: "Copy resume prompt" })).toHaveCount(0);
    await expect(app.getByRole("button", { name: "Copy context prompt" })).toBeVisible();

    // Non-checkpointed and failed attempts never offer Resume.
    for (const id of ["ISSUE-2", "ISSUE-3"]) {
      await page.goto(`${fixture.url}/issues/${id}`);
      await expect(app.getByRole("button", { name: "Copy resume prompt" })).toHaveCount(0);
      await expect(app.getByRole("button", { name: "Copy implementation prompt" })).toBeVisible();
    }
  } finally {
    await fixture.close();
  }
});

test("served overview blocker rows and detail expose read-only blocker and gate analysis prompts without extra fetches", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "empty");
  const app = page.locator("#board-app");
  const requests: { method: string; path: string }[] = [];
  page.on("request", (req) => {
    requests.push({ method: req.method(), path: new URL(req.url()).pathname });
  });

  await page.addInitScript(() => {
    (window as any).__writes = [];
    Object.defineProperty(navigator, "clipboard", {
      configurable: true,
      value: {
        writeText: async (text: string) => {
          (window as any).__writes.push(text);
        },
      },
    });
  });

  try {
    await fixture.plan(
      [
        { ref: "src", type: "task", title: "Upstream blocker", status: "open", priority: "high" },
        { ref: "dep", type: "task", title: "Dep blocked ready", status: "ready", priority: "high" },
        { ref: "man", type: "task", title: "Manual blocked", status: "blocked", priority: "high", blocked_reason: "SECRET MANUAL REASON" },
        { ref: "both", type: "task", title: "Both blocked", status: "blocked", priority: "high", blocked_reason: "BOTH SECRET REASON" },
        { ref: "gate", type: "task", title: "Gated active task", status: "ready", priority: "high" },
      ],
      [
        { source_ref: "src", target_ref: "dep", type: "blocks" },
        { source_ref: "src", target_ref: "both", type: "blocks" },
      ],
    );

    // Add workflow policy requiring attempt_evidence for all tasks.
    await fixture.call("manage_workflow_policy", {
      action: "create",
      selector: { issue_types: ["task"] },
      requirements: [
        { key: "unit_tests", kind: "attempt_evidence", evidence_key: "unit_tests" },
      ],
    });

    // Claim ISSUE-5 (active work with unmet gate -> gate analysis remains available).
    const gateClaim = await fixture.call("claim_issue", {
      issue_id: "ISSUE-5",
      lease_seconds: 900,
    });

    await page.goto(fixture.url);
    await expect(app.locator(".connection")).toHaveText("Live");

    // Active attempt row for ISSUE-5 shows checkpoint count and read-only Copy gate analysis prompt.
    const attempt5 = app.locator(".attempt-row").filter({ hasText: "ISSUE-5" });
    await expect(attempt5.locator("[data-checkpoint-progress]")).toContainText("0 checkpoints");
    const attemptGateBtn = attempt5.getByRole("button", { name: "Copy gate analysis prompt" });
    await expect(attemptGateBtn).toBeVisible();
    await attemptGateBtn.click();
    const attemptGateCopied: string = await page.evaluate(() => (window as any).__writes.at(-1));
    expect(attemptGateCopied).toContain("`analysis_mode`: `gates`");
    expect(attemptGateCopied).toContain("grants no takeover");

    // Overview BlockerRows expose Copy analysis prompt without per-row /api/issues fetches.
    const blockerButtons = app.locator(".blocker-row").getByRole("button", { name: "Copy analysis prompt" });
    await expect(blockerButtons).toHaveCount(3);
    await blockerButtons.first().click();
    const overviewCopied: string = await page.evaluate(() => (window as any).__writes.at(-1));
    expect(overviewCopied).toContain("`analysis_mode`: `blockers`");
    expect(overviewCopied).not.toContain("SECRET MANUAL REASON");
    expect(overviewCopied).not.toContain("BOTH SECRET REASON");

    expect(requests.every((r) => r.method === "GET")).toBe(true);
    expect(
      requests
        .filter((r) => r.path.startsWith("/api/"))
        .every((r) => r.path === "/api/board" || r.path === "/api/events" || r.path === "/api/changes"),
    ).toBe(true);

    // Active task with unmet gate shows Copy gate analysis prompt (no resume/takeover).
    await page.goto(`${fixture.url}/issues/ISSUE-5`);
    await expect(app.locator(".connection")).toHaveText("Live");
    const gateBtn = app.getByRole("button", { name: "Copy gate analysis prompt" });
    await expect(gateBtn).toBeVisible();
    await gateBtn.click();
    const gateCopied: string = await page.evaluate(() => (window as any).__writes.at(-1));
    expect(gateCopied).toContain("`analysis_mode`: `gates`");
    expect(gateCopied).toContain("grants no takeover");
    await expect(app.getByRole("button", { name: "Copy resume prompt" })).toHaveCount(0);

    // Satisfy the gate -> Copy gate analysis prompt disappears live.
    await fixture.call("submit_gate_evidence", {
      attempt_id: gateClaim.attempt.id,
      lease_token: gateClaim.lease_token,
      key: "unit_tests",
      result: "satisfied",
      summary: "All tests pass",
    });
    await expect(app.getByRole("button", { name: "Copy gate analysis prompt" })).toHaveCount(0);
    await expect(app.getByRole("button", { name: "Copy context prompt" })).toBeVisible();

    // Standalone Copy issue ID and Copy issue link stay usable.
    await expect(app.getByRole("button", { name: "Copy issue ID" })).toBeEnabled();
    await expect(app.getByRole("button", { name: "Copy issue link" })).toBeEnabled();
  } finally {
    await fixture.close();
  }
});
