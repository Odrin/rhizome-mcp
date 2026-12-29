import {
  formatUTC,
  humanizeActivityText,
  type NormalizedActivityItem,
  type NormalizedReservation,
} from "./issue";

export interface IssueActivityPageDTO {
  items: NormalizedActivityItem[];
  nextCursor: string | null;
  hasMore: boolean;
}

export interface IssueReservationsPageDTO {
  items: NormalizedReservation[];
  nextCursor: string | null;
  hasMore: boolean;
}

export class HistoryAPIError extends Error {
  constructor(
    public readonly status: number,
    message: string,
  ) {
    super(message);
    this.name = "HistoryAPIError";
  }
}

function asRecord(value: unknown): Record<string, unknown> | null {
  return value && typeof value === "object" && !Array.isArray(value)
    ? (value as Record<string, unknown>)
    : null;
}

async function readJSON(url: string, signal?: AbortSignal): Promise<unknown> {
  const response = await fetch(url, {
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
      // Fall back to status message.
    }
    throw new HistoryAPIError(response.status, message);
  }
  return JSON.parse(text);
}

export async function fetchIssueActivityPage(
  identifier: string,
  options: { cursor?: string | null; limit?: number; entityTypes?: string[] } = {},
  signal?: AbortSignal,
): Promise<IssueActivityPageDTO> {
  const params = new URLSearchParams();
  params.set("limit", String(options.limit ?? 20));
  if (options.cursor) {
    params.set("cursor", options.cursor);
  }
  const seenTypes = new Set<string>();
  for (const rawType of options.entityTypes ?? []) {
    const trimmed = rawType.trim();
    if (!trimmed || trimmed === "all" || seenTypes.has(trimmed)) continue;
    seenTypes.add(trimmed);
    params.append("entity_type", trimmed);
  }
  const encoded = encodeURIComponent(identifier);
  const root = asRecord(
    await readJSON(`/api/issues/${encoded}/activity?${params.toString()}`, signal),
  );
  if (!root || !Array.isArray(root.items)) {
    throw new Error("invalid activity response");
  }
  const items: NormalizedActivityItem[] = root.items.map((raw, idx) => {
    const row = asRecord(raw) ?? {};
    const entityType =
      typeof row.entity_type === "string" ? row.entity_type : "event";
    const entityId =
      typeof row.entity_id === "string" ? row.entity_id : String(idx);
    return {
      key: `${entityType}::${entityId}`,
      entityType,
      entityId,
      summary: humanizeActivityText(
        typeof row.summary === "string" ? row.summary : entityType,
      ),
      occurredAt: formatUTC(row.occurred_at),
    };
  });
  return {
    items,
    nextCursor:
      typeof root.next_cursor === "string" && root.next_cursor
        ? root.next_cursor
        : null,
    hasMore: root.has_more === true,
  };
}

export async function fetchIssueReservationsPage(
  identifier: string,
  options: { cursor?: string | null; limit?: number; status?: "all" | "active" | "released" } = {},
  signal?: AbortSignal,
): Promise<IssueReservationsPageDTO> {
  const params = new URLSearchParams();
  params.set("limit", String(options.limit ?? 20));
  if (options.status && options.status !== "all") {
    params.set("status", options.status);
  }
  if (options.cursor) {
    params.set("cursor", options.cursor);
  }
  const encoded = encodeURIComponent(identifier);
  const root = asRecord(
    await readJSON(
      `/api/issues/${encoded}/reservations?${params.toString()}`,
      signal,
    ),
  );
  if (!root || !Array.isArray(root.items)) {
    throw new Error("invalid reservations response");
  }
  const items: NormalizedReservation[] = root.items.map((raw) => {
    const row = asRecord(raw) ?? {};
    return {
      id: typeof row.id === "string" ? row.id : "",
      issueId: typeof row.issue_id === "string" ? row.issue_id : "",
      attemptId: typeof row.attempt_id === "string" ? row.attempt_id : "",
      kind: typeof row.kind === "string" ? row.kind : "",
      displayValue:
        typeof row.display_value === "string" ? row.display_value : "",
      status: typeof row.status === "string" ? row.status : "",
      createdAt: formatUTC(row.created_at),
      releasedAt: row.released_at ? formatUTC(row.released_at) : null,
      releaseReason:
        typeof row.release_reason === "string" && row.release_reason.trim()
          ? row.release_reason.trim()
          : null,
    };
  });
  return {
    items,
    nextCursor:
      typeof root.next_cursor === "string" && root.next_cursor
        ? root.next_cursor
        : null,
    hasMore: root.has_more === true,
  };
}
