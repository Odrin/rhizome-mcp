'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { spawnSync } = require('node:child_process');
const {
  isNpxCachePath,
  shouldSetRhizomeNpx,
} = require('../bin/launcher.js');

const MAIN_PKG_DIR = path.resolve(__dirname, '..');
const PLATFORM_KEY = `${process.platform}-${process.arch}`;

function cleanLauncherEnv(extra = {}) {
  const env = { ...process.env };
  delete env.npm_command;
  delete env.npm_config_user_agent;
  delete env.RHIZOME_MCP_NPX;
  return { ...env, ...extra };
}

function makeSandbox(relativeLauncherDir) {
  const sandbox = fs.mkdtempSync(path.join(os.tmpdir(), 'rhizome-mcp-launcher-test-'));
  const launcherRoot = path.join(sandbox, relativeLauncherDir);
  fs.mkdirSync(path.join(launcherRoot, 'bin'), { recursive: true });
  fs.mkdirSync(path.join(launcherRoot, 'lib'), { recursive: true });
  fs.cpSync(path.join(MAIN_PKG_DIR, 'bin'), path.join(launcherRoot, 'bin'), { recursive: true });
  fs.cpSync(path.join(MAIN_PKG_DIR, 'lib'), path.join(launcherRoot, 'lib'), { recursive: true });

  const nodeModules = path.join(sandbox, 'node_modules');
  let fakeRoot = nodeModules;
  if (relativeLauncherDir.includes(path.join('_npx', 'fake-hash'))) {
    fakeRoot = path.join(sandbox, 'cache', '_npx', 'fake-hash', 'node_modules');
  }
  const fakePlatformDir = path.join(fakeRoot, '@rhizome-mcp', PLATFORM_KEY, 'bin');
  fs.mkdirSync(fakePlatformDir, { recursive: true });
  fs.writeFileSync(path.join(fakePlatformDir, '..', 'package.json'), JSON.stringify({
    name: `@rhizome-mcp/${PLATFORM_KEY}`,
    version: '0.0.1',
  }));
  const fakeBinary = path.join(fakePlatformDir, 'rhizome-mcp');
  fs.writeFileSync(fakeBinary, `#!/usr/bin/env node
const fs = require('node:fs');
fs.writeFileSync(process.env.RHIZOME_MCP_LAUNCHER_MARKER, JSON.stringify({
  npx: Object.prototype.hasOwnProperty.call(process.env, 'RHIZOME_MCP_NPX') ? process.env.RHIZOME_MCP_NPX : null,
  argv: process.argv.slice(2),
}));
`, { mode: 0o755 });
  fs.chmodSync(fakeBinary, 0o755);
  return { sandbox, launcherPath: path.join(launcherRoot, 'bin', 'launcher.js') };
}

test('cross-platform pure helper: npm exec sets npx flag', () => {
  assert.equal(shouldSetRhizomeNpx(
    { npm_command: 'exec' },
    '/opt/global/node_modules/rhizome-mcp/bin/launcher.js',
  ), true);
});

test('cross-platform pure helper: explicit RHIZOME_MCP_NPX override wins', () => {
  assert.equal(shouldSetRhizomeNpx(
    { npm_command: 'exec', RHIZOME_MCP_NPX: '0' },
    '/home/user/.npm/_npx/hash/node_modules/rhizome-mcp/bin/launcher.js',
  ), false);
});

test('cross-platform pure helper: only actual _npx cache layout sets npx flag', () => {
  assert.equal(isNpxCachePath('/home/user/.npm/_npx/a1b2/node_modules/rhizome-mcp/bin/launcher.js'), true);
  assert.equal(isNpxCachePath('C:\\Users\\user\\AppData\\npm-cache\\_npx\\abc123\\node_modules\\rhizome-mcp\\bin\\launcher.js'), true);
  assert.equal(isNpxCachePath('/projects/_npx/project/node_modules/other-package/bin/launcher.js'), false);
  assert.equal(isNpxCachePath('/projects/project-with-_npx-name/lib/rhizome-mcp.js'), false);
  assert.equal(shouldSetRhizomeNpx(
    { npm_config_user_agent: 'npm/11 node/v22 linux x64' },
    '/opt/global/node_modules/rhizome-mcp/bin/launcher.js',
  ), false);
});

test('global/direct launch does not set RHIZOME_MCP_NPX', { skip: process.platform === 'win32' }, (t) => {
  const { sandbox, launcherPath } = makeSandbox(path.join('global', 'rhizome-mcp'));
  const marker = path.join(sandbox, 'marker.json');
  try {
    const result = spawnSync(process.execPath, [launcherPath, 'serve'], {
      cwd: sandbox,
      env: cleanLauncherEnv({
        npm_config_user_agent: 'npm/11 node/v22 linux x64',
        RHIZOME_MCP_LAUNCHER_MARKER: marker,
      }),
    });
    assert.equal(result.status, 0, result.stderr);
    assert.deepEqual(JSON.parse(fs.readFileSync(marker, 'utf8')), { npx: null, argv: ['serve'] });
  } finally {
    fs.rmSync(sandbox, { recursive: true, force: true });
  }
});

test('npm exec launch sets RHIZOME_MCP_NPX and preserves argv', { skip: process.platform === 'win32' }, (t) => {
  const { sandbox, launcherPath } = makeSandbox(path.join('global', 'rhizome-mcp'));
  const marker = path.join(sandbox, 'marker.json');
  try {
    const result = spawnSync(process.execPath, [launcherPath, 'connect', '--allow', 'sample'], {
      cwd: sandbox,
      env: cleanLauncherEnv({
        npm_command: 'exec',
        RHIZOME_MCP_LAUNCHER_MARKER: marker,
      }),
    });
    assert.equal(result.status, 0, result.stderr);
    assert.deepEqual(JSON.parse(fs.readFileSync(marker, 'utf8')), {
      npx: '1',
      argv: ['connect', '--allow', 'sample'],
    });
  } finally {
    fs.rmSync(sandbox, { recursive: true, force: true });
  }
});

test('_npx cache launch sets RHIZOME_MCP_NPX and explicit override wins', { skip: process.platform === 'win32' }, (t) => {
  const { sandbox, launcherPath } = makeSandbox(path.join('cache', '_npx', 'fake-hash', 'node_modules', 'rhizome-mcp'));
  const marker = path.join(sandbox, 'marker.json');
  try {
    const cacheResult = spawnSync(process.execPath, [launcherPath, 'serve'], {
      cwd: sandbox,
      env: cleanLauncherEnv({
        RHIZOME_MCP_LAUNCHER_MARKER: marker,
      }),
    });
    assert.equal(cacheResult.status, 0, cacheResult.stderr);
    assert.equal(JSON.parse(fs.readFileSync(marker, 'utf8')).npx, '1');

    fs.rmSync(marker);
    const overrideResult = spawnSync(process.execPath, [launcherPath, 'serve'], {
      cwd: sandbox,
      env: cleanLauncherEnv({
        npm_command: 'exec',
        RHIZOME_MCP_NPX: '0',
        RHIZOME_MCP_LAUNCHER_MARKER: marker,
      }),
    });
    assert.equal(overrideResult.status, 0, overrideResult.stderr);
    assert.equal(JSON.parse(fs.readFileSync(marker, 'utf8')).npx, '0');
  } finally {
    fs.rmSync(sandbox, { recursive: true, force: true });
  }
});
