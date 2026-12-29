import { BoardFixture, expect, test } from "./fixtures.js";
import { execFileSync, spawnSync } from "node:child_process";
import { mkdtemp, readFile, rename, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import path from "node:path";
import { pathToFileURL } from "node:url";

async function exportIsolatedSnapshot(board: BoardFixture, name = "snapshot.html") {
  const exported = path.join(board.dir, name);
  const stdout = execFileSync(
    board.binary,
    ["--data-root", path.join(board.dir, "data"), "board", "--output", exported],
    { cwd: path.join(board.dir, "project"), encoding: "utf8" },
  );
  const isolatedDir = await mkdtemp(path.join(tmpdir(), "rhizome-snapshot-only-"));
  const isolatedFile = path.join(isolatedDir, name);
  await rename(exported, isolatedFile);
  return { isolatedDir, isolatedFile, stdout };
}

test("CLI --output works with table and JSON stdout and stays mutually exclusive with --serve", async ({ binary }) => {
  const board = await BoardFixture.create(binary, "seeded");
  try {
    const projectDir = path.join(board.dir, "project");
    const dataDir = path.join(board.dir, "data");
    const tableFile = path.join(board.dir, "table.html");
    const jsonFile = path.join(board.dir, "json.html");
    const mutualFile = path.join(board.dir, "mutual.html");

    const tableStdout = execFileSync(
      binary,
      ["--data-root", dataDir, "board", "--output", tableFile],
      { cwd: projectDir, encoding: "utf8" },
    );
    expect(tableStdout).toContain("ISSUE-2");
    expect(tableStdout).toContain("ISSUE-6");
    expect(await readFile(tableFile, "utf8")).toContain('<body class="board-snapshot">');

    const jsonStdout = execFileSync(
      binary,
      ["--data-root", dataDir, "board", "--format", "json", "--output", jsonFile],
      { cwd: projectDir, encoding: "utf8" },
    );
    const parsed = JSON.parse(jsonStdout);
    expect(parsed.active_attempts.length).toBeGreaterThanOrEqual(2);
    expect(await readFile(jsonFile, "utf8")).toContain('<body class="board-snapshot">');

    const mutual = spawnSync(
      binary,
      ["--data-root", dataDir, "board", "--serve", "--output", mutualFile],
      { cwd: projectDir, encoding: "utf8" },
    );
    expect(mutual.status).not.toBe(0);
    expect(`${mutual.stdout}\n${mutual.stderr}`).toContain("mutually exclusive");
  } finally {
    await board.close();
  }
});

test("isolated offline snapshot renders securely with CSS-only themes, print light mode, and no overflow", async ({ binary, browser }) => {
  const hostileTitle = 'Hostile <script>alert("xss")</script> & <b>bold</b>';
  const hostileReason = "Blocked on <img src=x onerror=alert(1)>";
  const longPath = "internal/very/deeply/nested/extremely_long_segment_that_must_wrap_cleanly_without_overflowing_viewport/file.go";

  const board = await BoardFixture.create(binary, "seeded");
  let isolatedDir = "";
  let isolatedFile = "";
  let reviewID = "";
  try {
    await board.plan(
      [
        {
          ref: "hostile",
          type: "task",
          title: hostileTitle,
          status: "blocked",
          priority: "high",
          blocked_reason: hostileReason,
        },
        {
          ref: "longpath",
          type: "task",
          title: "Long reservation wrapping check",
          status: "ready",
          priority: "low",
        },
      ],
      [],
    );
    await board.call("claim_issue", {
      issue_id: "ISSUE-8",
      lease_seconds: 900,
      resources: [{ kind: "file", path: longPath }],
    });

    const claimedForReview = await board.call("claim_issue", {
      issue_id: "ISSUE-5",
      lease_seconds: 900,
    });
    const finishedForReview = await board.call("finish_attempt", {
      attempt_id: claimedForReview.attempt.id,
      lease_token: claimedForReview.lease_token,
      outcome: "completed",
      target_issue_status: "review",
      result_summary: "Ready for snapshot review test",
    });
    const review = await board.call("create_review_request", {
      issue_id: "ISSUE-5",
      target_issue_version: finishedForReview.issue.version,
      target_event_id: finishedForReview.latest_event_id,
    });
    reviewID = review.id ?? review.review_request?.id ?? "";
    expect(reviewID).not.toBe("");

    const exported = await exportIsolatedSnapshot(board, "seeded.html");
    isolatedDir = exported.isolatedDir;
    isolatedFile = exported.isolatedFile;
  } finally {
    await board.close();
  }

  const context = await browser.newContext({
    javaScriptEnabled: false,
    colorScheme: "light",
    viewport: { width: 1440, height: 900 },
  });
  try {
    const html = await readFile(isolatedFile, "utf8");
    expect(html).not.toContain("localStorage");
    expect(html).not.toContain("http://");
    expect(html).not.toContain("https://");
    expect(html).toContain("url(#board-arrow)");

    const page = await context.newPage();
    const externalRequests: string[] = [];
    page.on("request", (req) => {
      if (!req.url().startsWith("file:")) {
        externalRequests.push(req.url());
      }
    });
    await context.setOffline(true);
    await page.goto(pathToFileURL(isolatedFile).href);

    expect(externalRequests).toEqual([]);
    await expect(page.locator("body.board-snapshot")).toBeVisible();
    await expect(page.locator("script")).toHaveCount(0);
    await expect(page.locator("form")).toHaveCount(0);
    await expect(page.locator('link[rel="stylesheet"]')).toHaveCount(0);
    await expect(page.locator('a[href^="/issues/"]')).toHaveCount(0);

    await expect(page.locator(".generated").first()).toHaveText(
      /^Generated \d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z$/,
    );
    await expect(page.getByText(hostileTitle, { exact: true })).toBeVisible();
    await expect(page.getByText(hostileReason, { exact: true })).toBeVisible();
    await expect(page.getByText(`file: ${longPath}`)).toBeVisible();
    await expect(page.getByText(reviewID, { exact: true })).toBeVisible();

    await page.locator("details summary").click();
    await expect(page.locator("details pre")).toBeVisible();
    await expect(page.locator("details pre")).toContainText("ISSUE-2");

    // CSS-only theme switching with JavaScript disabled.
    await expect(page.locator("body")).toHaveCSS("background-color", "rgb(247, 248, 250)");
    await expect(page.locator("body")).toHaveCSS("color", "rgb(27, 33, 40)");
    await page.getByLabel("Dark").check();
    await expect(page.locator("body")).toHaveCSS("background-color", "rgb(16, 18, 20)");
    await expect(page.locator("body")).toHaveCSS("color", "rgb(241, 243, 245)");
    await page.getByLabel("Light").check();
    await expect(page.locator("body")).toHaveCSS("background-color", "rgb(247, 248, 250)");

    // Print media forces legible light output even when Dark theme radio is checked.
    await page.getByLabel("Dark").check();
    await page.emulateMedia({ media: "print" });
    await expect(page.locator("body")).toHaveCSS("background-color", "rgb(255, 255, 255)");
    await expect(page.locator("body")).toHaveCSS("color", "rgb(27, 33, 40)");
    await expect(page.locator(".theme-controls")).toBeHidden();
    await page.emulateMedia({ media: "screen" });
    await page.getByLabel("System").check();

    // Responsive check at 1440px and 390px without horizontal document overflow.
    for (const viewport of [
      { width: 1440, height: 900 },
      { width: 390, height: 844 },
    ]) {
      await page.setViewportSize(viewport);
      const overflow = await page.evaluate(
        () => document.documentElement.scrollWidth - window.innerWidth,
      );
      expect(overflow).toBeLessThanOrEqual(0);
    }
  } finally {
    await context.close();
    if (isolatedDir) await rm(isolatedDir, { recursive: true, force: true });
  }
});

test("empty and 101-truncated snapshots render offline with JS disabled", async ({ binary, browser }) => {
  const emptyBoard = await BoardFixture.create(binary, "empty");
  let emptyExport: { isolatedDir: string; isolatedFile: string };
  try {
    emptyExport = await exportIsolatedSnapshot(emptyBoard, "empty.html");
  } finally {
    await emptyBoard.close();
  }

  const truncatedBoard = await BoardFixture.create(binary, "101");
  let truncatedExport: { isolatedDir: string; isolatedFile: string };
  try {
    truncatedExport = await exportIsolatedSnapshot(truncatedBoard, "truncated.html");
  } finally {
    await truncatedBoard.close();
  }

  const context = await browser.newContext({
    javaScriptEnabled: false,
    colorScheme: "light",
  });
  try {
    await context.setOffline(true);
    const page = await context.newPage();

    await page.goto(pathToFileURL(emptyExport.isolatedFile).href);
    await expect(page.getByText("No active attempts.")).toBeVisible();
    await expect(page.getByText("No blocked issues.")).toBeVisible();
    await expect(page.getByText("No open review requests.")).toBeVisible();
    await expect(page.locator(".graph svg .graph-empty")).toHaveText("No planning graph nodes.");

    await page.goto(pathToFileURL(truncatedExport.isolatedFile).href);
    await expect(page.getByText(/\(truncated\)/)).toBeVisible();
    await expect(page.locator(".graph svg rect.graph-node").first()).toBeVisible();
    await expect(page.locator('a[href^="/issues/"]')).toHaveCount(0);
    await page.locator("details summary").click();
    await expect(page.locator("details pre")).toBeVisible();
  } finally {
    await context.close();
    await rm(emptyExport.isolatedDir, { recursive: true, force: true });
    await rm(truncatedExport.isolatedDir, { recursive: true, force: true });
  }
});
