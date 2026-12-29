import { test as base, expect, BoardFixture, root } from './fixtures.js';
import { readFile, mkdtemp, rm } from 'node:fs/promises';
import { spawnSync } from 'node:child_process';
import { tmpdir } from 'node:os';
import path from 'node:path';

type Fixture = { html: Record<string, string> };
const test = base.extend<{}, Fixture>({
  html: [async ({ }, use) => {
    const dir = await mkdtemp(path.join(tmpdir(), 'board-bootstrap-'));
    try {
      const result = spawnSync('go', ['test', './internal/adapters/cli', '-run', '^TestBoardBootstrapExport$', '-count=1'], { cwd: root, env: { ...process.env, BOARD_BOOTSTRAP_EXPORT: dir }, encoding: 'utf8', timeout: 120000 });
      if (result.status !== 0) throw new Error(result.stdout + result.stderr);
      const html: Record<string, string> = {}; for (const page of ['board', 'issue', 'search']) html[page] = await readFile(path.join(dir, `${page}.html`), 'utf8');
      await use(html);
    } finally { await rm(dir, { recursive: true, force: true }); }
  }, { scope: 'worker' }],
});
function corrupt(html: string): string { return html.replace(/(<template id="board-bootstrap">)[\s\S]*?(<\/template>)/, '$1{$2'); }
for (const kind of ['board', 'issue', 'search']) {
  test(`${kind} Go shell mounts and transfers the sole landmark`, async ({ page, html }) => {
    await page.setContent(html[kind]!);
    await expect(page.locator('#board-app')).not.toHaveAttribute('hidden', '');
    await expect(page.locator('main[data-board-main]')).toHaveCount(1);
    await expect(page.locator('main[data-board-main]')).toHaveAttribute('id', 'board-app');
    expect(await page.locator('main:not([hidden])').count()).toBe(1);
    await expect(page.locator('footer:visible')).toHaveCount(1);
    expect(await page.evaluate(() => { const ids = Array.from(document.querySelectorAll('[id]'), el => el.id); return ids.length === new Set(ids).size; })).toBe(true);
    if (kind !== 'board') expect(await page.locator('script').count()).toBeGreaterThan(0);
  });
  test(`${kind} malformed seed preserves Go fallback`, async ({ page, html }) => {
    await page.setContent(corrupt(html[kind]!)); await expect(page.locator('main[data-board-main]')).toBeVisible(); await expect(page.locator('#board-app')).toBeHidden(); await expect(page.locator('body > footer')).toBeVisible();
  });
}
test('rejects malformed required fields in actual Go payloads', async ({ page, html }) => {
  await page.setContent(html.board!);
  const result = await page.evaluate((pages) => {
    const api = (window as any).RhizomeBoard;
    const seed = (text: string) => {
      const document = new DOMParser().parseFromString(text, 'text/html');
      return JSON.parse((document.querySelector('#board-bootstrap') as HTMLTemplateElement).content.textContent!);
    };
    const originals = [seed(pages.board!), seed(pages.issue!), seed(pages.search!)];
    const copies = originals.map(value => structuredClone(value));
    originals.forEach(value => api.decodeBootstrap(value));
    const unchanged = JSON.stringify(originals) === JSON.stringify(copies);
    const changes: [number, (value: any) => void][] = [
      [0, value => { value.data.truncation = {}; }],
      [0, value => { delete value.data.planning_graph.summary.node_count; }],
      [0, value => { delete value.data.active_reservations[0].attempt_id; }],
      [0, value => { value.data.active_attempts[0].issue_title = 42; }],
      [0, value => { value.data.blocked_issues[0].is_claimable = 'yes'; }],
      [1, value => { value.data.Graph.nodes[0].ID = ''; }],
      [1, value => { value.data.Reservations[0].DisplayValue = false; }],
      [1, value => { value.data.Gates.requirement_count = null; }],
      [1, value => { value.data.Activity.HasMore = 'yes'; }],
      [2, value => { value.data.results[0].score = 'high'; }],
      [2, value => { value.data.has_more = 1; }],
      [2, value => { value.data.results[0].entity_id = ''; }],
    ];
    return unchanged && changes.every(([index, change]) => {
      const value = structuredClone(originals[index]);
      change(value);
      try { api.decodeBootstrap(value); return false; } catch { return true; }
    });
  }, html);
  expect(result).toBe(true);
});
test('production Vue mount failure preserves Go fallback', async ({ page, html }) => {
  await page.setContent(corrupt(html.board!));
  const result = await page.evaluate((original) => {
    const parsed = new DOMParser().parseFromString(original, 'text/html');
    (document.querySelector('#board-bootstrap') as HTMLTemplateElement).content.textContent =
      (parsed.querySelector('#board-bootstrap') as HTMLTemplateElement).content.textContent;
    const target = document.querySelector('#board-app')!;
    const insert = target.insertBefore;
    target.insertBefore = () => { throw new Error('injected DOM insertion failure'); };
    try { return (window as any).RhizomeBoard.bootstrap(document); }
    finally { target.insertBefore = insert; }
  }, html.board!);
  expect(result).toBe(false);
  await expect(page.locator('main[data-board-main]')).toBeVisible();
  await expect(page.locator('#board-app')).toBeHidden();
});
test('hostile search snippet round trips as inert text', async ({ page, html }) => {
  await page.setContent(html.search!); expect(await page.evaluate(() => (window as any).RhizomeBoard.decodeBootstrap(JSON.parse((document.querySelector('#board-bootstrap') as HTMLTemplateElement).content.textContent!)).data.results[0].snippet)).toBe('inert </template><script>sentinel</script> & text');
  expect(await page.locator('script').evaluateAll(nodes => nodes.some(node => node.textContent === 'sentinel'))).toBe(false);
});
test('disabled JavaScript keeps Go fallback readable', async ({ browser, html }) => {
  const context = await browser.newContext({ javaScriptEnabled: false }); const page = await context.newPage(); for (const value of Object.values(html)) { await page.setContent(value); await expect(page.locator('main[data-board-main]')).toBeVisible(); await expect(page.locator('#board-app')).toBeHidden(); } await context.close();
});
test('shipped binary serves Vue bootstrap shell on all routes', async ({ binary, page }) => {
  const fixture = await BoardFixture.create(binary, 'seeded');
  try {
    for (const route of ['/', '/issues/ISSUE-2', '/search?q=payment']) {
      await page.goto(fixture.url + route);
      await expect(page.locator('#board-bootstrap')).toHaveCount(1);
      await expect(page.locator('main[data-board-main]')).toHaveAttribute('id', 'board-app');
      await expect(page.locator('main[data-board-main]')).toBeVisible();
      await expect(page.locator('main:not([hidden])')).toHaveCount(1);
      await expect(page.locator('footer:visible')).toHaveCount(1);
    }
  } finally {
    await fixture.close();
  }
});

test('decodes additive prompt metadata safely across old, partial, hostile, and unsafe values', async ({ page, html }) => {
  await page.setContent(html.board!);
  const result = await page.evaluate((pages) => {
    const api = (window as any).RhizomeBoard;
    const seed = (text: string) => {
      const doc = new DOMParser().parseFromString(text, 'text/html');
      return JSON.parse((doc.querySelector('#board-bootstrap') as HTMLTemplateElement).content.textContent!);
    };
    const board = seed(pages.board!);
    const issue = seed(pages.issue!);
    const search = seed(pages.search!);
    const okBoard = api.decodeBootstrap(board).data;
    const okIssue = api.decodeBootstrap(issue).data;
    const okSearch = api.decodeBootstrap(search).data;

    // 1. Valid Go-exported fields round trip intact.
    if (okBoard.project_id !== '01ARZ3NDEKTSV4RRFFQ69G5FA0') return 'bad-board-project-id';
    if (okBoard.review_requests[0].target_event_id !== 12) return 'bad-board-event-id';
    if (okBoard.review_requests[0].target_freshness !== 'fresh') return 'bad-board-freshness';
    if (okBoard.review_requests[0].review_claimable !== true) return 'bad-board-claimable';
    if (okIssue.project_id !== '01ARZ3NDEKTSV4RRFFQ69G5FA0') return 'bad-issue-project-id';
    if (okIssue.prompt_context?.review?.target_event_id !== 12) return 'bad-issue-review';
    if (okIssue.prompt_context?.resume_attempt_id !== '01ARZ3NDEKTSV4RRFFQ69G5FA4') return 'bad-resume-id';
    if (okSearch.project_id !== '01ARZ3NDEKTSV4RRFFQ69G5FA0') return 'bad-search-project-id';

    // 2. Old payloads without additive fields still decode safely.
    const oldBoard = structuredClone(board);
    delete oldBoard.data.project_id;
    delete oldBoard.data.review_requests[0].target_event_id;
    delete oldBoard.data.review_requests[0].target_freshness;
    delete oldBoard.data.review_requests[0].review_claimable;
    const decodedOldBoard = api.decodeBootstrap(oldBoard).data;
    if (decodedOldBoard.project_id !== undefined) return 'old-board-project-id';
    if (decodedOldBoard.review_requests[0].target_freshness !== 'unknown') return 'old-board-freshness';
    if (decodedOldBoard.review_requests[0].review_claimable !== false) return 'old-board-claimable';

    const oldIssue = structuredClone(issue);
    delete oldIssue.data.project_id;
    delete oldIssue.data.prompt_context;
    const decodedOldIssue = api.decodeBootstrap(oldIssue).data;
    if (decodedOldIssue.project_id !== undefined || decodedOldIssue.prompt_context !== undefined) return 'old-issue';

    const oldSearch = structuredClone(search);
    delete oldSearch.data.project_id;
    if (api.decodeBootstrap(oldSearch).data.project_id !== undefined) return 'old-search-project-id';

    // 3. Hostile / malformed metadata degrades without throwing.
    const hostileBoard = structuredClone(board);
    hostileBoard.data.project_id = '/tmp/proj';
    hostileBoard.data.review_requests[0].target_freshness = '<img src=x>';
    hostileBoard.data.review_requests[0].review_claimable = 'yes';
    const decodedHostileBoard = api.decodeBootstrap(hostileBoard).data;
    if (decodedHostileBoard.project_id !== undefined) return 'hostile-board-proj';
    if (decodedHostileBoard.review_requests[0].target_freshness !== 'unknown') return 'hostile-board-fresh';
    if (decodedHostileBoard.review_requests[0].review_claimable !== false) return 'hostile-board-claim';

    const hostileIssue = structuredClone(issue);
    hostileIssue.data.project_id = '<script>x</script>';
    hostileIssue.data.prompt_context.review.issue_id = '01ARZ3NDEKTSV4RRFFQ69G5FA9';
    hostileIssue.data.prompt_context.resume_attempt_id = 'not-a-ulid';
    const decodedHostileIssue = api.decodeBootstrap(hostileIssue).data;
    if (decodedHostileIssue.project_id !== undefined) return 'hostile-issue-proj';
    if (decodedHostileIssue.prompt_context?.review !== null) return 'hostile-issue-mismatch';
    if (decodedHostileIssue.prompt_context?.resume_attempt_id !== null) return 'hostile-issue-resume';

    const hostileSearch = structuredClone(search);
    hostileSearch.data.project_id = '<script>x</script>';
    if (api.decodeBootstrap(hostileSearch).data.project_id !== undefined) return 'hostile-search-proj';

    // 4. Malformed prompt_context object degrades safely.
    const badPC = structuredClone(issue);
    badPC.data.prompt_context = 'bad';
    if (api.decodeBootstrap(badPC).data.prompt_context !== undefined) return 'bad-pc-string';

    // 5. Partial eligibility disables work and preserves is_blocked=true.
    const partialPC = structuredClone(issue);
    partialPC.data.prompt_context.is_blocked = true;
    partialPC.data.prompt_context.is_claimable = 'maybe';
    const decodedPartial = api.decodeBootstrap(partialPC).data;
    if (decodedPartial.prompt_context?.is_blocked !== true || decodedPartial.prompt_context?.is_claimable !== false || decodedPartial.prompt_context?.resume_attempt_id !== null) {
      return 'partial-pc';
    }

    // 6. Unsafe numeric values disable prompt actions.
    for (const unsafe of [0, -1, 1.5, 9007199254740992]) {
      const b = structuredClone(board);
      b.data.review_requests[0].target_event_id = unsafe;
      const db = api.decodeBootstrap(b).data;
      if (db.review_requests[0].review_claimable !== false || db.review_requests[0].target_event_id !== undefined) return `unsafe-board-ev-${unsafe}`;

      const bv = structuredClone(board);
      bv.data.review_requests[0].target_issue_version = unsafe;
      if (api.decodeBootstrap(bv).data.review_requests[0].review_claimable !== false) return `unsafe-board-ver-${unsafe}`;

      const i1 = structuredClone(issue);
      i1.data.prompt_context.review.target_event_id = unsafe;
      if (api.decodeBootstrap(i1).data.prompt_context?.review !== null) return `unsafe-issue-ev-${unsafe}`;

      const i2 = structuredClone(issue);
      i2.data.prompt_context.review.target_issue_version = unsafe;
      if (api.decodeBootstrap(i2).data.prompt_context?.review !== null) return `unsafe-issue-ver-${unsafe}`;
    }

    return 'ok';
  }, html);
  expect(result).toBe('ok');
});

test('shipped routes make no extra page requests for prompt metadata', async ({ binary, page }) => {
  const fixture = await BoardFixture.create(binary, 'seeded');
  try {
    for (const route of ['/', '/issues/ISSUE-2']) {
      const requests: string[] = [];
      const listener = (req: { url: () => string }) => {
        const u = new URL(req.url());
        requests.push(u.pathname);
      };
      page.on('request', listener);
      await page.goto(fixture.url + route);
      await expect(page.locator('main[data-board-main]')).toBeVisible();
      page.off('request', listener);
      const apiPath = route === '/' ? '/api/board' : '/api/issues/ISSUE-2';
      const allowed = new Set([route, apiPath, '/api/events', '/api/changes', '/favicon.ico']);
      expect(requests.filter(p => !allowed.has(p))).toEqual([]);
      expect(requests.filter(p => p === apiPath).length).toBeLessThanOrEqual(1);
    }
  } finally {
    await fixture.close();
  }
});
