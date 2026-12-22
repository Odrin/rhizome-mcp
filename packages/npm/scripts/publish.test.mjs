import test from 'node:test';
import assert from 'node:assert/strict';
import {
  mkdtempSync,
  mkdirSync,
  writeFileSync,
  rmSync,
  cpSync,
  readFileSync,
  existsSync,
  chmodSync,
  readdirSync,
} from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { spawnSync } from 'node:child_process';
import {
  NPM_VIEW_TIMEOUT_MS,
  DEFAULT_VISIBILITY_ATTEMPTS,
  DEFAULT_VISIBILITY_DELAY_MS,
  runCapture,
  isAlreadyStagedPublishOutput,
  publishPackage,
  waitForPublishedVersion,
  publishRelease,
} from './publish.mjs';

const notFound = { ok: false, stdout: JSON.stringify({ error: { code: 'E404', summary: 'Not Found' } }), stderr: '' };
const failureCases = [
  ['E401', { ok: false, stdout: JSON.stringify({ error: { code: 'E401' } }), stderr: 'authentication failed' }],
  ['E503', { ok: false, stdout: JSON.stringify({ error: { code: 'E503' } }), stderr: 'service unavailable' }],
  ['network failure', { ok: false, stdout: '', stderr: 'ECONNRESET' }],
  ['ambiguous E404 text', { ok: false, stdout: '', stderr: 'proxy returned E404' }],
  ['malformed JSON', { ok: true, stdout: '{broken', stderr: '' }],
  ['empty response', { ok: true, stdout: '', stderr: '' }],
  ['error object on success', { ok: true, stdout: JSON.stringify({ error: { code: 'E404' } }), stderr: '' }],
  ['non-string version', { ok: true, stdout: '[42]', stderr: '' }],
  ['invalid version string', { ok: true, stdout: '["not-a-version"]', stderr: '' }],
];

function fixture(testContext, versionsResponse, versionResponse = notFound) {
  const root = mkdtempSync(path.join(tmpdir(), 'rhizome-publish-test-'));
  const packageDir = path.join(root, 'rhizome-mcp');
  mkdirSync(packageDir);
  writeFileSync(path.join(packageDir, 'package.json'), JSON.stringify({ name: 'rhizome-mcp' }));
  testContext.after(() => rmSync(root, { recursive: true, force: true }));
  const writes = [];
  const reads = [];
  return {
    root,
    writes,
    reads,
    commands: {
      env: {},
      capture(command, args) {
        assert.equal(command, 'npm');
        assert.equal(args[0], 'view');
        assert.equal(args.at(-1), '--json');
        reads.push(args);
        if (args[2] === 'version') return versionResponse;
        assert.deepEqual(args, ['view', 'rhizome-mcp', 'versions', '--json']);
        return versionsResponse;
      },
      publish(command, args, cwd) {
        assert.equal(command, 'npm');
        assert.equal(cwd, packageDir);
        writes.push(args);
        return true;
      },
    },
  };
}

for (const [name, response] of failureCases) {
  test(`version-list ${name} aborts without registry writes`, (testContext) => {
    const state = fixture(testContext, response);
    assert.throws(() => publishPackage(state.root, 'rhizome-mcp', '1.2.3-beta.1', true, {}, state.commands));
    assert.deepEqual(state.writes, []);
  });
}

for (const [name, response] of failureCases) {
  for (const isBeta of [false, true]) {
    test(`idempotency ${name} aborts ${isBeta ? 'beta' : 'stable'} without registry writes`, (testContext) => {
      const state = fixture(testContext, notFound, response);
      assert.throws(() => publishPackage(state.root, 'rhizome-mcp', '1.2.3', isBeta, { noLatestFollow: true }, state.commands));
      assert.deepEqual(state.writes, []);
    });
  }
}

for (const [name, response, expectedTag] of [
  ['package E404', notFound, 'latest'],
  ['empty version list', { ok: true, stdout: '[]' }, 'latest'],
  ['bootstrap and beta versions', { ok: true, stdout: '["0.0.1", "1.2.3-beta.1"]' }, 'latest'],
  ['single beta version', { ok: true, stdout: '"1.2.3-beta.1"' }, 'latest'],
  ['real stable version list', { ok: true, stdout: '["0.0.1", "1.0.0", "1.2.3-beta.1"]' }, 'beta'],
  ['single stable version', { ok: true, stdout: '"1.0.0"' }, 'beta'],
]) {
  test(`${name} retains intended beta dist-tag`, (testContext) => {
    const state = fixture(testContext, response);
    publishPackage(state.root, 'rhizome-mcp', '1.2.3-beta.2', true, {}, state.commands);
    assert.deepEqual(state.writes, [['publish', '--tag', expectedTag]]);
  });
}

test('stable first publication uses latest without a version-list lookup', (testContext) => {
  const state = fixture(testContext, notFound);
  publishPackage(state.root, 'rhizome-mcp', '1.2.3', false, {}, state.commands);
  assert.deepEqual(state.writes, [['publish', '--tag', 'latest']]);
  assert.equal(state.reads.length, 1);
});

test('forced beta publication does not follow latest', (testContext) => {
  const state = fixture(testContext, notFound);
  publishPackage(state.root, 'rhizome-mcp', '1.2.3-beta.1', true, { noLatestFollow: true, dryRun: true }, state.commands);
  assert.deepEqual(state.writes, [['publish', '--tag', 'beta', '--dry-run']]);
  assert.equal(state.reads.length, 1);
});

test('already published version skips publication and tag selection', (testContext) => {
  const state = fixture(testContext, notFound, { ok: true, stdout: '"1.2.3-beta.1"' });
  publishPackage(state.root, 'rhizome-mcp', '1.2.3-beta.1', true, {}, state.commands);
  assert.deepEqual(state.writes, []);
  assert.equal(state.reads.length, 1);
});

test('provenance is requested only when both OIDC variables are present', (testContext) => {
  const state = fixture(testContext, notFound);
  state.commands.env = {
    ACTIONS_ID_TOKEN_REQUEST_URL: 'https://oidc.example/token',
    ACTIONS_ID_TOKEN_REQUEST_TOKEN: 'not-a-secret-value',
  };
  publishPackage(state.root, 'rhizome-mcp', '1.2.3', false, {}, state.commands);
  assert.deepEqual(state.writes, [['publish', '--provenance', '--tag', 'latest']]);

  const partial = fixture(testContext, notFound);
  partial.commands.env = { ACTIONS_ID_TOKEN_REQUEST_URL: 'https://oidc.example/token' };
  publishPackage(partial.root, 'rhizome-mcp', '1.2.3', false, {}, partial.commands);
  assert.deepEqual(partial.writes, [['publish', '--tag', 'latest']]);
});

test('platform visibility waits for exact version and retries only genuine E404', (testContext) => {
  let attempts = 0;
  let delays = 0;
  waitForPublishedVersion('@rhizome-mcp/linux-x64', '1.2.3', {
    capture(command, args) {
      assert.equal(command, 'npm');
      assert.deepEqual(args, ['view', '@rhizome-mcp/linux-x64@1.2.3', 'version', '--json']);
      attempts++;
      return attempts < 3
        ? notFound
        : { ok: true, stdout: '"1.2.3"', stderr: '' };
    },
    delay(ms) {
      assert.equal(ms, DEFAULT_VISIBILITY_DELAY_MS);
      delays++;
    },
  });
  assert.equal(attempts, 3);
  assert.equal(delays, 2);
});

test('platform visibility propagation and exhaustion fail closed', (testContext) => {
  assert.throws(() => waitForPublishedVersion('@rhizome-mcp/linux-x64', '1.2.3', {
    capture() {
      return { ok: false, stdout: JSON.stringify({ error: { code: 'E401' } }), stderr: 'auth failed' };
    },
    delay() {},
  }), /E401|failed/);

  let attempts = 0;
  assert.throws(() => waitForPublishedVersion('@rhizome-mcp/linux-x64', '1.2.3', {
    capture() {
      attempts++;
      return notFound;
    },
    delay() {},
  }), new RegExp(`after ${DEFAULT_VISIBILITY_ATTEMPTS} attempts`));
  assert.equal(attempts, DEFAULT_VISIBILITY_ATTEMPTS);
});

test('npm stderr is never copied into registry errors', (testContext) => {
  const secret = 'SENTINEL_CREDENTIAL_TOKEN_9384';
  assert.throws(
    () => waitForPublishedVersion('@rhizome-mcp/linux-x64', '1.2.3', {
      capture() {
        return { ok: false, stdout: '', stderr: `https://registry.example/?token=${secret}` };
      },
      delay() {},
    }),
    (error) => {
      assert.match(error.message, /registry or network command error/);
      assert.doesNotMatch(error.message, new RegExp(secret));
      return true;
    },
  );
});

test('npm JSON error code is allowlisted and sentinel code is hidden', (testContext) => {
  const secret = 'SENTINEL_JSON_ERROR_TOKEN_7421';
  assert.throws(
    () => waitForPublishedVersion('@rhizome-mcp/linux-x64', '1.2.3', {
      capture() {
        return {
          ok: false,
          stdout: JSON.stringify({ error: { code: secret } }),
          stderr: '',
        };
      },
      delay() {},
    }),
    (error) => {
      assert.match(error.message, /registry\/network error/);
      assert.doesNotMatch(error.message, new RegExp(secret));
      return true;
    },
  );

  assert.throws(
    () => waitForPublishedVersion('@rhizome-mcp/linux-x64', '1.2.3', {
      capture() {
        return {
          ok: false,
          stdout: JSON.stringify({ error: { code: 'E401' } }),
          stderr: '',
        };
      },
      delay() {},
    }),
    /E401/,
  );
});

test('npm view timeout uses the production 30 second threshold and killSignal SIGKILL', (testContext) => {
  assert.equal(NPM_VIEW_TIMEOUT_MS, 30_000);

  const fake = makeFakeNpm(testContext);
  const oldPath = process.env.PATH;
  const oldFakeLog = process.env.FAKE_NPM_LOG;
  process.env.PATH = `${fake.root}:${oldPath || ''}`;
  process.env.FAKE_NPM_LOG = fake.logPath;
  process.env.FAKE_STALL_VIEW = '1';
  testContext.after(() => {
    process.env.PATH = oldPath;
    if (oldFakeLog === undefined) delete process.env.FAKE_NPM_LOG;
    else process.env.FAKE_NPM_LOG = oldFakeLog;
    delete process.env.FAKE_STALL_VIEW;
  });

  const direct = spawnSync(fake.npmPath, ['view', 'rhizome-mcp', 'version', '--json'], {
    cwd: fake.root,
    encoding: 'utf8',
    timeout: 500,
    killSignal: 'SIGKILL',
  });
  assert.equal(direct.error?.code, 'ETIMEDOUT', JSON.stringify(direct));

  const started = Date.now();
  assert.throws(
    () => runCapture('npm', ['view', 'rhizome-mcp', 'version', '--json'], fake.root, 500),
    (error) => {
      assert.match(error.message, /timed out after 500 ms/);
      assert.doesNotMatch(error.message, /E404/);
      return true;
    },
  );
  const elapsed = Date.now() - started;
  assert.ok(elapsed < 5_000, `stalled npm view took ${elapsed} ms`);
  assert.equal(readFileSync(fake.logPath, 'utf8').includes('"args":["view"'), true);
});

test('npm view spawn errors are explicit and do not expose output', (testContext) => {
  const root = mkdtempSync(path.join(tmpdir(), 'rhizome-missing-npm-'));
  testContext.after(() => rmSync(root, { recursive: true, force: true }));
  assert.throws(
    () => runCapture(path.join(root, 'missing-npm'), ['view', 'rhizome-mcp', 'version', '--json'], root, 500),
    /failed to start/,
  );
});

test('timed out idempotency lookup stops immediately without publication', (testContext) => {
  const state = fixture(testContext, notFound);
  let captureCalls = 0;
  state.commands.capture = () => {
    captureCalls++;
    throw new Error('npm view timed out after 250 ms');
  };
  assert.throws(
    () => publishPackage(state.root, 'rhizome-mcp', '1.2.3', false, {}, state.commands),
    /timed out/,
  );
  assert.equal(captureCalls, 1);
  assert.deepEqual(state.writes, []);
});

test('timed out visibility lookup stops immediately without retry', (testContext) => {
  let captureCalls = 0;
  let delays = 0;
  assert.throws(
    () => waitForPublishedVersion('@rhizome-mcp/linux-x64', '1.2.3', {
      capture() {
        captureCalls++;
        throw new Error('npm view timed out after 250 ms');
      },
      delay() {
        delays++;
      },
    }),
    /timed out/,
  );
  assert.equal(captureCalls, 1);
  assert.equal(delays, 0);
});

test('publishRelease dependency injection stops before main on platform lookup failure', (testContext) => {
  const root = mkdtempSync(path.join(tmpdir(), 'rhizome-publish-order-test-'));
  testContext.after(() => rmSync(root, { recursive: true, force: true }));
  const names = [
    '@rhizome-mcp/darwin-x64',
    '@rhizome-mcp/darwin-arm64',
    '@rhizome-mcp/linux-x64',
    '@rhizome-mcp/linux-arm64',
    '@rhizome-mcp/win32-x64',
    '@rhizome-mcp/win32-arm64',
  ];
  const dirs = ['darwin-x64', 'darwin-arm64', 'linux-x64', 'linux-arm64', 'win32-x64', 'win32-arm64'];
  dirs.forEach((dir, index) => {
    mkdirSync(path.join(root, dir), { recursive: true });
    writeFileSync(path.join(root, dir, 'package.json'), JSON.stringify({ name: names[index] }));
  });
  mkdirSync(path.join(root, 'rhizome-mcp'));
  writeFileSync(path.join(root, 'rhizome-mcp', 'package.json'), JSON.stringify({
    name: 'rhizome-mcp',
    optionalDependencies: {},
  }));

  const publishes = [];
  let visibilityCalls = 0;
  assert.throws(
    () => publishRelease(root, '1.2.3', false, {}, {
      capture() {
        return notFound;
      },
      publish(command, args, cwd) {
        publishes.push({ command, args, cwd });
        return true;
      },
      visibilityWait(name, version) {
        visibilityCalls++;
        assert.equal(name, '@rhizome-mcp/darwin-x64');
        assert.equal(version, '1.2.3');
        throw new Error('platform unavailable');
      },
      env: {},
    }),
    /platform unavailable/,
  );
  assert.equal(publishes.filter((entry) => entry.cwd.endsWith('/rhizome-mcp')).length, 0);
  assert.equal(visibilityCalls, 1);
});

function snapshotTree(root) {
  const snapshot = {};
  function walk(current, relative = '') {
    for (const entry of readdirSync(current, { withFileTypes: true })) {
      const nextRelative = path.join(relative, entry.name);
      const next = path.join(current, entry.name);
      if (entry.isDirectory()) {
        walk(next, nextRelative);
      } else {
        snapshot[nextRelative] = readFileSync(next).toString('base64');
      }
    }
  }
  walk(root);
  return snapshot;
}

const PUBLISH_SCRIPT = path.resolve(import.meta.dirname, 'publish.mjs');
const SOURCE_NPM_ROOT = path.resolve(import.meta.dirname, '..');
const PLATFORM_DIRS = [
  'darwin-x64',
  'darwin-arm64',
  'linux-x64',
  'linux-arm64',
  'win32-x64',
  'win32-arm64',
];

function makeNpmFixture(testContext) {
  const root = mkdtempSync(path.join(tmpdir(), 'rhizome-publish-cli-'));
  for (const dir of [...PLATFORM_DIRS, 'rhizome-mcp']) {
    cpSync(path.join(SOURCE_NPM_ROOT, dir), path.join(root, dir), { recursive: true });
  }
  testContext.after(() => rmSync(root, { recursive: true, force: true }));
  return root;
}

function makeFakeNpm(testContext) {
  const root = mkdtempSync(path.join(tmpdir(), 'rhizome-fake-npm-'));
  const logPath = path.join(root, 'npm.log');
  const npmPath = path.join(root, 'npm');
  writeFileSync(npmPath, `#!/usr/bin/env node
'use strict';
const fs = require('node:fs');
const path = require('node:path');
const args = process.argv.slice(2);
const logPath = process.env.FAKE_NPM_LOG;
fs.appendFileSync(logPath, JSON.stringify({ args, cwd: process.cwd() }) + '\\n');

if (args[0] === 'view') {
  const nameRef = args[1];
  const field = args[2];
  if (process.env.FAKE_STALL_VIEW === '1') {
    process.stdout.write(JSON.stringify({ error: { code: 'E404' } }));
    process.stderr.write('SENTINEL_STALL_OUTPUT');
    process.on('SIGTERM', () => {});
    setInterval(() => {}, 1000);
  } else {
    if (process.env.FAKE_LOOKUP_FAIL_PKG && nameRef.startsWith(process.env.FAKE_LOOKUP_FAIL_PKG + '@')) {
      process.stdout.write(JSON.stringify({ error: { code: 'E401' } }));
      process.exit(0);
    }
    if (field === 'versions') {
      process.stdout.write(JSON.stringify(['0.0.1']));
      process.exit(0);
    }
    if (process.env.FAKE_STAGED_VISIBLE_PKG && nameRef.includes('@')) {
      if (nameRef.startsWith(process.env.FAKE_STAGED_VISIBLE_PKG + '@')) {
        const stagedPath = process.env.FAKE_STAGED_VISIBLE_COUNT;
        let count = 0;
        try { count = Number(fs.readFileSync(stagedPath, 'utf8')); } catch {}
        count++;
        fs.writeFileSync(stagedPath, String(count));
        if (count >= 3) {
          process.stdout.write('"1.2.3"');
          process.exit(0);
        }
        process.stdout.write(JSON.stringify({ error: { code: 'E404' } }));
        process.exit(1);
      }
      const publishedPath = process.env.FAKE_PUBLISHED_PKGS;
      if (publishedPath && fs.existsSync(publishedPath)) {
        const pkgName = nameRef.slice(0, nameRef.lastIndexOf('@'));
        const list = fs.readFileSync(publishedPath, 'utf8').split('\\n');
        if (list.includes(pkgName)) {
          process.stdout.write('"1.2.3"');
          process.exit(0);
        }
      }
    }
    if (process.env.FAKE_VISIBILITY_UNAVAILABLE === '1' && nameRef.includes('@')) {
      const exactPath = process.env.FAKE_VISIBILITY_COUNT;
      let count = 0;
      try { count = Number(fs.readFileSync(exactPath, 'utf8')); } catch {}
      count++;
      fs.writeFileSync(exactPath, String(count));
      if (count > 1) {
        process.stdout.write(JSON.stringify({ error: { code: 'E404' } }));
        process.exit(1);
      }
    }
    process.stdout.write(JSON.stringify({ error: { code: 'E404' } }));
    if (!process.env.FAKE_STALL_VIEW) {
      process.exit(1);
    }
  }
}

if (args[0] !== 'view') {
if (args[0] === 'publish') {
  const pkgDir = path.basename(process.cwd());
  if (process.env.FAKE_FAIL_PUBLISH_PKG === pkgDir) {
    process.stderr.write('fake publish failure');
    process.exit(23);
  }
  if (process.env.FAKE_STAGED_PUBLISH_PKG === pkgDir) {
    process.stderr.write('npm error code E409\\nnpm error 409 Conflict - PUT https://registry.npmjs.org/@rhizome-mcp%2f' + pkgDir + ' - Cannot publish over previously staged version "1.2.3".\\n');
    process.exit(1);
  }
  if (process.env.FAKE_DRY_RUN_MUST_BE_PACK_ONLY === '1' && !args.includes('--dry-run')) {
    process.stderr.write('unexpected real publish');
    process.exit(24);
  }
  if (args.includes('--dry-run')) {
    const manifestPath = path.join(process.cwd(), 'package.json');
    const manifest = JSON.parse(fs.readFileSync(manifestPath, 'utf8'));
    if (manifest.version !== '1.2.3') process.exit(25);
    if (pkgDir !== 'rhizome-mcp') {
      const binName = pkgDir.startsWith('win32-') ? 'rhizome-mcp.exe' : 'rhizome-mcp';
      if (!fs.existsSync(path.join(process.cwd(), 'bin', binName))) process.exit(26);
    }
  }
  if (process.env.FAKE_PUBLISHED_PKGS) {
    const pkgName = JSON.parse(fs.readFileSync(path.join(process.cwd(), 'package.json'), 'utf8')).name;
    fs.appendFileSync(process.env.FAKE_PUBLISHED_PKGS, pkgName + '\\n');
  }
  process.exit(0);
}

process.stderr.write('unexpected fake npm invocation');
process.exit(27);
}
`);
  chmodSync(npmPath, 0o755);
  testContext.after(() => rmSync(root, { recursive: true, force: true }));
  return { root, npmPath, logPath };
}

function makeBinaries(testContext) {
  const root = mkdtempSync(path.join(tmpdir(), 'rhizome-publish-binaries-'));
  const files = [
    ['darwin', 'amd64', 'rhizome-mcp_darwin_amd64'],
    ['darwin', 'arm64', 'rhizome-mcp_darwin_arm64'],
    ['linux', 'amd64', 'rhizome-mcp_linux_amd64'],
    ['linux', 'arm64', 'rhizome-mcp_linux_arm64'],
    ['windows', 'amd64', 'rhizome-mcp_windows_amd64.exe'],
    ['windows', 'arm64', 'rhizome-mcp_windows_arm64.exe'],
  ];
  for (const [, , name] of files) {
    writeFileSync(path.join(root, name), `fake ${name}\n`);
  }
  testContext.after(() => rmSync(root, { recursive: true, force: true }));
  return root;
}

test('CLI --dry-run stages, stamps, packs in a private copy and cleans it', (testContext) => {
  const npmRoot = makeNpmFixture(testContext);
  const binaries = makeBinaries(testContext);
  const fake = makeFakeNpm(testContext);
  const before = snapshotTree(npmRoot);
  const countPath = path.join(fake.root, 'visibility-count');
  const result = spawnSync(process.execPath, [
    PUBLISH_SCRIPT,
    '--binaries-dir', binaries,
    '--tag', 'v1.2.3',
    '--dry-run',
    '--npm-root', npmRoot,
  ], {
    encoding: 'utf8',
    env: {
      ...process.env,
      PATH: `${fake.root}:${process.env.PATH}`,
      FAKE_NPM_LOG: fake.logPath,
      FAKE_VISIBILITY_COUNT: countPath,
      FAKE_DRY_RUN_MUST_BE_PACK_ONLY: '1',
    },
  });
  assert.equal(result.status, 0, result.stderr);
  assert.deepEqual(snapshotTree(npmRoot), before);

  const calls = readFileSync(fake.logPath, 'utf8').trim().split('\n').filter(Boolean).map((line) => JSON.parse(line));
  const publishCalls = calls.filter((call) => call.args[0] === 'publish');
  assert.equal(publishCalls.length, 7);
  assert.ok(publishCalls.every((call) => call.args.includes('--dry-run')));
  assert.ok(publishCalls.every((call) => !existsSync(call.cwd)));
});

test('CLI --dry-run removes temporary staging on publish error', (testContext) => {
  const npmRoot = makeNpmFixture(testContext);
  const binaries = makeBinaries(testContext);
  const fake = makeFakeNpm(testContext);
  const before = snapshotTree(npmRoot);
  const result = spawnSync(process.execPath, [
    PUBLISH_SCRIPT,
    '--binaries-dir', binaries,
    '--tag', 'v1.2.3',
    '--dry-run',
    '--npm-root', npmRoot,
  ], {
    encoding: 'utf8',
    env: {
      ...process.env,
      PATH: `${fake.root}:${process.env.PATH}`,
      FAKE_NPM_LOG: fake.logPath,
      FAKE_FAIL_PUBLISH_PKG: 'linux-x64',
    },
  });
  assert.notEqual(result.status, 0);
  assert.deepEqual(snapshotTree(npmRoot), before);

  const calls = readFileSync(fake.logPath, 'utf8').trim().split('\n').filter(Boolean).map((line) => JSON.parse(line));
  const publishCalls = calls.filter((call) => call.args[0] === 'publish');
  assert.ok(publishCalls.length > 0);
  assert.ok(publishCalls.every((call) => call.args.includes('--dry-run')));
  assert.ok(publishCalls.every((call) => !existsSync(call.cwd)));
});

test('CLI real publish never reaches main if platform visibility remains unavailable', (testContext) => {
  const npmRoot = makeNpmFixture(testContext);
  const binaries = makeBinaries(testContext);
  const fake = makeFakeNpm(testContext);
  const countPath = path.join(fake.root, 'visibility-count');
  const result = spawnSync(process.execPath, [
    PUBLISH_SCRIPT,
    '--binaries-dir', binaries,
    '--tag', 'v1.2.3',
    '--npm-root', npmRoot,
    '--visibility-attempts', '2',
    '--visibility-delay-ms', '1',
  ], {
    encoding: 'utf8',
    env: {
      ...process.env,
      PATH: `${fake.root}:${process.env.PATH}`,
      FAKE_NPM_LOG: fake.logPath,
      FAKE_VISIBILITY_COUNT: countPath,
      FAKE_VISIBILITY_UNAVAILABLE: '1',
    },
  });
  assert.notEqual(result.status, 0);
  const calls = readFileSync(fake.logPath, 'utf8').trim().split('\n').filter(Boolean).map((line) => JSON.parse(line));
  assert.ok(!calls.some((call) => call.args[0] === 'publish' &&
    call.cwd.endsWith('/rhizome-mcp')));
});

test('CLI real publish never reaches main if a registry lookup fails', (testContext) => {
  const npmRoot = makeNpmFixture(testContext);
  const binaries = makeBinaries(testContext);
  const fake = makeFakeNpm(testContext);
  const result = spawnSync(process.execPath, [
    PUBLISH_SCRIPT,
    '--binaries-dir', binaries,
    '--tag', 'v1.2.3',
    '--npm-root', npmRoot,
  ], {
    encoding: 'utf8',
    env: {
      ...process.env,
      PATH: `${fake.root}:${process.env.PATH}`,
      FAKE_NPM_LOG: fake.logPath,
      FAKE_LOOKUP_FAIL_PKG: '@rhizome-mcp/linux-x64',
    },
  });
  assert.notEqual(result.status, 0);
  const calls = readFileSync(fake.logPath, 'utf8').trim().split('\n').filter(Boolean).map((line) => JSON.parse(line));
  assert.ok(!calls.some((call) => call.args[0] === 'publish' &&
    call.cwd.endsWith('/rhizome-mcp')));
});

test('publishPackage treats E409 previously staged version idempotently only outside dry-run', (testContext) => {
  assert.equal(isAlreadyStagedPublishOutput('', 'npm error code E409\nCannot publish over previously staged version "1.9.0".'), true);
  assert.equal(isAlreadyStagedPublishOutput('', 'npm error code E409\nversion conflict'), false);

  const state = fixture(testContext, notFound);
  state.commands.publish = () => ({ ok: false, alreadyStaged: true });
  const outcome = publishPackage(state.root, 'rhizome-mcp', '1.2.3', false, {}, state.commands);
  assert.deepEqual(outcome, { name: 'rhizome-mcp', version: '1.2.3', published: false, staged: true });

  assert.throws(
    () => publishPackage(state.root, 'rhizome-mcp', '1.2.3', false, { dryRun: true }, state.commands),
    /npm publish failed/,
  );
  state.commands.publish = () => ({ ok: false, alreadyStaged: false });
  assert.throws(
    () => publishPackage(state.root, 'rhizome-mcp', '1.2.3', false, {}, state.commands),
    /npm publish failed/,
  );
});

test('publishRelease waits for visibility of staged platform and main packages', (testContext) => {
  const root = mkdtempSync(path.join(tmpdir(), 'rhizome-publish-staged-test-'));
  testContext.after(() => rmSync(root, { recursive: true, force: true }));
  const names = [
    '@rhizome-mcp/darwin-x64',
    '@rhizome-mcp/darwin-arm64',
    '@rhizome-mcp/linux-x64',
    '@rhizome-mcp/linux-arm64',
    '@rhizome-mcp/win32-x64',
    '@rhizome-mcp/win32-arm64',
  ];
  const dirs = [...PLATFORM_DIRS];
  dirs.forEach((dir, index) => {
    mkdirSync(path.join(root, dir), { recursive: true });
    writeFileSync(path.join(root, dir, 'package.json'), JSON.stringify({ name: names[index] }));
  });
  mkdirSync(path.join(root, 'rhizome-mcp'));
  writeFileSync(path.join(root, 'rhizome-mcp', 'package.json'), JSON.stringify({
    name: 'rhizome-mcp',
    optionalDependencies: {},
  }));

  const waited = [];
  const result = publishRelease(root, '1.2.3', false, {}, {
    capture() {
      return notFound;
    },
    publish(_cmd, _args, cwd) {
      const base = path.basename(cwd);
      if (base === 'darwin-x64' || base === 'rhizome-mcp') {
        return { ok: false, alreadyStaged: true };
      }
      return { ok: true, alreadyStaged: false };
    },
    visibilityWait(name, version) {
      waited.push(`${name}@${version}`);
    },
    env: {},
  });
  assert.equal(result.staged, true);
  assert.deepEqual(waited, [
    '@rhizome-mcp/darwin-x64@1.2.3',
    '@rhizome-mcp/darwin-arm64@1.2.3',
    '@rhizome-mcp/linux-x64@1.2.3',
    '@rhizome-mcp/linux-arm64@1.2.3',
    '@rhizome-mcp/win32-x64@1.2.3',
    '@rhizome-mcp/win32-arm64@1.2.3',
    'rhizome-mcp@1.2.3',
  ]);
});

test('CLI real publish recovers from E409 staged platform package once visible', (testContext) => {
  const npmRoot = makeNpmFixture(testContext);
  const binaries = makeBinaries(testContext);
  const fake = makeFakeNpm(testContext);
  const stagedCountPath = path.join(fake.root, 'staged-count');
  const publishedPkgsPath = path.join(fake.root, 'published-pkgs');
  const result = spawnSync(process.execPath, [
    PUBLISH_SCRIPT,
    '--binaries-dir', binaries,
    '--tag', 'v1.2.3',
    '--npm-root', npmRoot,
    '--visibility-attempts', '5',
    '--visibility-delay-ms', '1',
  ], {
    encoding: 'utf8',
    env: {
      ...process.env,
      PATH: `${fake.root}:${process.env.PATH}`,
      FAKE_NPM_LOG: fake.logPath,
      FAKE_STAGED_PUBLISH_PKG: 'darwin-x64',
      FAKE_STAGED_VISIBLE_PKG: '@rhizome-mcp/darwin-x64',
      FAKE_STAGED_VISIBLE_COUNT: stagedCountPath,
      FAKE_PUBLISHED_PKGS: publishedPkgsPath,
    },
  });
  assert.equal(result.status, 0, result.stderr + '\n' + result.stdout);
  const calls = readFileSync(fake.logPath, 'utf8').trim().split('\n').filter(Boolean).map((line) => JSON.parse(line));
  assert.ok(calls.some((call) => call.args[0] === 'publish' && call.cwd.endsWith('/rhizome-mcp')));
  assert.equal(Number(readFileSync(stagedCountPath, 'utf8')), 3);
});
