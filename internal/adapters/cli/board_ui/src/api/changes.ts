export type ChangesCategory =
  | "highlights"
  | "all"
  | "attempt"
  | "blocker"
  | "review";

export interface BoardChangeEventDTO {
  id: number;
  category: string;
  event_type: string;
  issue_id?: string | null;
  issue_display_id?: string | null;
  issue_title?: string | null;
  attempt_id?: string | null;
  summary: string;
  created_at: string;
}

export interface BoardChangesPageDTO {
  events: BoardChangeEventDTO[];
  latest_event_id: number;
  next_event_id: number;
  has_more: boolean;
  cursor_reset: boolean;
}

export class ChangesAPIError extends Error {
  constructor(
    public readonly status: number,
    message: string,
  ) {
    super(message);
    this.name = "ChangesAPIError";
  }
}

const VISIT_CURSOR_PREFIX = "rhizome.board.changes.v1.";

export function visitCursorStorageKey(projectId: string): string {
  return `${VISIT_CURSOR_PREFIX}${projectId.trim()}`;
}

export function readVisitCursor(projectId: string | undefined): {
  value: number | null;
  storageAvailable: boolean;
} {
  const id = projectId?.trim();
  if (!id) {
    return { value: null, storageAvailable: false };
  }
  try {
    if (typeof window === "undefined" || !window.localStorage) {
      return { value: null, storageAvailable: false };
    }
    const raw = window.localStorage.getItem(visitCursorStorageKey(id));
    if (raw === null) {
      return { value: null, storageAvailable: true };
    }
    const parsed = Number.parseInt(raw, 10);
    if (!Number.isSafeInteger(parsed) || parsed < 0 || String(parsed) !== raw.trim()) {
      return { value: null, storageAvailable: true };
    }
    return { value: parsed, storageAvailable: true };
  } catch {
    return { value: null, storageAvailable: false };
  }
}

export function writeVisitCursor(
  projectId: string | undefined,
  eventId: number,
): boolean {
  const id = projectId?.trim();
  if (!id || !Number.isSafeInteger(eventId) || eventId < 0) {
    return false;
  }
  try {
    if (typeof window === "undefined" || !window.localStorage) {
      return false;
    }
    window.localStorage.setItem(visitCursorStorageKey(id), String(eventId));
    return true;
  } catch {
    return false;
  }
}

export function clearVisitCursor(projectId: string | undefined): boolean {
  const id = projectId?.trim();
  if (!id) return false;
  try {
    if (typeof window === "undefined" || !window.localStorage) {
      return false;
    }
    window.localStorage.removeItem(visitCursorStorageKey(id));
    return true;
  } catch {
    return false;
  }
}

function asRecord(value: unknown): Record<string, unknown> | null {
  return value && typeof value === "object" && !Array.isArray(value)
    ? (value as Record<string, unknown>)
    : null;
}

export function decodeChangesPage(value: unknown): BoardChangesPageDTO {
  const root = asRecord(value);
  if (!root || !Array.isArray(root.events)) {
    throw new Error("invalid changes response");
  }
  const events: BoardChangeEventDTO[] = root.events.map((raw) => {
    const row = asRecord(raw);
    if (!row || typeof row.id !== "number" || !Number.isSafeInteger(row.id)) {
      throw new Error("invalid change event");
    }
    return {
      id: row.id,
      category: typeof row.category === "string" ? row.category : "other",
      event_type: typeof row.event_type === "string" ? row.event_type : "",
      issue_id: typeof row.issue_id === "string" ? row.issue_id : null,
      issue_display_id:
        typeof row.issue_display_id === "string" && row.issue_display_id.trim()
          ? row.issue_display_id
          : null,
      issue_title:
        typeof row.issue_title === "string" && row.issue_title.trim()
          ? row.issue_title
          : null,
      attempt_id: typeof row.attempt_id === "string" ? row.attempt_id : null,
      summary: typeof row.summary === "string" ? row.summary : "Project event",
      created_at: typeof row.created_at === "string" ? row.created_at : "",
    };
  });
  return {
    events,
    latest_event_id:
      typeof root.latest_event_id === "number" &&
      Number.isSafeInteger(root.latest_event_id)
        ? root.latest_event_id
        : 0,
    next_event_id:
      typeof root.next_event_id === "number" &&
      Number.isSafeInteger(root.next_event_id)
        ? root.next_event_id
        : 0,
    has_more: root.has_more === true,
    cursor_reset: root.cursor_reset === true,
  };
}

export async function fetchChanges(
  params: {
    sinceEventId: number;
    limit?: number;
    category?: ChangesCategory;
  },
  signal?: AbortSignal,
): Promise<BoardChangesPageDTO> {
  const query = new URLSearchParams();
  query.set("since_event_id", String(params.sinceEventId));
  query.set("limit", String(params.limit ?? 50));
  if (params.category && params.category !== "all") {
    query.set("category", params.category);
  }
  const response = await fetch(`/api/changes?${query.toString()}`, {
    method: "GET",
    cache: "no-store",
    headers: { Accept: "application/json" },
    signal,
  });
  const text = await response.text();
  if (!response.ok) {
    let message = `Request failed (${response.status})`;
    try {
      const parsed = JSON.parse(text) as { error?: unknown };
      if (typeof parsed?.error === "string" && parsed.error.trim()) {
        message = parsed.error.trim();
      }
    } catch {
      // Fall back to status text.
    }
    throw new ChangesAPIError(response.status, message);
  }
  return decodeChangesPage(JSON.parse(text));
}
