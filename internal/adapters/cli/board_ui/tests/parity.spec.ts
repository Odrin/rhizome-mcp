import { test, expect, BoardFixture } from "./fixtures.js";
import http from "node:http";

interface RawResponse {
  status: number;
  headers: http.IncomingHttpHeaders;
  body: string;
}

function rawRequest(
  baseUrl: string,
  reqPath: string,
  options: { method?: string; headers?: Record<string, string> } = {},
): Promise<RawResponse> {
  const parsed = new URL(baseUrl);
  return new Promise((resolve, reject) => {
    const req = http.request(
      {
        hostname: parsed.hostname,
        port: parsed.port,
        path: reqPath,
        method: options.method ?? "GET",
        headers: options.headers,
      },
      (res) => {
        const chunks: Buffer[] = [];
        res.on("data", (chunk) => chunks.push(Buffer.from(chunk)));
        res.on("end", () => {
          resolve({
            status: res.statusCode ?? 0,
            headers: res.headers,
            body: Buffer.concat(chunks).toString("utf8"),
          });
        });
      },
    );
    req.on("error", reject);
    req.end();
  });
}

test("HTTP transport parity, validators, security headers, authority checks, and redaction", async ({
  binary,
}) => {
  const board = await BoardFixture.create(binary, "seeded");
  try {
    // Canonical single loopback URL from stdout.
    expect(board.url).toMatch(/^http:\/\/127\.0\.0\.1:\d+$/);

    // Claim ISSUE-5 so we can confirm its private lease_token never leaks.
    const claimed = await board.call("claim_issue", {
      issue_id: "ISSUE-5",
      lease_seconds: 900,
    });
    const secretLeaseToken: string = claimed.lease_token;
    expect(secretLeaseToken.length).toBeGreaterThan(8);

    // GET vs HEAD length parity + security headers.
    const parityPaths = [
      "/",
      "/api/board",
      "/issues/ISSUE-2",
      "/api/issues/ISSUE-2",
      "/search?q=payment",
      "/api/search?q=payment",
    ];
    for (const p of parityPaths) {
      const getRes = await rawRequest(board.url, p, { method: "GET" });
      const headRes = await rawRequest(board.url, p, { method: "HEAD" });
      expect(getRes.status, `GET ${p}`).toBe(200);
      expect(headRes.status, `HEAD ${p}`).toBe(200);
      expect(headRes.body, `HEAD ${p} body`).toBe("");
      const getLen = Buffer.byteLength(getRes.body, "utf8");
      const headLen = Number(headRes.headers["content-length"]);
      expect(Number.isFinite(headLen), `HEAD content-length numeric ${p}`).toBe(true);
      if (p === "/" || p === "/api/board") {
        // generated_at is RFC3339Nano (trailing zeros omitted), so two live snapshots can differ by a few bytes.
        expect(Math.abs(headLen - getLen), `HEAD/GET content-length ${p}`).toBeLessThanOrEqual(4);
      } else {
        expect(headRes.headers["content-length"], `HEAD/GET content-length ${p}`).toBe(String(getLen));
      }
      expect(getRes.headers["content-security-policy"], `CSP ${p}`).toContain("default-src 'none'");
      expect(getRes.headers["x-content-type-options"], `nosniff ${p}`).toBe("nosniff");
      expect(getRes.headers["referrer-policy"], `referrer ${p}`).toBe("no-referrer");
      expect(getRes.headers["cache-control"], `cache-control ${p}`).toBe("no-store");

      // Redaction checks.
      expect(getRes.body).not.toContain(secretLeaseToken);
      expect(getRes.body).not.toContain(board.dir);
      expect(getRes.body).not.toContain(".db");
    }

    // Matching and mismatching conditional requests (ETag).
    for (const apiPath of ["/api/board", "/api/issues/ISSUE-2"]) {
      const initial = await rawRequest(board.url, apiPath);
      const etag = initial.headers.etag;
      expect(etag, `ETag on ${apiPath}`).toBeTruthy();

      const notModified = await rawRequest(board.url, apiPath, {
        headers: { "If-None-Match": String(etag) },
      });
      expect(notModified.status).toBe(304);
      expect(notModified.body).toBe("");

      const mismatch = await rawRequest(board.url, apiPath, {
        headers: { "If-None-Match": '"stale-etag"' },
      });
      expect(mismatch.status).toBe(200);
      expect(mismatch.body.length).toBeGreaterThan(0);
      expect(mismatch.headers.etag).toBe(etag);
    }

    // 400 malformed host and paths.
    for (const badPath of ["/issues/", "/api/issues/", "/api/search?limit=9999"]) {
      const res = await rawRequest(board.url, badPath);
      expect(res.status, `400 ${badPath}`).toBe(400);
      expect(res.body).not.toContain(secretLeaseToken);
      expect(res.body).not.toContain(board.dir);
    }
    const badHost = await rawRequest(board.url, "/", {
      headers: { Host: "bad host:1" },
    });
    expect(badHost.status).toBe(400);

    // 403 cross-origin Origin header.
    for (const originPath of ["/", "/api/board"]) {
      const res = await rawRequest(board.url, originPath, {
        headers: { Origin: "http://evil.example" },
      });
      expect(res.status, `403 ${originPath}`).toBe(403);
    }

    // 404 unknown, missing, and playground paths.
    for (const missingPath of [
      "/does-not-exist",
      "/issues/ISSUE-999999",
      "/api/issues/ISSUE-999999",
      "/playground/",
      "/playground/index.html",
    ]) {
      const res = await rawRequest(board.url, missingPath);
      expect(res.status, `404 ${missingPath}`).toBe(404);
      expect(res.body).not.toContain(secretLeaseToken);
      expect(res.body).not.toContain(board.dir);
    }

    // 405 unsupported methods.
    for (const [method, mPath] of [
      ["POST", "/"],
      ["PUT", "/api/board"],
      ["DELETE", "/issues/ISSUE-2"],
    ] as const) {
      const res = await rawRequest(board.url, mPath, { method });
      expect(res.status, `405 ${method} ${mPath}`).toBe(405);
      expect(String(res.headers.allow)).toContain("GET");
      expect(String(res.headers.allow)).toContain("HEAD");
    }

    // 421 mismatched Host authority.
    const misdirected = await rawRequest(board.url, "/", {
      headers: { Host: "evil.example:80" },
    });
    expect(misdirected.status).toBe(421);
  } finally {
    await board.close();
  }
});

test("SSE coalescing, reconnect, visibility resume, 503 resilience, lease expiry, concurrent mutations, and truncation", async ({
  binary,
  browser,
}) => {
  const board = await BoardFixture.create(binary, "seeded");
  try {
    const context = await browser.newContext({ timezoneId: "UTC" });
    try {
      const page = await context.newPage();
      const errors: string[] = [];
      page.on("pageerror", (error) => errors.push(error.message || String(error)));

      const boardFetches: { status: number; bytes: number; hasIfNoneMatch: boolean }[] = [];
      page.on("response", async (res) => {
        if (
          new URL(res.url()).pathname === "/api/board" &&
          res.request().resourceType() === "fetch"
        ) {
          const status = res.status();
          const hasIfNoneMatch = Boolean(res.request().headers()["if-none-match"]);
          const bytes =
            status === 304
              ? (await res.request().sizes()).responseBodySize
              : (await res.body()).length;
          boardFetches.push({ status, bytes, hasIfNoneMatch });
        }
      });

      await page.goto(`${board.url}/`);
      const app = page.locator("#board-app");
      await expect(app.locator(".connection")).toHaveText("Live");
      // Initial SSE open+ready coalesces into one conditional catch-up returning 304 with 0 bytes.
      expect(boardFetches.length).toBe(1);
      expect(boardFetches[0]).toMatchObject({
        status: 304,
        bytes: 0,
        hasIfNoneMatch: true,
      });

      // SSE outage & reconnect while preserving last good data.
      await context.setOffline(true);
      await board.call("update_issue", {
        issue_id: "ISSUE-2",
        expected_version: 1,
        changes: { title: "Reconnected update" },
      });
      await expect(app.locator(".connection")).not.toHaveText("Live", { timeout: 15_000 });
      await expect(app.getByText("Add payment provider abstraction").first()).toBeVisible();
      await context.setOffline(false);
      await expect(app.locator(".connection")).toHaveText("Live", { timeout: 20_000 });
      await expect(app.getByText("Reconnected update").first()).toBeVisible({ timeout: 20_000 });

      // Tab hide/resume catches up mutations made while hidden.
      await page.evaluate(() => {
        Object.defineProperty(document, "hidden", { configurable: true, get: () => true });
        document.dispatchEvent(new Event("visibilitychange"));
      });
      await board.call("update_issue", {
        issue_id: "ISSUE-6",
        expected_version: 1,
        changes: { title: "Resume update" },
      });
      await page.evaluate(() => {
        Object.defineProperty(document, "hidden", { configurable: true, get: () => false });
        document.dispatchEvent(new Event("visibilitychange"));
      });
      await expect(app.getByText("Resume update").first()).toBeVisible();

      // Controlled 503 preserves last good data and recovers when service returns.
      let failOnce = true;
      await page.route("**/api/board", async (route) => {
        if (failOnce && route.request().resourceType() === "fetch") {
          failOnce = false;
          await route.fulfill({ status: 503, contentType: "text/plain", body: "unavailable" });
          return;
        }
        await route.continue();
      });
      await board.call("update_issue", {
        issue_id: "ISSUE-2",
        expected_version: 2,
        changes: { title: "After 503 recovery" },
      });
      await expect(app.getByText("Reconnected update").first()).toBeVisible();
      await expect(app.getByText("After 503 recovery").first()).toBeVisible({ timeout: 15_000 });
      await page.unroute("**/api/board");

      // Controlled expired-lease display renders 0s without crashing.
      let expireOnce = true;
      await page.route("**/api/board", async (route) => {
        if (expireOnce && route.request().resourceType() === "fetch") {
          expireOnce = false;
          const res = await route.fetch();
          const json = await res.json();
          if (Array.isArray(json.active_attempts) && json.active_attempts.length > 0) {
            json.active_attempts[0].lease_expires_at = "2020-01-01T00:00:00Z";
          }
          await route.fulfill({
            status: 200,
            contentType: "application/json; charset=utf-8",
            body: JSON.stringify(json),
            headers: {
              etag: '"expired-lease-test"',
              "cache-control": "no-store",
            },
          });
          return;
        }
        await route.continue();
      });
      await board.call("update_issue", {
        issue_id: "ISSUE-4",
        expected_version: 1,
        changes: { title: "Expired lease check" },
      });
      await expect(app.locator(".attempt-lease").first()).toContainText("0s", { timeout: 10_000 });
      await page.unroute("**/api/board");

      // Simultaneous mutations converge cleanly.
      const beforeReady = Number(
        (await app.locator('[data-status="ready"] .status-count-value').innerText()).trim(),
      );
      await Promise.all([
        board.call("create_issue", { type: "task", title: "Concurrent 1", status: "ready" }),
        board.call("create_issue", { type: "task", title: "Concurrent 2", status: "ready" }),
        board.call("create_issue", { type: "task", title: "Concurrent 3", status: "ready" }),
      ]);
      await expect(
        app.locator('[data-status="ready"] .status-count-value'),
      ).toHaveText(String(beforeReady + 3), { timeout: 15_000 });

      expect(errors).toEqual([]);
    } finally {
      await context.close();
    }
  } finally {
    await board.close();
  }

  // >100 truncation check on real 101-issue fixture.
  const truncated = await BoardFixture.create(binary, "101");
  try {
    const api = await rawRequest(truncated.url, "/api/board");
    expect(api.status).toBe(200);
    const payload = JSON.parse(api.body);
    expect(payload.planning_graph.truncated).toBe(true);
    expect(payload.planning_graph.retained_node_count).toBe(100);

    const context = await browser.newContext({ timezoneId: "UTC" });
    try {
      const page = await context.newPage();
      await page.goto(`${truncated.url}/#graph`);
      await expect(page.locator("#board-app .graph-node-row")).toHaveCount(100);
      await expect(page.locator("#board-app .truncation")).toBeVisible();
    } finally {
      await context.close();
    }
  } finally {
    await truncated.close();
  }
});
