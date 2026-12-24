import { test, expect, BoardFixture, root } from "./fixtures.js";
import { appendFile, mkdir, readFile, stat } from "node:fs/promises";
import { platform, release, arch } from "node:os";
import { execFileSync } from "node:child_process";
import path from "node:path";

async function withBoard(
  binary: string,
  kind: "empty" | "seeded" | "100" | "101",
  run: (board: BoardFixture) => Promise<void>,
) {
  const board = await BoardFixture.create(binary, kind);
  try {
    await run(board);
  } finally {
    await board.close();
  }
}

test("setup failure closes children and removes fixture directory", async ({
  binary,
}) => {
  let directory = "";
  let children: import("node:child_process").ChildProcessWithoutNullStreams[] =
    [];
  await expect(
    BoardFixture.create(binary, "empty", true, (dir, processes) => {
      directory = dir;
      children = processes;
    }),
  ).rejects.toThrow("induced setup failure");
  expect(directory).toBeTruthy();
  expect(children).toHaveLength(2);
  for (const child of children)
    expect(child.exitCode !== null || child.signalCode !== null).toBeTruthy();
  await expect(stat(directory)).rejects.toMatchObject({ code: "ENOENT" });
});

test("empty board and seeded board expose their state", async ({
  binary,
  page,
}) => {
  const isPreview = process.env.BOARD_TEST_RENDERER === "preview";
  await withBoard(binary, "empty", async (board) => {
    await page.goto(board.url);
    if (isPreview) {
      const app = page.locator("#board-app");
      await expect(app.getByText("No active attempts.")).toBeVisible();
      await expect(
        app.locator('[data-status="ready"] .status-count-value'),
      ).toHaveText("0");
    } else {
      await expect(page.getByText("No issues yet.")).toBeVisible();
      await expect(page.getByText("No active attempts.")).toBeVisible();
    }
  });
  await withBoard(binary, "seeded", async (board) => {
    const issues = await board.call("list_issues", {});
    expect(
      issues.items.find((issue: any) => issue.display_id === "ISSUE-3"),
    ).toMatchObject({
      status: "ready",
      is_blocked: true,
      is_claimable: false,
      unresolved_blocker_count: 1,
    });
    await page.goto(board.url);
    if (isPreview) {
      const app = page.locator("#board-app");
      await expect(
        app.getByText("Add payment provider abstraction").first(),
      ).toBeVisible();
      await expect(app.locator(".attempt-row")).toHaveCount(2);
      await app.getByRole("button", { name: "Expand ISSUE-2" }).click();
      await expect(app.getByText("internal/payments").first()).toBeVisible();
      await app.getByRole("link", { name: "Graph", exact: true }).click();
      await expect(app.locator(".graph-timestamps")).toContainText(
        "6 nodes · 5 edges",
      );
      await expect(app.locator(".graph-node-row")).toHaveCount(6);
      await app.getByRole("link", { name: /^ISSUE-2:/ }).first().click();
      await expect(app.getByRole("heading", { name: "Add payment provider abstraction" })).toBeVisible();
      await expect(app.getByText("internal/payments").first()).toBeVisible();
      await app.getByRole("link", { name: "← Overview" }).click();
      await expect(
        app.getByRole("heading", { name: "Status board" }),
      ).toBeVisible();
    } else {
      await expect(
        page.getByText("Add payment provider abstraction").first(),
      ).toBeVisible();
      await expect(page.getByText("internal/payments")).toBeVisible();
      const graph = page
        .locator("section")
        .filter({ has: page.getByRole("heading", { name: "Planning graph" }) });
      await expect(graph).toContainText("6 nodes, 5 edges");
      await expect(graph.locator("svg a")).toHaveCount(6);
      await expect(graph.locator("svg line")).toHaveCount(5);
      await expect(
        page.getByText("waiting for the agreed maintenance window"),
      ).toBeVisible();
      await expect(
        page
          .locator("section")
          .filter({
            has: page.getByRole("heading", { name: "Active (leased) attempts" }),
          })
          .locator("tbody tr"),
      ).toHaveCount(2);
      await page
        .getByRole("link", { name: "ISSUE-2", exact: true })
        .first()
        .click();
      await expect(page.getByRole("heading", { name: /ISSUE-2/ })).toBeVisible();
      await expect(page.getByText("internal/payments").first()).toBeVisible();
      await page.getByRole("link", { name: "Return to board" }).click();
      await expect(
        page.getByRole("heading", { name: "Planning graph" }),
      ).toBeVisible();
    }
  });
});

for (const count of [100, 101] as const)
  test(`graph boundary ${count}`, async ({ binary, page }) => {
    const isPreview = process.env.BOARD_TEST_RENDERER === "preview";
    await withBoard(binary, String(count) as "100" | "101", async (board) => {
      await page.goto(board.url);
      if (isPreview) {
        const app = page.locator("#board-app");
        await app.getByRole("link", { name: "Graph", exact: true }).click();
        await expect(app.locator(".graph-node-row")).toHaveCount(100);
        if (count === 101) await expect(app.locator(".truncation")).toBeVisible();
        else await expect(app.locator(".truncation")).toHaveCount(0);
      } else {
        const graph = page
          .locator("section")
          .filter({ has: page.getByRole("heading", { name: "Planning graph" }) });
        await expect(graph.locator("svg a")).toHaveCount(100);
        if (count === 101) await expect(graph).toContainText(/truncat/i);
        else await expect(graph).not.toContainText(/truncat/i);
      }
    });
  });

test("ISSUE-418 direct search does not replay API request", async ({
  binary,
  page,
}) => {
  const isPreview = process.env.BOARD_TEST_RENDERER === "preview";
  const scope = isPreview ? page.locator("#board-app") : page;
  let requests = 0;
  await withBoard(binary, "seeded", async (board) => {
    page.on("request", (request) => {
      if (new URL(request.url()).pathname === "/api/search") requests++;
    });
    await page.goto(`${board.url}/search?q=payment`);
    await expect(scope.locator("[data-board-search-results] li")).toHaveCount(2);
  });
  if (!isPreview) {
    test.fail(true, "ISSUE-418: direct search replays the server-rendered query");
  }
  expect(requests).toBe(0);
});

test("ISSUE-418 direct search leaves Searching status", async ({
  binary,
  page,
}) => {
  const isPreview = process.env.BOARD_TEST_RENDERER === "preview";
  const scope = isPreview ? page.locator("#board-app") : page;
  let status = "";
  await withBoard(binary, "seeded", async (board) => {
    await page.goto(`${board.url}/search?q=payment`);
    await expect(scope.locator("[data-board-search-results] li")).toHaveCount(2);
    status = await scope.locator("[data-board-search-status]").innerText();
  });
  if (!isPreview) {
    test.fail(true, "ISSUE-418: direct search remains in Searching status");
  }
  expect(status).not.toContain("Searching");
  if (isPreview) {
    expect(status).toContain("2");
  }
});

test("ISSUE-419 issue detail stays fresh after first SSE catch-up", async ({
  binary,
  page,
}) => {
  const isPreview = process.env.BOARD_TEST_RENDERER === "preview";
  if (isPreview) {
    await withBoard(binary, "seeded", async (board) => {
      const catchup = page.waitForResponse(
        (response) =>
          new URL(response.url()).pathname === "/api/issues/ISSUE-2" &&
          response.request().resourceType() === "fetch",
      );
      await page.goto(`${board.url}/issues/ISSUE-2`);
      const app = page.locator("#board-app");
      await expect(app.getByRole("heading", { name: "Add payment provider abstraction" })).toBeVisible();
      const response = await catchup;
      expect([200, 304]).toContain(response.status());
      await expect(app.locator(".connection")).toHaveText("Live");
    });
    return;
  }
  let stale = false;
  await withBoard(binary, "seeded", async (board) => {
    const catchup = page.waitForResponse(
      (response) =>
        new URL(response.url()).pathname === "/issues/ISSUE-2" &&
        response.request().resourceType() === "fetch",
    );
    await page.goto(`${board.url}/issues/ISSUE-2`);
    await expect(page.getByRole("heading", { name: /ISSUE-2/ })).toBeVisible();
    const response = await catchup;
    expect(response.status()).toBe(200);
    await page.waitForFunction(
      () => (window as any).__rhizomeBoardLiveClient?.sseConnected,
    );
    await page.evaluate(async () => {
      await (window as any).__rhizomeBoardLiveClient.refreshPromise;
    });
    stale = await page.locator("#board-refresh-status").isVisible();
  });
  test.fail(true, "ISSUE-419: detail reports stale after SSE catch-up");
  expect(stale).toBe(false);
});

test("performance baseline: five fresh contexts per fixture", async ({
  binary,
  browser,
}, testInfo) => {
  const output = path.resolve(testInfo.outputDir, "baseline.jsonl");
  await mkdir(testInfo.outputDir, { recursive: true });
  const metadata = {
    os: `${platform()} ${release()} ${arch()}`,
    node: process.version,
    go: execFileSync("go", ["version"], { encoding: "utf8" }).trim(),
    chromium: browser.version(),
    npm: process.env.npm_config_user_agent?.match(/(?:^|\s)npm\/([^\s]+)/)?.[1],
    playwright: JSON.parse(
      await readFile(
        path.resolve(
          root,
          "internal/adapters/cli/board_ui/node_modules/@playwright/test/package.json",
        ),
        "utf8",
      ),
    ).version,
    revision: execFileSync("git", ["rev-parse", "HEAD"], {
      cwd: root,
      encoding: "utf8",
    }).trim(),
    binaryBytes: (await stat(binary)).size,
  };
  const isPreview = process.env.BOARD_TEST_RENDERER === "preview";
  const refreshPath = isPreview ? "/api/board" : "/";
  expect(metadata.npm, "Run the baseline using npm run test:e2e").toBeTruthy();
  for (const kind of ["empty", "seeded", "100", "101"] as const)
    await withBoard(binary, kind, async (board) => {
      const samples: { navigationMs: number; htmlBytes: number }[] = [];
      const refreshes: { phase: string; status: number; bytes: number }[] = [];
      for (let i = 0; i < 5; i++) {
        const context = await browser.newContext({ timezoneId: "UTC" });
        try {
          const page = await context.newPage();
          let phase = "catchup";
          const observed: {
            phase: string;
            response: import("@playwright/test").Response;
          }[] = [];
          const failures: string[] = [];
          const isConditionalBoardRequest = (
            request: import("@playwright/test").Request,
          ) =>
            new URL(request.url()).pathname === refreshPath &&
            request.resourceType() === "fetch" &&
            Boolean(request.headers()["if-none-match"]);
          page.on("response", (response) => {
            if (isConditionalBoardRequest(response.request()))
              observed.push({ phase, response });
          });
          page.on("requestfailed", (request) => {
            if (isConditionalBoardRequest(request))
              failures.push(`${phase}: ${request.failure()?.errorText}`);
          });
          const settleRefresh = async () => {
            if (isPreview) {
              await expect(page.locator("#board-app .connection")).toHaveText(
                "Live",
              );
              return;
            }
            await page.evaluate(async () => {
              const client = (window as any).__rhizomeBoardLiveClient;
              while (client.refreshPromise) await client.refreshPromise;
            });
          };
          const unchangedPromise = page.waitForResponse(
            (r) =>
              new URL(r.url()).pathname === refreshPath &&
              r.request().resourceType() === "fetch",
          );
          const start = performance.now();
          const response = await page.goto(board.url, { waitUntil: "commit" });
          if (isPreview) {
            await (
              kind === "empty"
                ? page.locator("#board-app").getByText("No active attempts.")
                : page.locator("#board-app").locator(".attempt-row, .graph-node-row, .blocker-row, .status-count-card").first()
            ).waitFor({ state: "visible" });
          } else {
            await (
              kind === "empty"
                ? page.getByText("No issues yet.")
                : page.locator("tbody tr").first()
            ).waitFor({ state: "visible" });
          }
          const navigationMs = performance.now() - start;
          samples.push({
            navigationMs,
            htmlBytes: (await response!.body()).length,
          });
          const unchanged = await unchangedPromise;
          expect(unchanged.status()).toBe(304);
          expect(unchanged.request().headers()["if-none-match"]).toBeTruthy();
          await settleRefresh();
          if (i === 4) {
            phase = "update";
            const changedPromise = page.waitForResponse(
              (r) =>
                new URL(r.url()).pathname === refreshPath &&
                r.request().resourceType() === "fetch",
            );
            if (kind === "empty")
              await board.call("create_issue", {
                type: "task",
                title: "Updated",
                status: "ready",
              });
            else
              await board.call("update_issue", {
                issue_id: isPreview && kind === "seeded" ? "ISSUE-2" : "ISSUE-1",
                expected_version: 1,
                changes: { title: "Updated" },
              });
            const changed = await changedPromise;
            expect(changed.status()).toBe(200);
            expect(changed.request().headers()["if-none-match"]).toBeTruthy();
            if (isPreview) {
              if (kind === "seeded") {
                await expect(
                  page.locator("#board-app").getByText("Updated").first(),
                ).toBeVisible();
              } else if (kind === "empty") {
                await expect(
                  page
                    .locator("#board-app")
                    .locator('[data-status="ready"] .status-count-value'),
                ).toHaveText("1");
              }
            } else {
              await expect(page.getByText("Updated").first()).toBeVisible();
            }
            await settleRefresh();
          }
          // Cut off observation once the catch-up or visible update has been
          // reconciled and the client's refresh queue has drained. No idle delay
          // is included; later SSE notifications belong to a different phase.
          phase = "after-cutoff";
          expect(failures).toEqual([]);
          for (const entry of observed) {
            const status = entry.response.status();
            const bytes =
              status === 304
                ? (await entry.response.request().sizes()).responseBodySize
                : (await entry.response.body()).length;
            refreshes.push({ phase: entry.phase, status, bytes });
          }
          expect(refreshes.filter((r) => r.phase === "after-cutoff")).toEqual(
            [],
          );
          expect(
            refreshes.every((r) => r.status === 200 || r.status === 304),
          ).toBe(true);
        } finally {
          await context.close();
        }
      }
      const sorted = samples.map((s) => s.navigationMs).sort((a, b) => a - b);
      const record = {
        ...metadata,
        fixture: kind,
        samples,
        medianNavigationMs: sorted[2],
        observationCutoff:
          "client refresh queue drained after catch-up or visible update reconciliation; no idle delay",
        refreshes,
        unchangedCount: refreshes.filter((r) => r.status === 304).length,
        unchangedBytes: refreshes
          .filter((r) => r.status === 304)
          .reduce((n, r) => n + r.bytes, 0),
        changedCount: refreshes.filter((r) => r.status === 200).length,
        changedBytes: refreshes
          .filter((r) => r.status === 200)
          .reduce((n, r) => n + r.bytes, 0),
      };
      await appendFile(output, JSON.stringify(record) + "\n");
    });
  console.log(`Raw baseline: ${output}`);
});
