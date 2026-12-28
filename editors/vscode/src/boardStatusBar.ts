/**
 * Status bar quick-launch button for the Rhizome status board. Visible only
 * when at least one open workspace folder contains `.agent-tracker.json`,
 * updating live when tracker files are created/deleted, workspace folders
 * change, or board server processes start/stop.
 */

import * as fs from 'node:fs';
import * as vscode from 'vscode';
import { getRunningBoardCount, onDidChangeRunningBoards } from './boardCommand';
import { TRACKER_FILENAME, trackerPathFor } from './commandTarget';

export interface BoardStatusBarState {
  visible: boolean;
  text: string;
  tooltip: string;
}

export interface BoardStatusBarController extends vscode.Disposable {
  refresh(): void;
  dispose(): void;
}

export interface BoardStatusBarDeps {
  getRunningBoardCount?: () => number;
  onDidChangeRunningBoards?: (listener: (count: number) => void) => vscode.Disposable;
  existsSync?: (filePath: string) => boolean;
}

/** Pure computation of the status bar item's visibility, text, and tooltip. */
export function computeBoardStatusBarState(
  hasInitializedFolder: boolean,
  runningCount: number,
): BoardStatusBarState {
  if (!hasInitializedFolder) {
    return {
      visible: false,
      text: '$(pulse) Rhizome Board',
      tooltip: 'Open Rhizome Status Board',
    };
  }

  if (runningCount <= 0) {
    return {
      visible: true,
      text: '$(pulse) Rhizome Board',
      tooltip: 'Open Rhizome Status Board',
    };
  }

  return {
    visible: true,
    text: '$(pulse) Rhizome Board (Live)',
    tooltip:
      runningCount === 1
        ? 'Rhizome Status Board server is running — click to open'
        : `${runningCount} Rhizome Status Board servers running — click to open`,
  };
}

/** Creates and wires the Rhizome status board status bar item. */
export function registerBoardStatusBar(deps: BoardStatusBarDeps = {}): BoardStatusBarController {
  const getCount = deps.getRunningBoardCount ?? getRunningBoardCount;
  const subscribeRunning = deps.onDidChangeRunningBoards ?? onDidChangeRunningBoards;
  const existsSync = deps.existsSync ?? fs.existsSync;

  const statusBarItem = vscode.window.createStatusBarItem(vscode.StatusBarAlignment.Left, 100);
  statusBarItem.command = 'rhizome-mcp.showBoard';

  let trackerWatchers: vscode.FileSystemWatcher[] = [];
  let disposed = false;

  const disposeTrackerWatchers = (): void => {
    for (const watcher of trackerWatchers) {
      watcher.dispose();
    }
    trackerWatchers = [];
  };

  const refresh = (): void => {
    if (disposed) {
      return;
    }

    const folders = vscode.workspace.workspaceFolders ?? [];
    const hasInitializedFolder = folders.some((folder) => {
      try {
        return existsSync(trackerPathFor(folder.uri.fsPath));
      } catch {
        return false;
      }
    });

    const state = computeBoardStatusBarState(hasInitializedFolder, getCount());
    statusBarItem.text = state.text;
    statusBarItem.tooltip = state.tooltip;
    if (state.visible) {
      statusBarItem.show();
    } else {
      statusBarItem.hide();
    }
  };

  const rebuildTrackerWatchers = (): void => {
    disposeTrackerWatchers();
    for (const folder of vscode.workspace.workspaceFolders ?? []) {
      const pattern = new vscode.RelativePattern(folder, TRACKER_FILENAME);
      const watcher = vscode.workspace.createFileSystemWatcher(pattern, false, true, false);
      watcher.onDidCreate(() => refresh());
      watcher.onDidDelete(() => refresh());
      trackerWatchers.push(watcher);
    }
  };

  rebuildTrackerWatchers();
  refresh();

  const foldersSubscription = vscode.workspace.onDidChangeWorkspaceFolders(() => {
    rebuildTrackerWatchers();
    refresh();
  });

  const runningBoardsSubscription = subscribeRunning(() => {
    refresh();
  });

  return {
    refresh,
    dispose(): void {
      if (disposed) {
        return;
      }
      disposed = true;
      disposeTrackerWatchers();
      foldersSubscription.dispose();
      runningBoardsSubscription.dispose();
      statusBarItem.dispose();
    },
  };
}
