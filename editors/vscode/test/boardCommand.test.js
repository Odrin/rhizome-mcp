'use strict';

/**
 * Fast, dependency-free unit tests for src/boardCommand.ts and
 * src/boardStatusBar.ts using `node --test` and a lightweight `vscode`
 * module stub installed via `node:module` `registerHooks`.
 */

const test = require('node:test');
const assert = require('node:assert/strict');
const { EventEmitter } = require('node:events');
const fs = require('node:fs');
const { registerHooks } = require('node:module');
const path = require('node:path');
const { fileURLToPath, pathToFileURL } = require('node:url');

function createMockEventEmitter() {
  const listeners = new Set();
  return {
    event: (listener) => {
      listeners.add(listener);
      return {
        dispose: () => {
          listeners.delete(listener);
        },
      };
    },
    fire: (value) => {
      for (const listener of [...listeners]) {
        listener(value);
      }
    },
    dispose: () => {
      listeners.clear();
    },
  };
}

function createVscodeStub() {
  const workspaceFoldersEmitter = createMockEventEmitter();
  const statusBarItems = [];
  const watchers = [];

  const stub = {
    Uri: {
      parse: (value) => {
        const parsed = new URL(value);
        return {
          scheme: parsed.protocol.replace(/:$/, ''),
          authority: parsed.host,
          path: parsed.pathname,
          fsPath: parsed.pathname,
          toString: () => value,
        };
      },
      file: (fsPath) => ({
        scheme: 'file',
        authority: '',
        path: fsPath,
        fsPath,
        toString: () => pathToFileURL(path.resolve(fsPath)).href,
      }),
    },
    ViewColumn: {
      Active: 1,
      Beside: -2,
    },
    StatusBarAlignment: {
      Left: 1,
      Right: 2,
    },
    RelativePattern: class RelativePattern {
      constructor(base, pattern) {
        this.base = base;
        this.pattern = pattern;
      }
    },
    EventEmitter: class EventEmitterStub {
      constructor() {
        const inner = createMockEventEmitter();
        this.event = inner.event;
        this.fire = inner.fire;
        this.dispose = inner.dispose;
      }
    },
    Disposable: class DisposableStub {
      constructor(callOnDispose) {
        this._callOnDispose = callOnDispose;
      }
      static from(...disposables) {
        return new DisposableStub(() => {
          for (const d of disposables) {
            d?.dispose?.();
          }
        });
      }
      dispose() {
        this._callOnDispose?.();
      }
    },
    window: {
      showErrorMessage: async () => undefined,
      showInformationMessage: async () => undefined,
      showQuickPick: async () => undefined,
      createOutputChannel: (name) => ({
        name,
        append: () => undefined,
        appendLine: () => undefined,
        clear: () => undefined,
        show: () => undefined,
        dispose: () => undefined,
      }),
      createStatusBarItem: (alignment, priority) => {
        const item = {
          alignment,
          priority,
          text: '',
          tooltip: '',
          command: undefined,
          visible: false,
          disposed: false,
          show: () => {
            item.visible = true;
          },
          hide: () => {
            item.visible = false;
          },
          dispose: () => {
            item.disposed = true;
          },
        };
        statusBarItems.push(item);
        return item;
      },
    },
    workspace: {
      workspaceFolders: [],
      getConfiguration: () => ({
        get: () => undefined,
      }),
      createFileSystemWatcher: (pattern) => {
        const createEmitter = createMockEventEmitter();
        const deleteEmitter = createMockEventEmitter();
        const watcher = {
          pattern,
          disposed: false,
          onDidCreate: createEmitter.event,
          onDidDelete: deleteEmitter.event,
          fireCreate: (uri) => createEmitter.fire(uri),
          fireDelete: (uri) => deleteEmitter.fire(uri),
          dispose: () => {
            watcher.disposed = true;
            createEmitter.dispose();
            deleteEmitter.dispose();
          },
        };
        watchers.push(watcher);
        return watcher;
      },
      onDidChangeWorkspaceFolders: workspaceFoldersEmitter.event,
    },
    commands: {
      registerCommand: () => ({ dispose: () => undefined }),
      executeCommand: async () => undefined,
    },
    env: {
      openExternal: async () => true,
      asExternalUri: async (uri) => uri,
    },
    __testHelpers: {
      workspaceFoldersEmitter,
      statusBarItems,
      watchers,
    },
  };

  return stub;
}

if (!globalThis.__rhizomeVscodeHooksInstalled) {
  globalThis.__rhizomeVscodeStub = createVscodeStub();
  registerHooks({
    resolve(specifier, context, nextResolve) {
      if (specifier === 'vscode') {
        return { shortCircuit: true, url: 'vscode-stub:vscode' };
      }
      if (
        (specifier.startsWith('./') || specifier.startsWith('../')) &&
        !path.extname(specifier) &&
        context.parentURL?.startsWith('file:')
      ) {
        const candidate = path.resolve(path.dirname(fileURLToPath(context.parentURL)), `${specifier}.ts`);
        if (fs.existsSync(candidate)) {
          return { shortCircuit: true, url: pathToFileURL(candidate).href };
        }
      }
      return nextResolve(specifier, context);
    },
    load(url, context, nextLoad) {
      if (url === 'vscode-stub:vscode') {
        return {
          shortCircuit: true,
          format: 'module',
          source:
            'const v = globalThis.__rhizomeVscodeStub;\n' +
            'export default v;\n' +
            'export const { Uri, ViewColumn, StatusBarAlignment, RelativePattern, EventEmitter, Disposable, window, workspace, commands, env } = v;\n',
        };
      }
      return nextLoad(url, context);
    },
  });
  globalThis.__rhizomeVscodeHooksInstalled = true;
}

const vscodeStub = globalThis.__rhizomeVscodeStub;

const {
  createBoardCommandController,
  normalizeBoardOpenLocation,
  workspaceFolderKey,
} = require('../src/boardCommand.ts');
const {
  computeBoardStatusBarState,
  registerBoardStatusBar,
} = require('../src/boardStatusBar.ts');

function makeChildProcess() {
  const child = new EventEmitter();
  child.stdout = new EventEmitter();
  child.stderr = new EventEmitter();
  child.killed = false;
  child.kill = (signal) => {
    child.killed = true;
    child.emit('close', 0, signal);
    return true;
  };
  return child;
}

function flushAsync() {
  return new Promise((resolve) => setImmediate(resolve));
}

function makeDeps(overrides = {}) {
  const outputLines = [];
  const openCalls = [];
  const errorCalls = [];
  const infoCalls = [];
  const executeCalls = [];
  const asExternalCalls = [];
  const workspaceFoldersEmitter = createMockEventEmitter();

  const deps = {
    resolveTargetWorkspaceFolder: async () => ({
      kind: 'folder',
      folder: {
        name: 'repo',
        index: 0,
        uri: vscodeStub.Uri.file('/workspace/repo'),
      },
    }),
    getLastResolution: () => ({
      binaryPath: '/bin/rhizome-mcp',
      version: '1.0.0',
      source: null,
      failure: null,
    }),
    getOutputChannel: () => ({
      name: 'Rhizome MCP',
      append: (chunk) => outputLines.push(chunk),
      appendLine: (line) => outputLines.push(line),
      clear: () => undefined,
      show: () => undefined,
      dispose: () => undefined,
    }),
    showResolutionFailure: async () => undefined,
    openExternal: async (uri) => {
      openCalls.push(uri.toString());
      return true;
    },
    asExternalUri: async (uri) => {
      asExternalCalls.push(uri.toString());
      return uri;
    },
    executeCommand: async (command, uri, options) => {
      executeCalls.push({ command, uri: uri?.toString() ?? '', options });
      return undefined;
    },
    getOpenLocation: () => 'external',
    showErrorMessage: async (message) => {
      errorCalls.push(message);
      return undefined;
    },
    showInformationMessage: async (message) => {
      infoCalls.push(message);
      return undefined;
    },
    showQuickPick: async () => undefined,
    onDidChangeWorkspaceFolders: workspaceFoldersEmitter.event,
    spawn: () => makeChildProcess(),
    extractBoardServeURL: (line) => {
      const trimmed = line.trim();
      return /^http:\/\/127\.0\.0\.1:\d+\/$/.test(trimmed) ? trimmed : null;
    },
    ...overrides,
  };

  return {
    deps,
    outputLines,
    openCalls,
    errorCalls,
    infoCalls,
    executeCalls,
    asExternalCalls,
    workspaceFoldersEmitter,
  };
}

// ---------------------------------------------------------------------------
// workspaceFolderKey
// ---------------------------------------------------------------------------

test('workspaceFolderKey normalizes file URIs via path.resolve and preserves non-file URIs', () => {
  const fileFolder = {
    uri: {
      scheme: 'file',
      fsPath: '/tmp/a/../project/',
      toString: () => 'file:///tmp/a/../project/',
    },
  };
  assert.equal(workspaceFolderKey(fileFolder), path.resolve('/tmp/project'));

  const virtualFolder = {
    uri: {
      scheme: 'vscode-remote',
      fsPath: '/workspace/project',
      toString: () => 'vscode-remote://ssh-remote+host/workspace/project',
    },
  };
  assert.equal(workspaceFolderKey(virtualFolder), 'vscode-remote://ssh-remote+host/workspace/project');
});

// ---------------------------------------------------------------------------
// normalizeBoardOpenLocation
// ---------------------------------------------------------------------------

test('normalizeBoardOpenLocation accepts valid locations and defaults invalid/missing to external', () => {
  assert.equal(normalizeBoardOpenLocation('external'), 'external');
  assert.equal(normalizeBoardOpenLocation('beside'), 'beside');
  assert.equal(normalizeBoardOpenLocation('active'), 'active');

  for (const invalid of [undefined, null, '', 'tab', 42, {}]) {
    assert.equal(normalizeBoardOpenLocation(invalid), 'external');
  }
});

// ---------------------------------------------------------------------------
// computeBoardStatusBarState
// ---------------------------------------------------------------------------

test('computeBoardStatusBarState hides when no folder is initialized and reports idle/live states', () => {
  assert.deepEqual(computeBoardStatusBarState(false, 0), {
    visible: false,
    text: '$(pulse) Rhizome Board',
    tooltip: 'Open Rhizome Status Board',
  });

  assert.deepEqual(computeBoardStatusBarState(false, 2), {
    visible: false,
    text: '$(pulse) Rhizome Board',
    tooltip: 'Open Rhizome Status Board',
  });

  assert.deepEqual(computeBoardStatusBarState(true, 0), {
    visible: true,
    text: '$(pulse) Rhizome Board',
    tooltip: 'Open Rhizome Status Board',
  });

  assert.deepEqual(computeBoardStatusBarState(true, 1), {
    visible: true,
    text: '$(pulse) Rhizome Board (Live)',
    tooltip: 'Rhizome Status Board server is running — click to open',
  });

  assert.deepEqual(computeBoardStatusBarState(true, 3), {
    visible: true,
    text: '$(pulse) Rhizome Board (Live)',
    tooltip: '3 Rhizome Status Board servers running — click to open',
  });
});

// ---------------------------------------------------------------------------
// createBoardCommandController
// ---------------------------------------------------------------------------

test('reuses live per-folder server, notifies running count, and cleans up on disposal', async () => {
  const child = makeChildProcess();
  let spawnCount = 0;
  const counts = [];
  const { deps, openCalls } = makeDeps({
    spawn: () => {
      spawnCount += 1;
      return child;
    },
  });

  const controller = createBoardCommandController(deps);
  const sub = controller.onDidChangeRunningBoards((count) => counts.push(count));

  const first = controller.showBoard();
  await flushAsync();
  assert.equal(controller.getRunningBoardCount(), 1);
  child.stdout.emit('data', 'http://127.0.0.1:4321/\n');
  await first;

  await controller.showBoard();
  assert.equal(spawnCount, 1);
  assert.equal(child.killed, false);
  assert.deepEqual(openCalls, ['http://127.0.0.1:4321/', 'http://127.0.0.1:4321/']);

  controller.dispose();
  assert.equal(child.killed, true);
  assert.equal(controller.getRunningBoardCount(), 0);
  assert.deepEqual(counts, [1, 0]);
  sub.dispose();
});

test('overlapping showBoard calls for the same folder share startup ready and spawn once', async () => {
  const child = makeChildProcess();
  let spawnCount = 0;
  const { deps, openCalls } = makeDeps({
    spawn: () => {
      spawnCount += 1;
      return child;
    },
  });

  const controller = createBoardCommandController(deps);

  const p1 = controller.showBoard();
  await flushAsync();
  const p2 = controller.showBoard();
  await flushAsync();

  assert.equal(spawnCount, 1);
  child.stdout.emit('data', 'http://127.0.0.1:4555/\n');
  await Promise.all([p1, p2]);

  assert.deepEqual(openCalls, ['http://127.0.0.1:4555/', 'http://127.0.0.1:4555/']);
  controller.dispose();
});

test('recovers cleanly after startup or runtime process crash', async () => {
  const failingChild = makeChildProcess();
  const healthyChild = makeChildProcess();
  const queue = [failingChild, healthyChild];
  const { deps, openCalls, errorCalls } = makeDeps({
    spawn: () => queue.shift() ?? healthyChild,
  });

  const controller = createBoardCommandController(deps);

  const p1 = controller.showBoard();
  await flushAsync();
  failingChild.emit('close', 1);
  await p1;

  assert.equal(errorCalls.length, 1);
  assert.equal(controller.getRunningBoardCount(), 0);

  const p2 = controller.showBoard();
  await flushAsync();
  healthyChild.stdout.emit('data', 'http://127.0.0.1:4666/\n');
  await p2;

  assert.deepEqual(openCalls, ['http://127.0.0.1:4666/']);
  assert.equal(controller.getRunningBoardCount(), 1);
  controller.dispose();
});

test('transforms URL with asExternalUri and falls back from Simple Browser to openExternal', async () => {
  const child = makeChildProcess();
  let location = 'beside';
  let throwSimpleBrowser = false;

  const { deps, openCalls, executeCalls, outputLines } = makeDeps({
    getOpenLocation: () => location,
    asExternalUri: async (uri) => vscodeStub.Uri.parse(`https://proxy.example/${uri.authority}`),
    executeCommand: async (command, uri, options) => {
      if (throwSimpleBrowser) {
        throw new Error('no simple browser');
      }
      executeCalls.push({ command, uri: uri.toString(), options });
    },
    spawn: () => child,
  });

  const controller = createBoardCommandController(deps);
  const p1 = controller.showBoard();
  await flushAsync();
  child.stdout.emit('data', 'http://127.0.0.1:4777/\n');
  await p1;

  assert.deepEqual(executeCalls, [
    {
      command: 'simpleBrowser.api.open',
      uri: 'https://proxy.example/127.0.0.1:4777',
      options: { viewColumn: vscodeStub.ViewColumn.Beside },
    },
  ]);

  location = 'active';
  throwSimpleBrowser = true;
  await controller.showBoard();

  assert.deepEqual(openCalls, ['https://proxy.example/127.0.0.1:4777']);
  assert.ok(outputLines.some((line) => line.includes('[warn]')));
  controller.dispose();
});

test('stopBoard stops all running servers when "Stop all running status boards" is picked', async () => {
  const folderA = { name: 'a', index: 0, uri: vscodeStub.Uri.file('/workspace/a') };
  const folderB = { name: 'b', index: 1, uri: vscodeStub.Uri.file('/workspace/b') };
  const childA = makeChildProcess();
  const childB = makeChildProcess();
  let activeFolder = folderA;

  const { deps, infoCalls } = makeDeps({
    resolveTargetWorkspaceFolder: async () => ({ kind: 'folder', folder: activeFolder }),
    spawn: (_bin, _args, opts) => (opts.cwd === folderB.uri.fsPath ? childB : childA),
    showQuickPick: async (items) => items.find((item) => item.label === 'Stop all running status boards'),
  });

  const controller = createBoardCommandController(deps);

  const pA = controller.showBoard();
  await flushAsync();
  childA.stdout.emit('data', 'http://127.0.0.1:4801/\n');
  await pA;

  activeFolder = folderB;
  const pB = controller.showBoard();
  await flushAsync();
  childB.stdout.emit('data', 'http://127.0.0.1:4802/\n');
  await pB;

  assert.equal(controller.getRunningBoardCount(), 2);
  await controller.stopBoard();

  assert.equal(childA.killed, true);
  assert.equal(childB.killed, true);
  assert.equal(controller.getRunningBoardCount(), 0);
  assert.deepEqual(infoCalls, ['Stopped all running Rhizome status boards.']);
  controller.dispose();
});

test('registerBoardStatusBar reacts to tracker existence, workspace folder changes, and running board count', () => {
  const folder = { name: 'repo', index: 0, uri: vscodeStub.Uri.file('/workspace/repo') };
  vscodeStub.workspace.workspaceFolders = [folder];
  let hasTracker = false;
  let runningCount = 0;
  const runningEmitter = createMockEventEmitter();
  const initialCount = vscodeStub.__testHelpers.statusBarItems.length;

  const statusBar = registerBoardStatusBar({
    existsSync: () => hasTracker,
    getRunningBoardCount: () => runningCount,
    onDidChangeRunningBoards: runningEmitter.event,
  });

  const item = vscodeStub.__testHelpers.statusBarItems[initialCount];
  assert.equal(item.command, 'rhizome-mcp.showBoard');
  assert.equal(item.visible, false);

  hasTracker = true;
  statusBar.refresh();
  assert.equal(item.visible, true);
  assert.equal(item.text, '$(pulse) Rhizome Board');

  runningCount = 1;
  runningEmitter.fire(1);
  assert.equal(item.text, '$(pulse) Rhizome Board (Live)');
  assert.equal(item.tooltip, 'Rhizome Status Board server is running — click to open');

  hasTracker = false;
  vscodeStub.__testHelpers.workspaceFoldersEmitter.fire({ added: [], removed: [folder] });
  assert.equal(item.visible, false);

  statusBar.dispose();
  assert.equal(item.disposed, true);
  vscodeStub.workspace.workspaceFolders = [];
});
