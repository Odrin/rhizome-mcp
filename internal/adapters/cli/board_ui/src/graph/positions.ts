import type { NodePositionOffset } from "./layout";

export const GRAPH_POSITIONS_STORAGE_PREFIX = "rhizome.board.graphPositions.v1.";
const MAX_STORED_NODES = 500;
const MAX_OFFSET = 100000;
const FORBIDDEN_KEYS = new Set(["__proto__", "constructor", "prototype"]);

export type StorageLike = Pick<Storage, "getItem" | "setItem" | "removeItem">;

export function normalizeGraphPositionScopeKey(
  scopeKey: string | null | undefined,
): string {
  const trimmed = typeof scopeKey === "string" ? scopeKey.trim() : "";
  if (!trimmed) {
    return "all";
  }

  const params = new URLSearchParams(trimmed);
  const rawEpic = params.get("epic")?.trim() ?? "";
  const rawRoot = params.get("root")?.trim() ?? "";
  const rawIssue = params.get("issue")?.trim() ?? "";
  let base = "all";
  if (rawEpic) {
    base = `epic:${rawEpic.toUpperCase()}`;
  } else if (rawRoot) {
    base = `root:${rawRoot.toUpperCase()}`;
  } else if (rawIssue) {
    base = `issue:${rawIssue.toUpperCase()}`;
  }

  const parts = [base];
  if (rawRoot && !rawEpic) {
    const rawDepth = params.get("depth")?.trim() ?? "";
    if (/^\d+$/.test(rawDepth)) {
      parts.push(`depth=${rawDepth}`);
    }
  }

  const rawTerminal = params.get("include_terminal")?.trim().toLowerCase() ?? "";
  if (rawTerminal === "true" || rawTerminal === "1") {
    parts.push("terminal=1");
  }

  const rawHierarchy = params.get("include_hierarchy")?.trim().toLowerCase() ?? "";
  if (rawHierarchy === "false" || rawHierarchy === "0") {
    parts.push("hierarchy=0");
  }

  const relationTypes = Array.from(
    new Set(
      params
        .getAll("relation_type")
        .map((v) => v.trim().toLowerCase())
        .filter(Boolean),
    ),
  ).sort();
  if (relationTypes.length > 0) {
    parts.push(`rel=${relationTypes.join(",")}`);
  }

  return parts.join("&");
}

export function graphPositionsStorageKey(
  projectId: string,
  scopeKey?: string | null,
): string {
  return `${GRAPH_POSITIONS_STORAGE_PREFIX}${encodeURIComponent(projectId.trim())}::${normalizeGraphPositionScopeKey(scopeKey)}`;
}

function clampOffset(value: number): number {
  const clamped = Math.max(-MAX_OFFSET, Math.min(MAX_OFFSET, value));
  return Math.round(clamped * 100) / 100;
}

export function sanitizeNodePositionOverrides(
  value: unknown,
  validNodeIds?: ReadonlySet<string>,
): Record<string, NodePositionOffset> {
  if (!value || typeof value !== "object" || Array.isArray(value)) {
    return {};
  }
  const result: Record<string, NodePositionOffset> = {};
  let count = 0;
  for (const [id, entry] of Object.entries(value as Record<string, unknown>)) {
    if (count >= MAX_STORED_NODES) break;
    if (!id || FORBIDDEN_KEYS.has(id)) continue;
    if (validNodeIds && !validNodeIds.has(id)) continue;
    if (!entry || typeof entry !== "object" || Array.isArray(entry)) continue;
    const rawDx = (entry as Record<string, unknown>).dx;
    const rawDy = (entry as Record<string, unknown>).dy;
    if (typeof rawDx !== "number" || typeof rawDy !== "number") continue;
    if (!Number.isFinite(rawDx) || !Number.isFinite(rawDy)) continue;
    const dx = clampOffset(rawDx);
    const dy = clampOffset(rawDy);
    if (dx === 0 && dy === 0) continue;
    result[id] = { dx, dy };
    count += 1;
  }
  return result;
}

function resolveStorage(storage?: StorageLike | null): StorageLike | null {
  if (storage !== undefined) {
    return storage;
  }
  try {
    if (typeof window === "undefined") return null;
    const ls = window.localStorage;
    if (!ls) return null;
    return ls;
  } catch {
    return null;
  }
}

export function loadGraphPositions(
  projectId: string,
  scopeKey?: string | null,
  validNodeIds?: ReadonlySet<string>,
  storage?: StorageLike | null,
): Record<string, NodePositionOffset> {
  const trimmedProject = typeof projectId === "string" ? projectId.trim() : "";
  if (!trimmedProject) return {};
  const store = resolveStorage(storage);
  if (!store) return {};
  try {
    const raw = store.getItem(graphPositionsStorageKey(trimmedProject, scopeKey));
    if (!raw) return {};
    const parsed: unknown = JSON.parse(raw);
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
      return {};
    }
    const record = parsed as Record<string, unknown>;
    const payload =
      record.v === 1 && "positions" in record ? record.positions : parsed;
    return sanitizeNodePositionOverrides(payload, validNodeIds);
  } catch {
    return {};
  }
}

export function saveGraphPositions(
  projectId: string,
  scopeKey: string | null | undefined,
  overrides: Readonly<Record<string, NodePositionOffset>>,
  storage?: StorageLike | null,
): boolean {
  const trimmedProject = typeof projectId === "string" ? projectId.trim() : "";
  if (!trimmedProject) return false;
  const clean = sanitizeNodePositionOverrides(overrides);
  if (Object.keys(clean).length === 0) {
    return clearGraphPositions(trimmedProject, scopeKey, storage);
  }
  const store = resolveStorage(storage);
  if (!store) return false;
  try {
    store.setItem(
      graphPositionsStorageKey(trimmedProject, scopeKey),
      JSON.stringify({ v: 1, positions: clean }),
    );
    return true;
  } catch {
    return false;
  }
}

export function clearGraphPositions(
  projectId: string,
  scopeKey?: string | null,
  storage?: StorageLike | null,
): boolean {
  const trimmedProject = typeof projectId === "string" ? projectId.trim() : "";
  if (!trimmedProject) return false;
  const store = resolveStorage(storage);
  if (!store) return false;
  try {
    store.removeItem(graphPositionsStorageKey(trimmedProject, scopeKey));
    return true;
  } catch {
    return false;
  }
}
