import { BoardFixture, expect, test } from "./fixtures.js";

test("served epic orchestration prompt stays byte-identical across child states and respects lifecycle transitions", async ({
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

  try {
    await fixture.plan(
      [
        { ref: "epic", type: "epic", title: "Orchestrated epic", status: "open", priority: "high" },
        { ref: "readyEpic", type: "epic", title: "Ready container epic", status: "ready", priority: "high" },
        { ref: "blockedEpic", type: "epic", title: "Blocked epic", status: "blocked", priority: "high", blocked_reason: "Waiting for decision" },
        { ref: "doneEpic", type: "epic", title: "Done epic", status: "done", priority: "low" },
        { ref: "task", type: "task", title: "Ordinary task", status: "ready", priority: "high" },
      ],
      [],
    );

    const getEpic = async (id: string) => fixture.call("get_issue", { issue_id: id });
    const epicEmpty = await getEpic("ISSUE-1");

    // 1. Empty open epic: capture baseline orchestration prompt text.
    await page.goto(`${fixture.url}/issues/ISSUE-1`);
    await expect(app.locator(".connection")).toHaveText("Live");
    const orchBtn = app.getByRole("button", { name: "Copy orchestration prompt" });
    await orchBtn.focus();
    const emptyText = await page.locator("[data-prompt-hover-text]").innerText();
    await page.keyboard.press("Enter");
    expect(await page.evaluate(() => (window as any).__writes.at(-1))).toBe(emptyText);
    expect(emptyText).toContain(epicEmpty.id);
    expect(emptyText).toContain("ISSUE-1");
    expect(emptyText).toContain("list_issues");

    // 2. Add 101 mixed children (tasks/bugs, done/ready/open) to trigger pagination/truncation — prompt stays byte-identical!
    for (let offset = 0; offset < 101; offset += 50) {
      const batch = Array.from({ length: Math.min(50, 101 - offset) }, (_, i) => ({
        ref: `c${offset + i}`,
        type: i % 3 === 0 ? "bug" : "task",
        parent_ref: epicEmpty.id,
        title: `SECRET CHILD TITLE ${offset + i + 1}`,
        status: i % 5 === 0 ? "done" : i % 7 === 0 ? "open" : "ready",
      }));
      await fixture.call("apply_issue_plan", {
        idempotency_key: `epic-children-${offset}`,
        issues: batch,
        relations: [],
        decisions: [],
      });
    }

    await page.reload();
    await expect(app.locator(".connection")).toHaveText("Live");
    await orchBtn.focus();
    const populatedText = await page.locator("[data-prompt-hover-text]").innerText();
    expect(populatedText).toBe(emptyText);
    expect(populatedText.length).toBe(emptyText.length);
    expect(populatedText).not.toContain("SECRET CHILD TITLE");

    // 3. Denied clipboard opens manual fallback with exact text.
    await page.evaluate(() => {
      (window as any).__fail = true;
    });
    await orchBtn.click();
    const dialog = page.locator("[data-copy-fallback-dialog]");
    await expect(dialog).toBeVisible();
    await expect(dialog.getByLabel("Text to copy")).toHaveValue(emptyText);
    await page.keyboard.press("Escape");

    // 4. Live transition: closing the epic removes orchestration immediately without reload.
    await fixture.call("update_issue", {
      issue_id: "ISSUE-1",
      expected_version: epicEmpty.version,
      changes: { status: "done" },
    });
    await expect(app.getByRole("button", { name: "Copy orchestration prompt" })).toHaveCount(0);
    await expect(app.getByRole("button", { name: "Copy context prompt" })).toBeVisible();

    // 5. Ready epic offers orchestration (never implementation).
    await page.goto(`${fixture.url}/issues/ISSUE-2`);
    await expect(app.getByRole("button", { name: "Copy orchestration prompt" })).toBeVisible();
    await expect(app.getByRole("button", { name: "Copy implementation prompt" })).toHaveCount(0);

    // 6. Blocked epic offers blocker analysis (no orchestration).
    await page.goto(`${fixture.url}/issues/ISSUE-3`);
    await expect(app.getByRole("button", { name: "Copy orchestration prompt" })).toHaveCount(0);
    await expect(app.getByRole("button", { name: "Copy analysis prompt" })).toBeVisible();

    // 7. Done epic and ordinary task never offer orchestration.
    await page.goto(`${fixture.url}/issues/ISSUE-4`);
    await expect(app.getByRole("button", { name: "Copy orchestration prompt" })).toHaveCount(0);
    await expect(app.getByRole("button", { name: "Copy context prompt" })).toBeVisible();

    await page.goto(`${fixture.url}/issues/ISSUE-5`);
    await expect(app.getByRole("button", { name: "Copy orchestration prompt" })).toHaveCount(0);
    await expect(app.getByRole("button", { name: "Copy implementation prompt" })).toBeVisible();

    expect(requests.every((r) => r.method === "GET")).toBe(true);
  } finally {
    await fixture.close();
  }
});
