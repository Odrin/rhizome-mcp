'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');

const REPO_ROOT = path.resolve(__dirname, '..', '..', '..', '..');
const SERVER_PATH = path.join(REPO_ROOT, 'server.json');
const NPM_ROOT = path.join(REPO_ROOT, 'packages', 'npm');

test('MCP registry package arguments resolve to serve', () => {
  const server = JSON.parse(fs.readFileSync(SERVER_PATH, 'utf8'));
  assert.equal(server.packages.length, 1);
  assert.deepEqual(server.packages[0].packageArguments, [
    { type: 'positional', value: 'serve' },
  ]);
});

test('main and platform npm manifests have public binary-only publish shapes', () => {
  const main = JSON.parse(fs.readFileSync(path.join(NPM_ROOT, 'rhizome-mcp', 'package.json'), 'utf8'));
  assert.equal(main.publishConfig.access, 'public');
  assert.deepEqual(main.files, ['bin/', 'lib/']);

  for (const dir of ['darwin-x64', 'darwin-arm64', 'linux-x64', 'linux-arm64', 'win32-x64', 'win32-arm64']) {
    const manifest = JSON.parse(fs.readFileSync(path.join(NPM_ROOT, dir, 'package.json'), 'utf8'));
    assert.equal(manifest.publishConfig.access, 'public', dir);
    assert.deepEqual(manifest.files, ['bin/'], dir);
  }
});
