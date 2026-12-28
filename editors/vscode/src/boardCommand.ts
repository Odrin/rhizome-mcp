/**
 * Thin `vscode`-facing glue registering the `rhizome-mcp.showBoard`
 * ("Rhizome: Open Status Board") and `rhizome-mcp.stopBoard`
 * ("Rhizome: Stop Status Board") commands: resolves the target workspace
 * folder (see `./workspaceTarget.ts`), reuses one live
 * `<binary> board --serve --http-address 127.0.0.1:0` child process per
 * workspace folder, resolves loopback URLs through `vscode.env.asExternalUri`,
 * and opens the board either externally or in VS Code's Simple Browser.
 */

import { spawn, type ChildProcess } from 'node:child_process';
import * as path from 'node:path';
import * as vscode from 'vscode';
import { getLastResolution, getOutputChannel, showResolutionFailure } from './activation';
import { extractBoardServeURL } from './commandTarget';
import { resolveTargetWorkspaceFolder } from './workspaceTarget';

export type BoardOpenLocation = 'external' | 'beside' | 'active';

interface BoardProcessState {
  folderKey: string;
  folderName: string;
  child: ChildProcess;
  url: string | null;
  disposed: boolean;
  exited: boolean;
  errorReported: boolean;
  ready: Promise<void>;
}

export interface ShowBoardCommandDeps {
  resolveTargetWorkspaceFolder: typeof resolveTargetWorkspaceFolder;
  getLastResolution: typeof getLastResolution;
  getOutputChannel: typeof getOutputChannel;
  showResolutionFailure: typeof showResolutionFailure;
  openExternal: typeof vscode.env.openExternal;
  asExternalUri: typeof vscode.env.asExternalUri;
  executeCommand: typeof vscode.commands.executeCommand;
  getOpenLocation: () => BoardOpenLocation;
  showErrorMessage: typeof vscode.window.showErrorMessage;
  showInformationMessage: typeof vscode.window.showInformationMessage;
  showQuickPick: typeof vscode.window.showQuickPick;
  onDidChangeWorkspaceFolders?: typeof vscode.workspace.onDidChangeWorkspaceFolders;
  spawn: typeof spawn;
  extractBoardServeURL: typeof extractBoardServeURL;
}

export interface BoardCommandController {
  showBoard: () => Promise<void>;
  stopBoard: () => Promise<void>;
  getRunningBoardCount: () => number;
  onDidChangeRunningBoards: (listener: (count: number) => void) => vscode.Disposable;
  dispose: () => void;
}

/** Normalizes the `rhizome.board.openLocation` setting, falling back to `'external'` for missing or invalid values. */
export function normalizeBoardOpenLocation(raw: unknown): BoardOpenLocation {
  if (raw === 'external' || raw === 'beside' || raw === 'active') {
    return raw;
  }
  return 'external';
}

/** Computes a stable map key for a workspace folder. */
export function workspaceFolderKey(folder: {
  uri: { scheme: string; fsPath: string; toString(): string };
}): string {
  return folder.uri.scheme === 'file' ? path.resolve(folder.uri.fsPath) : folder.uri.toString();
}

function isLiveBoardState(state: BoardProcessState | undefined): state is BoardProcessState {
  return state !== undefined && !state.disposed && !state.exited && !state.child.killed;
}

/** Runs `<binaryPath> board --serve --http-address 127.0.0.1:0` in `cwd`, streaming stderr and the canonical URL line from stdout into `outputChannel`. */
function runBoardProcess(
  binaryPath: string,
  cwd: string,
  folderKey: string,
  folderName: string,
  outputChannel: vscode.OutputChannel,
  deps: ShowBoardCommandDeps,
  onProcessExit: (state: BoardProcessState) => void,
): BoardProcessState {
  const child = deps.spawn(binaryPath, ['board', '--serve', '--http-address', '127.0.0.1:0'], {
    cwd,
    shell: false,
  });
  const state: BoardProcessState = {
    folderKey,
    folderName,
    child,
    url: null,
    disposed: false,
    exited: false,
    errorReported: false,
    ready: Promise.resolve(),
  };

  let bufferedLine = '';
  let settled = false;

  state.ready = new Promise<void>((resolve, reject) => {
    const resolveOnce = (): void => {
      if (settled) {
        return;
      }
      settled = true;
      resolve();
    };

    const rejectOnce = (message: string): void => {
      if (settled) {
        return;
      }
      settled = true;
      reject(new Error(message));
    };

    const isActive = (): boolean => !state.disposed && !state.exited;

    child.stdout?.on('data', (chunk: Buffer | string) => {
      if (!isActive()) {
        return;
      }

      const text = chunk.toString();
      const parts = `${bufferedLine}${text}`.split(/\r?\n/);
      bufferedLine = parts.pop() ?? '';

      for (const line of parts) {
        const trimmedLine = line.trim();
        if (trimmedLine === '') {
          continue;
        }
        if (state.url === null) {
          const url = deps.extractBoardServeURL(trimmedLine);
          if (url !== null) {
            state.url = url;
            resolveOnce();
            continue;
          }
        }
        outputChannel.appendLine(trimmedLine);
      }
    });

    child.stderr?.on('data', (chunk: Buffer | string) => {
      if (!isActive()) {
        return;
      }
      outputChannel.append(chunk.toString());
    });

    child.once('error', (err) => {
      state.exited = true;
      onProcessExit(state);
      if (state.disposed) {
        resolveOnce();
        return;
      }
      rejectOnce(err.message);
    });

    child.once('close', (code) => {
      if (!state.disposed && bufferedLine !== '') {
        const trimmedLine = bufferedLine.trim();
        bufferedLine = '';
        if (state.url === null && trimmedLine !== '') {
          const url = deps.extractBoardServeURL(trimmedLine);
          if (url !== null) {
            state.url = url;
          } else {
            outputChannel.appendLine(trimmedLine);
          }
        } else if (trimmedLine !== '') {
          outputChannel.appendLine(trimmedLine);
        }
      }

      state.exited = true;
      onProcessExit(state);

      if (state.disposed) {
        resolveOnce();
        return;
      }

      if (state.url === null) {
        rejectOnce(`board process exited before reporting a startup URL (code ${code ?? 'null'})`);
        return;
      }

      resolveOnce();
    });
  });

  return state;
}

async function openBoardUrl(
  url: string,
  deps: ShowBoardCommandDeps,
  outputChannel: vscode.OutputChannel,
): Promise<void> {
  const externalUri = await deps.asExternalUri(vscode.Uri.parse(url));
  const location = normalizeBoardOpenLocation(deps.getOpenLocation());

  if (location === 'external') {
    await deps.openExternal(externalUri);
    return;
  }

  const viewColumn = location === 'beside' ? vscode.ViewColumn.Beside : vscode.ViewColumn.Active;
  try {
    await deps.executeCommand('simpleBrowser.api.open', externalUri, { viewColumn });
  } catch (err) {
    const message = err instanceof Error ? err.message : String(err);
    outputChannel.appendLine(
      `[warn] Failed to open Simple Browser (${message}); falling back to external browser.`,
    );
    await deps.openExternal(externalUri);
  }
}

export function createBoardCommandController(deps: ShowBoardCommandDeps): BoardCommandController {
  const processes = new Map<string, BoardProcessState>();
  const runningBoardListeners = new Set<(count: number) => void>();
  let disposed = false;
  let lastNotifiedCount = 0;

  const getRunningBoardCount = (): number => {
    let count = 0;
    for (const state of processes.values()) {
      if (isLiveBoardState(state)) {
        count += 1;
      }
    }
    return count;
  };

  const notifyRunningBoardsChanged = (): void => {
    const count = getRunningBoardCount();
    if (count === lastNotifiedCount) {
      return;
    }
    lastNotifiedCount = count;
    for (const listener of runningBoardListeners) {
      listener(count);
    }
  };

  const terminateState = (state: BoardProcessState): boolean => {
    const wasCurrent = processes.get(state.folderKey) === state;
    if (wasCurrent) {
      processes.delete(state.folderKey);
    }
    const wasLive = isLiveBoardState(state);
    state.disposed = true;
    if (!state.child.killed) {
      state.child.kill('SIGTERM');
    }
    return wasCurrent || wasLive;
  };

  const onProcessExit = (state: BoardProcessState): void => {
    if (processes.get(state.folderKey) === state) {
      processes.delete(state.folderKey);
    }
    notifyRunningBoardsChanged();
  };

  const workspaceFoldersSubscription = deps.onDidChangeWorkspaceFolders?.((event) => {
    let changed = false;
    for (const removedFolder of event.removed) {
      const key = workspaceFolderKey(removedFolder);
      const state = processes.get(key);
      if (state !== undefined && terminateState(state)) {
        changed = true;
      }
    }
    if (changed) {
      notifyRunningBoardsChanged();
    }
  });

  const onDidChangeRunningBoards = (listener: (count: number) => void): vscode.Disposable => {
    runningBoardListeners.add(listener);
    return {
      dispose: (): void => {
        runningBoardListeners.delete(listener);
      },
    };
  };

  const reportStartupFailure = async (
    state: BoardProcessState | undefined,
    err: unknown,
    outputChannel: vscode.OutputChannel,
  ): Promise<void> => {
    if (state !== undefined) {
      if (state.errorReported) {
        return;
      }
      state.errorReported = true;
    }
    const message = err instanceof Error ? err.message : String(err);
    outputChannel.appendLine(`[error] failed to run "rhizome-mcp board --serve": ${message}`);
    await deps.showErrorMessage('Failed to run rhizome-mcp board. See the "Rhizome MCP" output channel for details.');
  };

  const showBoard = async (): Promise<void> => {
    // ISSUE-370: ALWAYS resolve the target workspace folder first before looking up,
    // reusing, spawning, or stopping any process.
    const target = await deps.resolveTargetWorkspaceFolder();

    if (disposed) {
      return;
    }

    if (target.kind === 'no-folders-open') {
      await deps.showErrorMessage('Open a folder first to view the Rhizome status board.');
      return;
    }
    if (target.kind === 'cancelled') {
      await deps.showErrorMessage('Select a workspace folder to view the Rhizome status board.');
      return;
    }

    const folder = target.folder;
    const folderKey = workspaceFolderKey(folder);
    const outputChannel = deps.getOutputChannel();

    const existing = processes.get(folderKey);
    if (existing !== undefined) {
      if (isLiveBoardState(existing)) {
        if (existing.url !== null) {
          await openBoardUrl(existing.url, deps, outputChannel);
          return;
        }

        try {
          await existing.ready;
        } catch (err) {
          if (processes.get(folderKey) === existing) {
            processes.delete(folderKey);
            notifyRunningBoardsChanged();
          }
          if (!disposed && !existing.disposed) {
            await reportStartupFailure(existing, err, outputChannel);
          }
          return;
        }

        if (disposed || processes.get(folderKey) !== existing || !isLiveBoardState(existing) || existing.url === null) {
          return;
        }
        await openBoardUrl(existing.url, deps, outputChannel);
        return;
      }

      processes.delete(folderKey);
      notifyRunningBoardsChanged();
    }

    const resolution = deps.getLastResolution();
    if (!resolution || resolution.binaryPath === null) {
      await deps.showResolutionFailure();
      return;
    }

    outputChannel.appendLine(`[info] Running "rhizome-mcp board --serve" in ${folder.uri.fsPath}`);

    let state: BoardProcessState | undefined;
    try {
      state = runBoardProcess(
        resolution.binaryPath,
        folder.uri.fsPath,
        folderKey,
        folder.name,
        outputChannel,
        deps,
        onProcessExit,
      );
      processes.set(folderKey, state);
      notifyRunningBoardsChanged();

      await state.ready;
      if (disposed || processes.get(folderKey) !== state || !isLiveBoardState(state) || state.url === null) {
        return;
      }
      await openBoardUrl(state.url, deps, outputChannel);
    } catch (err) {
      if (disposed || state?.disposed) {
        return;
      }
      if (state !== undefined) {
        terminateState(state);
        notifyRunningBoardsChanged();
      }
      await reportStartupFailure(state, err, outputChannel);
    }
  };

  const stopBoard = async (): Promise<void> => {
    const running: BoardProcessState[] = [];
    for (const state of processes.values()) {
      if (isLiveBoardState(state)) {
        running.push(state);
      }
    }

    if (running.length === 0) {
      await deps.showInformationMessage('No Rhizome status board server is currently running.');
      return;
    }

    if (running.length === 1) {
      const entry = running[0];
      terminateState(entry);
      notifyRunningBoardsChanged();
      await deps.showInformationMessage(`Stopped Rhizome status board for ${entry.folderName}.`);
      return;
    }

    type StopPickItem = vscode.QuickPickItem &
      ({ action: 'single'; entry: BoardProcessState } | { action: 'all' });

    const items: StopPickItem[] = [
      ...running.map((entry) => ({
        label: entry.folderName,
        description: entry.url ?? undefined,
        action: 'single' as const,
        entry,
      })),
      {
        label: 'Stop all running status boards',
        action: 'all' as const,
      },
    ];

    const picked = await deps.showQuickPick(items, {
      placeHolder: 'Select a Rhizome status board server to stop',
    });
    if (!picked) {
      return;
    }

    if (picked.action === 'all') {
      for (const entry of running) {
        terminateState(entry);
      }
      notifyRunningBoardsChanged();
      await deps.showInformationMessage('Stopped all running Rhizome status boards.');
      return;
    }

    terminateState(picked.entry);
    notifyRunningBoardsChanged();
    await deps.showInformationMessage(`Stopped Rhizome status board for ${picked.entry.folderName}.`);
  };

  const dispose = (): void => {
    if (disposed) {
      return;
    }
    disposed = true;
    workspaceFoldersSubscription?.dispose();
    for (const state of processes.values()) {
      state.disposed = true;
      if (!state.child.killed) {
        state.child.kill('SIGTERM');
      }
    }
    processes.clear();
    notifyRunningBoardsChanged();
  };

  return {
    showBoard,
    stopBoard,
    getRunningBoardCount,
    onDidChangeRunningBoards,
    dispose,
  };
}

const defaultRunningBoardListeners = new Set<(count: number) => void>();
let defaultController: BoardCommandController | undefined;
let defaultControllerListenerSubscription: vscode.Disposable | undefined;

function createDefaultBoardDeps(): ShowBoardCommandDeps {
  return {
    resolveTargetWorkspaceFolder,
    getLastResolution,
    getOutputChannel,
    showResolutionFailure,
    openExternal: vscode.env.openExternal,
    asExternalUri: vscode.env.asExternalUri,
    executeCommand: vscode.commands.executeCommand,
    getOpenLocation: () =>
      normalizeBoardOpenLocation(
        vscode.workspace.getConfiguration('rhizome').get<string>('board.openLocation'),
      ),
    showErrorMessage: vscode.window.showErrorMessage,
    showInformationMessage: vscode.window.showInformationMessage,
    showQuickPick: vscode.window.showQuickPick,
    onDidChangeWorkspaceFolders: vscode.workspace.onDidChangeWorkspaceFolders,
    spawn,
    extractBoardServeURL,
  };
}

function ensureDefaultController(): BoardCommandController {
  if (defaultController === undefined) {
    defaultController = createBoardCommandController(createDefaultBoardDeps());
    defaultControllerListenerSubscription = defaultController.onDidChangeRunningBoards((count) => {
      for (const listener of defaultRunningBoardListeners) {
        listener(count);
      }
    });
  }
  return defaultController;
}

export function getRunningBoardCount(): number {
  return defaultController?.getRunningBoardCount() ?? 0;
}

export function onDidChangeRunningBoards(listener: (count: number) => void): vscode.Disposable {
  ensureDefaultController();
  defaultRunningBoardListeners.add(listener);
  return {
    dispose: (): void => {
      defaultRunningBoardListeners.delete(listener);
    },
  };
}

/** Registers the `rhizome-mcp.showBoard` command. */
export function registerShowBoardCommand(): vscode.Disposable {
  const controller = ensureDefaultController();
  return vscode.commands.registerCommand('rhizome-mcp.showBoard', async () => {
    await controller.showBoard();
  });
}

/** Registers the `rhizome-mcp.stopBoard` command. */
export function registerStopBoardCommand(): vscode.Disposable {
  const controller = ensureDefaultController();
  return vscode.commands.registerCommand('rhizome-mcp.stopBoard', async () => {
    await controller.stopBoard();
  });
}

/** Registers both `rhizome-mcp.showBoard` and `rhizome-mcp.stopBoard` commands. */
export function registerBoardCommands(): vscode.Disposable {
  const showDisposable = registerShowBoardCommand();
  const stopDisposable = registerStopBoardCommand();
  return vscode.Disposable.from(showDisposable, stopDisposable);
}

export function disposeBoardProcess(): void {
  defaultController?.dispose();
  defaultControllerListenerSubscription?.dispose();
  defaultControllerListenerSubscription = undefined;
  defaultController = undefined;
}

export function resetBoardCommandStateForTests(): void {
  disposeBoardProcess();
  defaultRunningBoardListeners.clear();
}
