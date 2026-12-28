import { ref } from "vue";
import {
  buildGraphHash,
  normalizeIssueLookupId,
  parseGraphHash,
} from "../graph/focus";
import { isCanonicalUlid } from "../prompts/types";

export type SavedViewKind = "search" | "graph" | "issues" | "overview";

export interface SavedViewItem {
  id: string;
  name: string;
  path: string;
  kind: SavedViewKind;
  projectId: string | null;
  savedAt: string;
}

const SAVED_VIEWS_PREFIX = "rhizome.board.savedViews.v1.";
const TAB_FALLBACK_KEY = "rhizome.board.savedViews.v1.session-local";
const ACTIVE_PROJECT_SESSION_KEY = "rhizome.board.activeProjectId";
const MAX_VIEW_NAME_LENGTH = 80;

export function savedViewsStorageKey(projectId: string | null): string {
  return projectId ? `${SAVED_VIEWS_PREFIX}${projectId}` : TAB_FALLBACK_KEY;
}

export function resolveActiveProjectId(propProjectId?: string): string | null {
  const candidate = propProjectId?.trim() ?? "";
  if (isCanonicalUlid(candidate)) {
    try {
      if (typeof window !== "undefined" && window.sessionStorage) {
        window.sessionStorage.setItem(ACTIVE_PROJECT_SESSION_KEY, candidate);
      }
    } catch {
      // sessionStorage may be disabled; keep using in-memory prop value.
    }
    return candidate;
  }
  try {
    if (typeof window !== "undefined" && window.sessionStorage) {
      const cached =
        window.sessionStorage.getItem(ACTIVE_PROJECT_SESSION_KEY)?.trim() ?? "";
      if (isCanonicalUlid(cached)) {
        return cached;
      }
    }
  } catch {
    // sessionStorage unavailable.
  }
  return null;
}

export function normalizeSafeBoardPath(raw: string): string | null {
  if (typeof raw !== "string") return null;
  const trimmed = raw.trim();
  if (!trimmed) return null;
  // Reject control chars, backslashes, protocol-relative URLs, and schemes.
  if (
    /[\u0000-\u001f\u007f\\]/.test(trimmed) ||
    trimmed.startsWith("//") ||
    /^[a-zA-Z][a-zA-Z0-9+.-]*:/.test(trimmed)
  ) {
    return null;
  }
  if (!trimmed.startsWith("/")) {
    return null;
  }
  if (trimmed.includes("..")) {
    return null;
  }

  let parsed: URL;
  try {
    parsed = new URL(trimmed, "http://rhizome.local");
  } catch {
    return null;
  }
  if (parsed.origin !== "http://rhizome.local") {
    return null;
  }

  const pathname = parsed.pathname;
  const search = parsed.search;
  const hash = parsed.hash;

  if (pathname === "/search") {
    if (hash) return null;
    return `/search${search}`;
  }

  if (pathname === "/") {
    if (search) return null;
    if (!hash || hash === "#") {
      return "/";
    }
    if (/^#graph(?:\?.*)?$/i.test(hash)) {
      const parsedGraph = parseGraphHash(hash);
      const safeEpic = parsedGraph.epic
        ? normalizeIssueLookupId(parsedGraph.epic)
        : null;
      const safeRoot =
        !safeEpic && parsedGraph.root
          ? normalizeIssueLookupId(parsedGraph.root)
          : null;
      const normalizedHash = buildGraphHash({
        focus: parsedGraph.focus,
        epic: safeEpic,
        root: safeRoot,
        depth: safeEpic ? null : parsedGraph.depth,
        includeTerminal: parsedGraph.includeTerminal,
        includeHierarchy: parsedGraph.includeHierarchy,
        relationTypes: parsedGraph.relationTypes,
      });
      return `/${normalizedHash}`;
    }
    if (/^#issues(?:\?.*)?$/i.test(hash)) {
      const qIdx = hash.indexOf("?");
      if (qIdx < 0) return "/#issues";
      const rawQuery = hash.slice(qIdx + 1);
      return rawQuery ? `/#issues?${rawQuery}` : "/#issues";
    }
    return null;
  }

  return null;
}

export function classifySavedViewKind(path: string): SavedViewKind {
  if (path.startsWith("/search")) return "search";
  if (path.startsWith("/#graph")) return "graph";
  if (path.startsWith("/#issues")) return "issues";
  return "overview";
}

export function currentBoardRelativePath(): string | null {
  if (typeof window === "undefined") return null;
  const raw = `${window.location.pathname}${window.location.search}${window.location.hash}`;
  return normalizeSafeBoardPath(raw);
}

function makeViewId(): string {
  try {
    if (typeof crypto !== "undefined" && typeof crypto.randomUUID === "function") {
      return crypto.randomUUID();
    }
  } catch {
    // Fallback below.
  }
  return `view-${Date.now()}-${Math.random().toString(36).slice(2, 10)}`;
}

function sanitizeStoredItems(
  raw: unknown,
  projectId: string | null,
): SavedViewItem[] {
  if (!Array.isArray(raw)) return [];
  const seenNames = new Set<string>();
  const items: SavedViewItem[] = [];
  for (const entry of raw) {
    if (!entry || typeof entry !== "object" || Array.isArray(entry)) continue;
    const row = entry as Record<string, unknown>;
    const name = typeof row.name === "string" ? row.name.trim() : "";
    const path =
      typeof row.path === "string" ? normalizeSafeBoardPath(row.path) : null;
    if (!name || name.length > MAX_VIEW_NAME_LENGTH || !path) continue;
    const lowerName = name.toLowerCase();
    if (seenNames.has(lowerName)) continue;
    seenNames.add(lowerName);
    items.push({
      id: typeof row.id === "string" && row.id.trim() ? row.id.trim() : makeViewId(),
      name,
      path,
      kind: classifySavedViewKind(path),
      projectId,
      savedAt:
        typeof row.savedAt === "string" && row.savedAt.trim()
          ? row.savedAt
          : new Date().toISOString(),
    });
  }
  return items;
}

export function useSavedViews(getProjectId: () => string | undefined) {
  const views = ref<SavedViewItem[]>([]);
  const storageAvailable = ref(true);
  const effectiveProjectId = ref<string | null>(null);

  function load(): void {
    const projectId = resolveActiveProjectId(getProjectId());
    effectiveProjectId.value = projectId;
    try {
      if (typeof window === "undefined" || !window.localStorage) {
        storageAvailable.value = false;
        return;
      }
      const raw = window.localStorage.getItem(savedViewsStorageKey(projectId));
      storageAvailable.value = true;
      if (!raw) {
        views.value = [];
        return;
      }
      const parsed = JSON.parse(raw) as unknown;
      views.value = sanitizeStoredItems(parsed, projectId);
    } catch {
      storageAvailable.value = false;
    }
  }

  function persist(next: SavedViewItem[]): boolean {
    const projectId = effectiveProjectId.value;
    try {
      if (typeof window === "undefined" || !window.localStorage) {
        storageAvailable.value = false;
        return false;
      }
      window.localStorage.setItem(
        savedViewsStorageKey(projectId),
        JSON.stringify(next),
      );
      storageAvailable.value = true;
      return true;
    } catch {
      storageAvailable.value = false;
      return false;
    }
  }

  function saveView(
    rawName: string,
    rawPath: string,
  ): { ok: true; item: SavedViewItem } | { ok: false; error: string } {
    const name = rawName.trim();
    if (!name) {
      return { ok: false, error: "Enter a name for this view." };
    }
    if (name.length > MAX_VIEW_NAME_LENGTH) {
      return {
        ok: false,
        error: `View name must be ${MAX_VIEW_NAME_LENGTH} characters or fewer.`,
      };
    }
    const safePath = normalizeSafeBoardPath(rawPath);
    if (!safePath) {
      return {
        ok: false,
        error: "Only portable relative board routes (/, /search, /#graph, /#issues) can be saved.",
      };
    }
    if (views.value.some((item) => item.name.toLowerCase() === name.toLowerCase())) {
      return { ok: false, error: `A saved view named "${name}" already exists.` };
    }
    const item: SavedViewItem = {
      id: makeViewId(),
      name,
      path: safePath,
      kind: classifySavedViewKind(safePath),
      projectId: effectiveProjectId.value,
      savedAt: new Date().toISOString(),
    };
    const next = [...views.value, item];
    views.value = next;
    persist(next);
    return { ok: true, item };
  }

  function renameView(
    id: string,
    rawName: string,
  ): { ok: true } | { ok: false; error: string } {
    const name = rawName.trim();
    if (!name) {
      return { ok: false, error: "Enter a new name for this view." };
    }
    if (name.length > MAX_VIEW_NAME_LENGTH) {
      return {
        ok: false,
        error: `View name must be ${MAX_VIEW_NAME_LENGTH} characters or fewer.`,
      };
    }
    const duplicate = views.value.find(
      (item) =>
        item.id !== id && item.name.toLowerCase() === name.toLowerCase(),
    );
    if (duplicate) {
      return { ok: false, error: `A saved view named "${name}" already exists.` };
    }
    const next = views.value.map((item) =>
      item.id === id ? { ...item, name } : item,
    );
    views.value = next;
    persist(next);
    return { ok: true };
  }

  function deleteView(id: string): void {
    const next = views.value.filter((item) => item.id !== id);
    views.value = next;
    persist(next);
  }

  // Strictly read-only load; never writes to storage automatically.
  load();

  return {
    views,
    storageAvailable,
    effectiveProjectId,
    reload: load,
    saveView,
    renameView,
    deleteView,
  };
}
