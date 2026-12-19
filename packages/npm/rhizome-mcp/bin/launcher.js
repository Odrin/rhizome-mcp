#!/usr/bin/env node
'use strict';

const { spawn } = require('node:child_process');
const path = require('node:path');
const { resolveBinaryPath } = require(path.join(__dirname, '..', 'lib', 'platform.js'));

function printUnresolvedError(reason, packageName) {
  const expected = packageName || `@rhizome-mcp/${process.platform}-${process.arch}`;
  const lines = [
    `rhizome-mcp: could not find the "${expected}" platform binary package.`,
    '',
    reason === 'unsupported-platform'
      ? `Your platform/architecture (${process.platform}/${process.arch}) is not published by rhizome-mcp on npm.`
      : `"${expected}" was not installed. This happens if it was installed with --no-optional, ` +
        '--ignore-scripts, or a similar flag that skips optional dependencies, or if npm chose not ' +
        'to install it for this platform.',
    '',
    'As a fallback, install rhizome-mcp directly using the installer script from the main repository README:',
    '  curl -fsSL https://raw.githubusercontent.com/Odrin/rhizome-mcp/main/scripts/install.sh | sh',
    '  (see https://github.com/Odrin/rhizome-mcp#quick-start for the Windows/PowerShell equivalent)',
  ];
  process.stderr.write(lines.join('\n') + '\n');
}

function isNpxCachePath(filePath) {
  if (typeof filePath !== 'string' || filePath.length === 0) return false;
  const normalized = path.resolve(filePath).replace(/\\/g, '/');
  const segments = normalized.split('/').filter((segment) => segment.length > 0);
  for (let index = 0; index < segments.length - 3; index++) {
    if (segments[index] !== '_npx') continue;
    const cacheEntry = segments[index + 1];
    if (!cacheEntry || cacheEntry === '.' || cacheEntry === '..') continue;
    if (segments[index + 2] !== 'node_modules') continue;
    if (segments[index + 3] !== 'rhizome-mcp') continue;
    return true;
  }
  return false;
}

function shouldSetRhizomeNpx(env = process.env, launcherPath = __filename) {
  if (Object.prototype.hasOwnProperty.call(env, 'RHIZOME_MCP_NPX')) {
    return false;
  }
  if (typeof env.npm_command === 'string' && env.npm_command.toLowerCase() === 'exec') {
    return true;
  }
  return isNpxCachePath(launcherPath) || isNpxCachePath(process.argv[1]);
}

function main() {
  const result = resolveBinaryPath(process.platform, process.arch, require.resolve);

  if (!result.ok) {
    printUnresolvedError(result.reason, result.packageName);
    process.exitCode = 1;
    return;
  }

  // RHIZOME_MCP_NPX tells the server binary it was launched through npm
  // exec/npx. It is set only for actual npx/cache launches, never merely
  // from an npm user-agent, and an explicit environment override is kept.
  const childEnv = { ...process.env };
  if (shouldSetRhizomeNpx()) {
    childEnv.RHIZOME_MCP_NPX = '1';
  }

  const child = spawn(result.binaryPath, process.argv.slice(2), {
    stdio: 'inherit',
    env: childEnv,
  });

  const forwardSignal = (signal) => {
    child.kill(signal);
  };
  process.on('SIGTERM', forwardSignal);
  process.on('SIGINT', forwardSignal);

  child.on('error', (err) => {
    process.stderr.write(`rhizome-mcp: failed to launch "${result.binaryPath}": ${err.message}\n`);
    process.exitCode = 1;
  });

  child.on('exit', (code, signal) => {
    if (signal) {
      // Child died from a signal (e.g. it forwarded a signal to itself, or
      // was killed directly) rather than exiting normally: reflect that by
      // exiting with the conventional 128+signal code.
      const signalNumber = require('node:os').constants.signals[signal];
      process.exitCode = typeof signalNumber === 'number' ? 128 + signalNumber : 1;
      return;
    }
    process.exitCode = code === null ? 1 : code;
  });
}

if (require.main === module) {
  main();
}

module.exports = {
  isNpxCachePath,
  shouldSetRhizomeNpx,
};
