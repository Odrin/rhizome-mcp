import * as assert from 'assert';
import { EventEmitter } from 'node:events';
import * as vscode from 'vscode';
import {
  createBoardCommandController,
  resetBoardCommandStateForTests,
  type BoardOpenLocation,
  type ShowBoardCommandDeps,
} from '../boardCommand';

function makeOutputChannel() {
  const lines: string[] = [];
  return {
    append: (chunk: string) => {
      lines.push(chunk);
    },
    appendLine: (line: string) => {
      lines.push(line);
    },
    clear: () => undefined,
    show: () => undefined,
    dispose: () => undefined,
    name: 'Rhizome MCP',
    lines,
  };
}

function makeChildProcess() {
  const child = new EventEmitter() as EventEmitter & {
    stdout: EventEmitter;
    stderr: EventEmitter;
    killed: boolean;
    kill: (signal?: NodeJS.Signals | number) => boolean;
  };

  child.stdout = new EventEmitter();
  child.stderr = new EventEmitter();
  child.killed = false;
  child.kill = (signal?: NodeJS.Signals | number) => {
    child.killed = true;
    child.emit('close', 0, signal);
    return true;
  };

  return child;
}

async function flushAsync() {
  await new Promise<void>((resolve) => setImmediate(resolve));
}

function makeWorkspaceFolder(fsPath = '/workspace', name = 'workspace'): vscode.WorkspaceFolder {
  return {
    name,
    index: 0,
    uri: vscode.Uri.file(fsPath),
    isUntitled: false,
  } as vscode.WorkspaceFolder;
}

function makeResolution(): {
  binaryPath: string;
  version: string;
  source: null;
  failure: null;
} {
  return { binaryPath: '/bin/rhizome-mcp', version: '1.0.0', source: null, failure: null };
}

function makeDeps(overrides: Partial<ShowBoardCommandDeps> = {}) {
  const output = makeOutputChannel();
  const openCalls: string[] = [];
  const errorCalls: string[] = [];
  const infoCalls: string[] = [];
  const executeCalls: Array<{ command: string; uri: string; options: unknown }> = [];
  const asExternalCalls: string[] = [];
  const workspaceFoldersEmitter = new vscode.EventEmitter<vscode.WorkspaceFoldersChangeEvent>();

  const deps: ShowBoardCommandDeps = {
    resolveTargetWorkspaceFolder: async () => ({
      kind: 'folder',
      folder: makeWorkspaceFolder(),
    }),
    getLastResolution: () => makeResolution(),
    getOutputChannel: () => output as never,
    showResolutionFailure: async () => undefined,
    openExternal: async (uri: vscode.Uri) => {
      openCalls.push(uri.toString());
      return true;
    },
    asExternalUri: async (uri: vscode.Uri) => {
      asExternalCalls.push(uri.toString());
      return uri;
    },
    executeCommand: (async (command: string, uri?: vscode.Uri, options?: unknown) => {
      executeCalls.push({
        command,
        uri: uri ? uri.toString() : '',
        options,
      });
      return undefined;
    }) as typeof vscode.commands.executeCommand,
    getOpenLocation: (): BoardOpenLocation => 'external',
    showErrorMessage: async (message: string) => {
      errorCalls.push(message);
      return undefined;
    },
    showInformationMessage: async (message: string) => {
      infoCalls.push(message);
      return undefined;
    },
    showQuickPick: (async () => undefined) as typeof vscode.window.showQuickPick,
    onDidChangeWorkspaceFolders: workspaceFoldersEmitter.event,
    spawn: (() => makeChildProcess()) as unknown as typeof import('node:child_process').spawn,
    extractBoardServeURL: (value: string) => {
      const match = value.match(/https?:\/\/[^\s]+/);
      return match ? match[0] : null;
    },
    ...overrides,
  };

  return {
    deps,
    output,
    openCalls,
    errorCalls,
    infoCalls,
    executeCalls,
    asExternalCalls,
    workspaceFoldersEmitter,
  };
}

suite('Extension activation', () => {
  teardown(() => {
    resetBoardCommandStateForTests();
  });

  test('extension is present and activates', async () => {
    const ext = vscode.extensions.getExtension('odrin.rhizome-mcp');
    assert.ok(ext, 'extension should be discoverable');
    await ext?.activate();
    assert.ok(ext?.isActive);
  });

  test('registers the rhizome-mcp.init, rhizome-mcp.showBoard, and rhizome-mcp.stopBoard commands', async () => {
    const ext = vscode.extensions.getExtension('odrin.rhizome-mcp');
    await ext?.activate();

    const commands = await vscode.commands.getCommands(true);
    assert.ok(commands.includes('rhizome-mcp.init'), 'expected rhizome-mcp.init to be registered');
    assert.ok(commands.includes('rhizome-mcp.showBoard'), 'expected rhizome-mcp.showBoard to be registered');
    assert.ok(commands.includes('rhizome-mcp.stopBoard'), 'expected rhizome-mcp.stopBoard to be registered');
  });

  test('board reuses live per-folder server across consecutive showBoard calls', async () => {
    const child = makeChildProcess();
    let spawnCount = 0;
    const { deps, openCalls, errorCalls } = makeDeps({
      spawn: (() => {
        spawnCount += 1;
        return child as never;
      }) as unknown as typeof import('node:child_process').spawn,
    });

    const controller = createBoardCommandController(deps);

    const firstOpen = controller.showBoard();
    await flushAsync();
    child.stdout.emit('data', 'http://127.0.0.1:4321/\n');
    await firstOpen;

    await controller.showBoard();

    assert.strictEqual(spawnCount, 1, 'second showBoard should reuse the existing process');
    assert.strictEqual(child.killed, false, 'reused process should stay alive');
    assert.deepStrictEqual(openCalls, ['http://127.0.0.1:4321/', 'http://127.0.0.1:4321/']);
    assert.deepStrictEqual(errorCalls, []);
    controller.dispose();
  });

  test('board overlapping same-folder startup invocations await the same in-flight ready and spawn once', async () => {
    const child = makeChildProcess();
    let spawnCount = 0;
    const { deps, openCalls, errorCalls } = makeDeps({
      spawn: (() => {
        spawnCount += 1;
        return child as never;
      }) as unknown as typeof import('node:child_process').spawn,
    });

    const controller = createBoardCommandController(deps);

    const firstStart = controller.showBoard();
    await flushAsync();
    const secondStart = controller.showBoard();
    await flushAsync();

    assert.strictEqual(spawnCount, 1, 'overlapping invocations for one folder must spawn only once');
    assert.strictEqual(child.killed, false);

    child.stdout.emit('data', 'http://127.0.0.1:4321/\n');
    await Promise.all([firstStart, secondStart]);

    assert.deepStrictEqual(openCalls, ['http://127.0.0.1:4321/', 'http://127.0.0.1:4321/']);
    assert.deepStrictEqual(errorCalls, []);
    controller.dispose();
  });

  test('board recovers after server crash/exit and spawns fresh on next showBoard', async () => {
    const firstChild = makeChildProcess();
    const secondChild = makeChildProcess();
    const queue = [firstChild, secondChild];
    let spawnCount = 0;
    const { deps, openCalls, errorCalls } = makeDeps({
      spawn: (() => {
        spawnCount += 1;
        return (queue.shift() ?? secondChild) as never;
      }) as unknown as typeof import('node:child_process').spawn,
    });

    const controller = createBoardCommandController(deps);

    const firstOpen = controller.showBoard();
    await flushAsync();
    firstChild.stdout.emit('data', 'http://127.0.0.1:4321/\n');
    await firstOpen;
    assert.strictEqual(controller.getRunningBoardCount(), 1);

    firstChild.emit('close', 1);
    assert.strictEqual(controller.getRunningBoardCount(), 0);

    const secondOpen = controller.showBoard();
    await flushAsync();
    secondChild.stdout.emit('data', 'http://127.0.0.1:5432/\n');
    await secondOpen;

    assert.strictEqual(spawnCount, 2);
    assert.deepStrictEqual(openCalls, ['http://127.0.0.1:4321/', 'http://127.0.0.1:5432/']);
    assert.deepStrictEqual(errorCalls, []);
    controller.dispose();
  });

  test('board isolates processes per workspace folder and cleans up removed folders', async () => {
    const folderA = makeWorkspaceFolder('/workspace-a', 'repo-a');
    const folderB = makeWorkspaceFolder('/workspace-b', 'repo-b');
    const childA = makeChildProcess();
    const childB = makeChildProcess();
    let currentFolder = folderA;
    const childrenByCwd = new Map([
      [folderA.uri.fsPath, childA],
      [folderB.uri.fsPath, childB],
    ]);

    const { deps, openCalls, workspaceFoldersEmitter } = makeDeps({
      resolveTargetWorkspaceFolder: async () => ({
        kind: 'folder',
        folder: currentFolder,
      }),
      spawn: ((_bin: string, _args: readonly string[], options?: { cwd?: string }) => {
        return (childrenByCwd.get(options?.cwd ?? '') ?? childA) as never;
      }) as unknown as typeof import('node:child_process').spawn,
    });

    const controller = createBoardCommandController(deps);

    const openA = controller.showBoard();
    await flushAsync();
    childA.stdout.emit('data', 'http://127.0.0.1:4101/\n');
    await openA;

    currentFolder = folderB;
    const openB = controller.showBoard();
    await flushAsync();
    childB.stdout.emit('data', 'http://127.0.0.1:4102/\n');
    await openB;

    assert.strictEqual(controller.getRunningBoardCount(), 2);
    assert.deepStrictEqual(openCalls, ['http://127.0.0.1:4101/', 'http://127.0.0.1:4102/']);

    workspaceFoldersEmitter.fire({ added: [], removed: [folderA] });
    assert.strictEqual(childA.killed, true);
    assert.strictEqual(childB.killed, false);
    assert.strictEqual(controller.getRunningBoardCount(), 1);

    controller.dispose();
    workspaceFoldersEmitter.dispose();
    assert.strictEqual(childB.killed, true);
  });

  test('board transforms loopback URI via asExternalUri and supports Simple Browser openLocation with fallback', async () => {
    const child = makeChildProcess();
    let openLocation: BoardOpenLocation = 'external';
    let shouldFailSimpleBrowser = false;

    const { deps, openCalls, executeCalls, asExternalCalls, output } = makeDeps({
      getOpenLocation: () => openLocation,
      asExternalUri: async (uri: vscode.Uri) => {
        asExternalCalls.push(uri.toString());
        return vscode.Uri.parse('https://forwarded.example.test/board');
      },
      executeCommand: (async (command: string, uri?: vscode.Uri, options?: unknown) => {
        if (shouldFailSimpleBrowser) {
          throw new Error('simpleBrowser unavailable');
        }
        executeCalls.push({
          command,
          uri: uri ? uri.toString() : '',
          options,
        });
        return undefined;
      }) as typeof vscode.commands.executeCommand,
      spawn: (() => child) as unknown as typeof import('node:child_process').spawn,
    });

    const controller = createBoardCommandController(deps);

    const openExternalPromise = controller.showBoard();
    await flushAsync();
    child.stdout.emit('data', 'http://127.0.0.1:4321/\n');
    await openExternalPromise;

    assert.deepStrictEqual(asExternalCalls, ['http://127.0.0.1:4321/']);
    assert.deepStrictEqual(openCalls, ['https://forwarded.example.test/board']);

    openLocation = 'beside';
    await controller.showBoard();
    assert.strictEqual(executeCalls.length, 1);
    assert.strictEqual(executeCalls[0].command, 'simpleBrowser.api.open');
    assert.strictEqual(executeCalls[0].uri, 'https://forwarded.example.test/board');
    assert.deepStrictEqual(executeCalls[0].options, { viewColumn: vscode.ViewColumn.Beside });

    openLocation = 'active';
    await controller.showBoard();
    assert.strictEqual(executeCalls.length, 2);
    assert.deepStrictEqual(executeCalls[1].options, { viewColumn: vscode.ViewColumn.Active });

    shouldFailSimpleBrowser = true;
    await controller.showBoard();
    assert.strictEqual(openCalls.length, 2);
    assert.ok(output.lines.some((line) => line.includes('[warn]') && line.includes('Simple Browser')));

    controller.dispose();
  });

  test('stopBoard handles 0, 1, and >1 running servers cleanly', async () => {
    const folderA = makeWorkspaceFolder('/workspace-a', 'repo-a');
    const folderB = makeWorkspaceFolder('/workspace-b', 'repo-b');
    const childA = makeChildProcess();
    const childB = makeChildProcess();
    let currentFolder = folderA;
    let pickBehavior: 'cancel' | 'first' | 'all' = 'cancel';

    const { deps, infoCalls } = makeDeps({
      resolveTargetWorkspaceFolder: async () => ({
        kind: 'folder',
        folder: currentFolder,
      }),
      spawn: ((_bin: string, _args: readonly string[], options?: { cwd?: string }) => {
        return (options?.cwd === folderB.uri.fsPath ? childB : childA) as never;
      }) as unknown as typeof import('node:child_process').spawn,
      showQuickPick: (async (items: readonly vscode.QuickPickItem[]) => {
        if (pickBehavior === 'cancel') {
          return undefined;
        }
        if (pickBehavior === 'first') {
          return items[0];
        }
        return items[items.length - 1];
      }) as unknown as typeof vscode.window.showQuickPick,
    });

    const controller = createBoardCommandController(deps);

    await controller.stopBoard();
    assert.deepStrictEqual(infoCalls, ['No Rhizome status board server is currently running.']);

    const openA = controller.showBoard();
    await flushAsync();
    childA.stdout.emit('data', 'http://127.0.0.1:4101/\n');
    await openA;

    await controller.stopBoard();
    assert.strictEqual(childA.killed, true);
    assert.strictEqual(controller.getRunningBoardCount(), 0);
    assert.strictEqual(infoCalls[1], 'Stopped Rhizome status board for repo-a.');

    const childA2 = makeChildProcess();
    const queue = [childA2, childB];
    const multiController = createBoardCommandController({
      ...deps,
      spawn: (() => (queue.shift() ?? childB) as never) as unknown as typeof import('node:child_process').spawn,
    });

    currentFolder = folderA;
    const openA2 = multiController.showBoard();
    await flushAsync();
    childA2.stdout.emit('data', 'http://127.0.0.1:4201/\n');
    await openA2;

    currentFolder = folderB;
    const openB = multiController.showBoard();
    await flushAsync();
    childB.stdout.emit('data', 'http://127.0.0.1:4202/\n');
    await openB;

    pickBehavior = 'cancel';
    await multiController.stopBoard();
    assert.strictEqual(multiController.getRunningBoardCount(), 2);

    pickBehavior = 'first';
    await multiController.stopBoard();
    assert.strictEqual(childA2.killed, true);
    assert.strictEqual(childB.killed, false);
    assert.strictEqual(multiController.getRunningBoardCount(), 1);

    multiController.dispose();
    controller.dispose();
  });

  test('ISSUE-370: cancelling folder picker leaves running servers untouched', async () => {
    const child = makeChildProcess();
    let targetResult: Awaited<ReturnType<ShowBoardCommandDeps['resolveTargetWorkspaceFolder']>> = {
      kind: 'folder',
      folder: makeWorkspaceFolder(),
    };
    const { deps, errorCalls } = makeDeps({
      resolveTargetWorkspaceFolder: async () => targetResult,
      spawn: (() => child) as unknown as typeof import('node:child_process').spawn,
    });

    const controller = createBoardCommandController(deps);

    const openPromise = controller.showBoard();
    await flushAsync();
    child.stdout.emit('data', 'http://127.0.0.1:4321/\n');
    await openPromise;

    targetResult = { kind: 'cancelled' };
    await controller.showBoard();

    assert.strictEqual(child.killed, false);
    assert.strictEqual(controller.getRunningBoardCount(), 1);
    assert.deepStrictEqual(errorCalls, ['Select a workspace folder to view the Rhizome status board.']);
    controller.dispose();
  });

  test('board dispose during startup terminates the child and ignores late URL/error events', async () => {
    const child = makeChildProcess();
    const { deps, openCalls, errorCalls } = makeDeps({
      spawn: (() => child) as unknown as typeof import('node:child_process').spawn,
    });

    const controller = createBoardCommandController(deps);

    const running = controller.showBoard();
    await flushAsync();
    controller.dispose();

    assert.strictEqual(child.killed, true, 'startup child should be terminated during disposal');

    child.stdout.emit('data', 'http://127.0.0.1:5678/\n');
    child.emit('error', new Error('late disposal error'));

    await running;
    assert.deepStrictEqual(openCalls, []);
    assert.deepStrictEqual(errorCalls, []);
  });

  test('board normal startup opens the URL and remains owned until disposal', async () => {
    const child = makeChildProcess();
    const { deps, openCalls, errorCalls } = makeDeps({
      spawn: (() => child) as unknown as typeof import('node:child_process').spawn,
    });

    const controller = createBoardCommandController(deps);

    const showPromise = controller.showBoard();
    await flushAsync();
    child.stdout.emit('data', 'http://127.0.0.1:4242/\n');
    await showPromise;

    assert.deepStrictEqual(openCalls, ['http://127.0.0.1:4242/']);
    assert.strictEqual(child.killed, false);
    controller.dispose();
    assert.strictEqual(child.killed, true);
    assert.deepStrictEqual(errorCalls, []);
  });

  test('board synchronous spawn failure still shows the standard user-visible error text', async () => {
    const { deps, errorCalls, output } = makeDeps({
      spawn: (() => {
        throw new Error('startup boom');
      }) as unknown as typeof import('node:child_process').spawn,
    });

    const controller = createBoardCommandController(deps);

    await controller.showBoard();

    assert.ok(errorCalls.includes('Failed to run rhizome-mcp board. See the "Rhizome MCP" output channel for details.'));
    assert.ok(output.lines.some((line) => line.includes('startup boom')));
  });

  test('board genuine startup failure still shows the standard user-visible error text', async () => {
    const child = makeChildProcess();
    const { deps, errorCalls, output } = makeDeps({
      spawn: (() => child) as unknown as typeof import('node:child_process').spawn,
    });

    const controller = createBoardCommandController(deps);

    const showPromise = controller.showBoard();
    await flushAsync();
    child.emit('error', new Error('startup boom'));
    await showPromise.catch(() => undefined);

    assert.ok(errorCalls.includes('Failed to run rhizome-mcp board. See the "Rhizome MCP" output channel for details.'));
    assert.ok(output.lines.some((line) => line.includes('startup boom')));
  });
});
