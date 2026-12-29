import { BoardFixture, expect, test } from "./fixtures.js";

function unescapeHtmlEntities(input: string): string {
  return input
    .replaceAll("&quot;", '"')
    .replaceAll("&#34;", '"')
    .replaceAll("&#39;", "'")
    .replaceAll("&lt;", "<")
    .replaceAll("&gt;", ">")
    .replaceAll("&amp;", "&");
}

function escapeJsonForTemplate(json: string): string {
  return json
    .replaceAll("&", "\\u0026")
    .replaceAll("<", "\\u003c")
    .replaceAll(">", "\\u003e");
}

test("links 1/2 unmet gate to matching requirement via keyboard, shows authoritative next action, and falls back when resolved", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "seeded");
  const app = page.locator("#board-app");
  try {
    const policy = await fixture.call("manage_workflow_policy", {
      action: "create",
      selector: { issue_types: ["task"] },
      requirements: [
        {
          key: "acceptance_present",
          kind: "issue_field_nonblank",
          field: "acceptance_criteria",
        },
        {
          key: "unit_tests",
          kind: "attempt_evidence",
          evidence_key: "unit_tests",
        },
      ],
    });
    expect(policy.id).toBeTruthy();

    await fixture.call("update_issue", {
      issue_id: "ISSUE-5",
      expected_version: 1,
      changes: { acceptance_criteria: "Document webhook verification steps." },
    });
    const claimed = await fixture.call("claim_issue", {
      issue_id: "ISSUE-5",
      lease_seconds: 900,
    });

    await page.goto(fixture.url);
    await expect(app.locator(".connection")).toHaveText("Live");

    // ISSUE-6 is a bug -> no policy applies, no gate link rendered.
    const issue6Row = app
      .locator(".attempt-row")
      .filter({ has: page.locator('a[href="/issues/ISSUE-6"]') });
    await expect(issue6Row.locator(".attempt-gates")).toHaveAttribute(
      "data-gate-state",
      "none",
    );
    await expect(issue6Row.locator(".attempt-gates")).toContainText("None apply");
    await expect(issue6Row.locator(".gate-link")).toHaveCount(0);

    // ISSUE-5 is a task -> 1/2 satisfied, links directly to unit_tests.
    const issue5Row = app
      .locator(".attempt-row")
      .filter({ has: page.locator('a[href="/issues/ISSUE-5"]') });
    await expect(issue5Row.locator(".attempt-gates")).toHaveAttribute(
      "data-gate-state",
      "unmet",
    );
    const gateLink = issue5Row.locator(".gate-link");
    await expect(gateLink).toContainText("1/2");
    const href = await gateLink.getAttribute("href");
    expect(href).toMatch(/^\/issues\/ISSUE-5#gate\?/);

    // Keyboard navigation preserves origin and focuses the exact requirement row.
    await gateLink.focus();
    await expect(gateLink).toBeFocused();
    await page.keyboard.press("Enter");

    await expect(page).toHaveURL(new RegExp(`/issues/ISSUE-5#gate\\?`));
    expect(new URL(page.url()).origin).toBe(new URL(fixture.url).origin);

    const targetedRow = app.locator(
      `[data-gate-policy-id="${policy.id}"][data-gate-key="unit_tests"][data-gate-targeted="true"]`,
    );
    await expect(targetedRow).toBeVisible();
    await expect(targetedRow).toBeFocused();
    await expect(targetedRow.locator(".gate-reason")).not.toBeEmpty();
    await expect(targetedRow.locator(".gate-next")).toContainText("Next action:");
    await expect(targetedRow.locator(".gate-next")).not.toContainText(
      "No next action specified.",
    );

    // Satisfy the remaining gate live -> issue moves to All 2/2 and focus falls back to gates section.
    await fixture.call("submit_gate_evidence", {
      attempt_id: claimed.attempt.id,
      lease_token: claimed.lease_token,
      key: "unit_tests",
      result: "satisfied",
      summary: "Unit tests passed.",
    });

    await expect(app.locator(".gate-summary")).toContainText(
      "All 2/2 requirements satisfied.",
      { timeout: 10_000 },
    );
    await expect(app.locator(".gate-fallback")).toBeVisible();
    await expect(app.locator('[data-gate-section="true"]')).toBeFocused();

    // Overview now displays 2/2 without a gate link.
    await page.goto(fixture.url);
    await expect(app.locator(".connection")).toHaveText("Live");
    const updatedIssue5Row = app
      .locator(".attempt-row")
      .filter({ has: page.locator('a[href="/issues/ISSUE-5"]') });
    await expect(updatedIssue5Row.locator(".attempt-gates")).toHaveAttribute(
      "data-gate-state",
      "complete",
    );
    await expect(updatedIssue5Row.locator(".attempt-gates")).toContainText("2/2");
    await expect(updatedIssue5Row.locator(".gate-link")).toHaveCount(0);
  } finally {
    await fixture.close();
  }
});

test("distinguishes repeated requirement names across policies and falls back when target resolves before navigation", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "seeded");
  const app = page.locator("#board-app");
  try {
    const policyA = await fixture.call("manage_workflow_policy", {
      action: "create",
      selector: { issue_types: ["task"] },
      requirements: [
        {
          key: "shared_gate",
          kind: "attempt_evidence",
          evidence_key: "evidence_a",
        },
      ],
    });
    const policyB = await fixture.call("manage_workflow_policy", {
      action: "create",
      selector: { issue_types: ["task"] },
      requirements: [
        {
          key: "shared_gate",
          kind: "review_approval",
          purpose: "security",
        },
      ],
    });
    expect(policyA.id).not.toBe(policyB.id);

    const claimed = await fixture.call("claim_issue", {
      issue_id: "ISSUE-5",
      lease_seconds: 900,
    });

    await page.goto(fixture.url);
    await expect(app.locator(".connection")).toHaveText("Live");

    const issue5Row = app
      .locator(".attempt-row")
      .filter({ has: page.locator('a[href="/issues/ISSUE-5"]') });
    await issue5Row.getByRole("button", { name: "Expand ISSUE-5" }).click();

    const unmetLinks = issue5Row.locator(".unmet-link");
    await expect(unmetLinks).toHaveCount(2);
    const hrefA = await unmetLinks
      .nth(0)
      .getAttribute("href");
    const hrefB = await unmetLinks
      .nth(1)
      .getAttribute("href");
    expect(hrefA).toBeTruthy();
    expect(hrefB).toBeTruthy();
    expect(hrefA).not.toBe(hrefB);

    const linkForA = hrefA!.includes(encodeURIComponent(policyA.id))
      ? unmetLinks.nth(0)
      : unmetLinks.nth(1);
    const linkForB = hrefB!.includes(encodeURIComponent(policyB.id))
      ? unmetLinks.nth(1)
      : unmetLinks.nth(0);
    const savedHrefA = (await linkForA.getAttribute("href"))!;

    // Navigating to Policy B targets ONLY Policy B's shared_gate row.
    await linkForB.click();
    const rowB = app.locator(
      `[data-gate-policy-id="${policyB.id}"][data-gate-key="shared_gate"]`,
    );
    const rowA = app.locator(
      `[data-gate-policy-id="${policyA.id}"][data-gate-key="shared_gate"]`,
    );
    await expect(rowB).toHaveAttribute("data-gate-targeted", "true");
    await expect(rowB).toBeFocused();
    await expect(rowA).not.toHaveAttribute("data-gate-targeted", "true");

    // Resolve Policy A's shared_gate before following its saved link.
    await fixture.call("submit_gate_evidence", {
      attempt_id: claimed.attempt.id,
      lease_token: claimed.lease_token,
      key: "evidence_a",
      result: "satisfied",
      summary: "Evidence A satisfied.",
    });

    await page.goto(`${fixture.url}${savedHrefA}`);
    // Policy B's identically named requirement must NOT be falsely targeted.
    await expect(
      app.locator(
        `[data-gate-policy-id="${policyB.id}"][data-gate-key="shared_gate"]`,
      ),
    ).not.toHaveAttribute("data-gate-targeted", "true");
    await expect(app.locator(".gate-fallback")).toHaveAttribute("role", "status");
    await expect(app.locator(".gate-fallback")).toContainText(
      "no longer listed as unmet",
    );
    await expect(app.locator('[data-gate-section="true"]')).toBeFocused();
  } finally {
    await fixture.close();
  }
});

test("encodes special-character gate IDs safely, never guesses missing next action, and fits responsive themes", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "seeded");
  const app = page.locator("#board-app");
  const pageErrors: string[] = [];
  page.on("pageerror", (error) =>
    pageErrors.push(error.message || String(error)),
  );

  const specialPolicy = "pol/1?a=b&c#d";
  const specialKey = "check:v2/run 1";
  const syntheticGates = {
    enforcement_point: "complete_work_to_done",
    snapshot_fingerprint: null,
    requirement_count: 2,
    satisfied_count: 1,
    unmet: [
      {
        policy_id: specialPolicy,
        requirement_key: specialKey,
        reason: "Waiting for custom policy verification.",
      },
    ],
    next_actions: [] as string[],
  };

  try {
    await page.route("**/api/board", async (route) => {
      if (route.request().resourceType() !== "fetch") {
        await route.continue();
        return;
      }
      const resp = await route.fetch();
      if (resp.status() !== 200) {
        await route.fulfill({ response: resp });
        return;
      }
      const body = await resp.json();
      const issue2 = body.active_attempts.find(
        (a: any) => a.issue_display_id === "ISSUE-2",
      );
      body.attempt_gates = body.attempt_gates.map((g: any) =>
        g.attempt_id === issue2?.attempt_id
          ? {
              ...g,
              requirement_count: 2,
              satisfied_count: 1,
              unmet: syntheticGates.unmet,
            }
          : g,
      );
      await route.fulfill({
        status: 200,
        contentType: "application/json; charset=utf-8",
        headers: {
          ETag: '"synthetic-special-gates"',
          "cache-control": "no-store",
        },
        body: JSON.stringify(body),
      });
    });

    await page.route("**/issues/ISSUE-2", async (route) => {
      if (route.request().resourceType() !== "document") {
        await route.continue();
        return;
      }
      const resp = await route.fetch();
      const html = await resp.text();
      const rewritten = html.replace(
        /(<template id="board-bootstrap">)([\s\S]*?)(<\/template>)/,
        (_match, open: string, rawJson: string, close: string) => {
          const parsed = JSON.parse(unescapeHtmlEntities(rawJson));
          parsed.data.Gates = syntheticGates;
          parsed.etag = '"synthetic-special-issue-gates"';
          return `${open}${escapeJsonForTemplate(JSON.stringify(parsed))}${close}`;
        },
      );
      await route.fulfill({
        status: 200,
        contentType: "text/html; charset=utf-8",
        body: rewritten,
      });
    });

    await page.route("**/api/issues/ISSUE-2", async (route) => {
      if (route.request().resourceType() !== "fetch") {
        await route.continue();
        return;
      }
      await route.fulfill({
        status: 304,
        headers: { ETag: '"synthetic-special-issue-gates"' },
      });
    });

    await page.goto(fixture.url);
    await expect(app.locator(".connection")).toHaveText("Live");

    await fixture.call("update_issue", {
      issue_id: "ISSUE-4",
      expected_version: 1,
      changes: { title: "Trigger special gate IDs snapshot" },
    });

    const issue2Row = app
      .locator(".attempt-row")
      .filter({ has: page.locator('a[href="/issues/ISSUE-2"]') });
    const gateLink = issue2Row.locator(".gate-link");
    await expect(gateLink).toContainText("1/2");
    const expectedHash = `#gate?${new URLSearchParams({
      policy: specialPolicy,
      key: specialKey,
    }).toString()}`;
    await expect(gateLink).toHaveAttribute(
      "href",
      `/issues/ISSUE-2${expectedHash}`,
    );

    await gateLink.click();
    await expect(page).toHaveURL(`${fixture.url}/issues/ISSUE-2${expectedHash}`);
    expect(new URL(page.url()).origin).toBe(new URL(fixture.url).origin);

    const targetRow = app.locator('[data-gate-targeted="true"]');
    await expect(targetRow).toBeVisible();
    await expect(targetRow).toHaveAttribute("data-gate-policy-id", specialPolicy);
    await expect(targetRow).toHaveAttribute("data-gate-key", specialKey);
    await expect(targetRow).toBeFocused();
    await expect(targetRow.locator(".gate-next")).toContainText(
      "No next action specified.",
    );

    // No horizontal overflow at 390px and 1440px in both Light and Dark themes.
    for (const width of [390, 1440]) {
      await page.setViewportSize({ width, height: 900 });
      for (const theme of ["Light", "Dark"] as const) {
        await page.getByLabel(theme).check();
        const overflow = await page.evaluate(
          () => document.documentElement.scrollWidth - window.innerWidth,
        );
        expect(overflow, `overflow at ${width}px (${theme})`).toBeLessThanOrEqual(0);
      }
    }
    expect(pageErrors).toEqual([]);
  } finally {
    await fixture.close();
  }
});
