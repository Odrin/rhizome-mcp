export const ISSUE_LIST_DEFAULT_LIMIT = 50;

export const ISSUE_LIST_STATUSES = [
  "open",
  "ready",
  "in_progress",
  "blocked",
  "review",
  "done",
  "cancelled",
] as const;

export const ISSUE_LIST_PRIORITIES = [
  "critical",
  "high",
  "medium",
  "low",
] as const;

export const ISSUE_LIST_TYPES = ["epic", "task", "bug"] as const;

export type IssueListSort =
  | "priority"
  | "created_desc"
  | "updated_desc"
  | "sequence_desc";

export interface IssueListFilters {
  effectiveStatuses: string[];
  priorities: string[];
  types: string[];
  labels: string[];
  parentIssueId?: string;
  isClaimable: "any" | "true" | "false";
  isBlocked: "any" | "true" | "false";
  includeArchived: boolean;
  sort: IssueListSort;
  limit: number;
}

export interface IssueListItemDTO {
  id: string;
  display_id: string;
  sequence_no: number;
  type: string;
  title: string;
  status: string;
  effective_status: string;
  priority: string;
  parent_issue_id?: string | null;
  blocked_reason?: string | null;
  version: number;
  created_at: string;
  updated_at: string;
  closed_at?: string | null;
  archived_at?: string | null;
  labels: string[];
  unresolved_blocker_count: number;
  is_blocked: boolean;
  is_claimable: boolean;
  active_attempt_id?: string | null;
}

export interface IssueListPageDTO {
  items: IssueListItemDTO[];
  next_cursor: string | null;
  has_more: boolean;
}

export class IssueListError extends Error {
  constructor(
    public readonly status: number,
    message: string,
  ) {
    super(message);
    this.name = "IssueListError";
  }
}

export function defaultIssueListFilters(): IssueListFilters {
  return {
    effectiveStatuses: [],
    priorities: [],
    types: [],
    labels: [],
    parentIssueId: "",
    isClaimable: "any",
    isBlocked: "any",
    includeArchived: false,
    sort: "priority",
    limit: ISSUE_LIST_DEFAULT_LIMIT,
  };
}

export function isIssuesHash(hash: string): boolean {
  return /^#issues(?:\?.*)?$/i.test(hash.trim());
}

export function issueListHrefForStatus(status: string): string {
  return `/#issues?effective_status=${encodeURIComponent(status)}`;
}

export function buildIssuesQueryParams(
  filters: Partial<IssueListFilters>,
  options: { includeDefaultLimit?: boolean; cursor?: string | null } = {},
): URLSearchParams {
  const params = new URLSearchParams();
  for (const status of filters.effectiveStatuses ?? []) {
    if (status.trim()) params.append("effective_status", status.trim());
  }
  for (const priority of filters.priorities ?? []) {
    if (priority.trim()) params.append("priority", priority.trim());
  }
  for (const type of filters.types ?? []) {
    if (type.trim()) params.append("type", type.trim());
  }
  for (const label of filters.labels ?? []) {
    if (label.trim()) params.append("label", label.trim());
  }
  if (filters.parentIssueId?.trim()) {
    params.set("parent_issue_id", filters.parentIssueId.trim());
  }
  if (filters.isClaimable === "true" || filters.isClaimable === "false") {
    params.set("is_claimable", filters.isClaimable);
  }
  if (filters.isBlocked === "true" || filters.isBlocked === "false") {
    params.set("is_blocked", filters.isBlocked);
  }
  if (filters.includeArchived) {
    params.set("include_archived", "true");
  }
  if (filters.sort && filters.sort !== "priority") {
    params.set("sort", filters.sort);
  }
  if (
    typeof filters.limit === "number" &&
    Number.isInteger(filters.limit) &&
    filters.limit > 0 &&
    (options.includeDefaultLimit || filters.limit !== ISSUE_LIST_DEFAULT_LIMIT)
  ) {
    params.set("limit", String(filters.limit));
  } else if (options.includeDefaultLimit) {
    params.set("limit", String(ISSUE_LIST_DEFAULT_LIMIT));
  }
  if (options.cursor) {
    params.set("cursor", options.cursor);
  }
  return params;
}

export function buildIssuesHash(filters: Partial<IssueListFilters>): string {
  const params = buildIssuesQueryParams(filters, {
    includeDefaultLimit: false,
  });
  const query = params.toString();
  return query ? `#issues?${query}` : "#issues";
}

function isValidSort(value: string): value is IssueListSort {
  return (
    value === "priority" ||
    value === "created_desc" ||
    value === "updated_desc" ||
    value === "sequence_desc"
  );
}

function parseIssueListBool(raw: string | null): "true" | "false" | null {
  if (raw === null) return null;
  switch (raw.trim().toLowerCase()) {
    case "true":
    case "1":
      return "true";
    case "false":
    case "0":
      return "false";
    default:
      return null;
  }
}

export function parseIssuesHash(hash: string): {
  filters: IssueListFilters;
  queryParams: URLSearchParams;
} {
  const trimmed = hash.trim();
  const qIndex = trimmed.indexOf("?");
  const rawQuery = qIndex >= 0 ? trimmed.slice(qIndex + 1) : "";
  const queryParams = new URLSearchParams(rawQuery);
  const filters = defaultIssueListFilters();

  filters.effectiveStatuses = queryParams
    .getAll("effective_status")
    .map((v) => v.trim())
    .filter(Boolean);
  filters.priorities = queryParams
    .getAll("priority")
    .map((v) => v.trim())
    .filter(Boolean);
  filters.types = queryParams
    .getAll("type")
    .map((v) => v.trim())
    .filter(Boolean);
  filters.labels = queryParams
    .getAll("label")
    .map((v) => v.trim())
    .filter(Boolean);

  if (queryParams.getAll("parent_issue_id").length === 1) {
    const parentId = queryParams.get("parent_issue_id")?.trim() ?? "";
    if (parentId) {
      filters.parentIssueId = parentId;
    }
  }

  const claimable =
    queryParams.getAll("is_claimable").length === 1
      ? parseIssueListBool(queryParams.get("is_claimable"))
      : null;
  if (claimable) {
    filters.isClaimable = claimable;
  }
  const blocked =
    queryParams.getAll("is_blocked").length === 1
      ? parseIssueListBool(queryParams.get("is_blocked"))
      : null;
  if (blocked) {
    filters.isBlocked = blocked;
  }
  const archived =
    queryParams.getAll("include_archived").length === 1
      ? parseIssueListBool(queryParams.get("include_archived"))
      : null;
  if (archived === "true") {
    filters.includeArchived = true;
  }
  const sort = queryParams.get("sort")?.trim();
  if (sort && isValidSort(sort)) {
    filters.sort = sort;
  }
  const limitRaw = queryParams.get("limit")?.trim();
  if (limitRaw && /^\d+$/.test(limitRaw)) {
    const parsed = Number.parseInt(limitRaw, 10);
    if (parsed >= 1 && parsed <= 100) {
      filters.limit = parsed;
    }
  } else if (!queryParams.has("limit")) {
    queryParams.set("limit", String(ISSUE_LIST_DEFAULT_LIMIT));
  }

  return { filters, queryParams };
}

function asRecord(value: unknown): Record<string, unknown> | null {
  return value && typeof value === "object" && !Array.isArray(value)
    ? (value as Record<string, unknown>)
    : null;
}

export function decodeIssueListPage(value: unknown): IssueListPageDTO {
  const root = asRecord(value);
  if (!root || !Array.isArray(root.items)) {
    throw new Error("invalid issue list response");
  }
  const items: IssueListItemDTO[] = root.items.map((raw) => {
    const row = asRecord(raw);
    if (!row || typeof row.id !== "string" || !row.id.trim()) {
      throw new Error("invalid issue list item");
    }
    return {
      id: row.id,
      display_id:
        typeof row.display_id === "string" && row.display_id.trim()
          ? row.display_id
          : row.id,
      sequence_no:
        typeof row.sequence_no === "number" && Number.isFinite(row.sequence_no)
          ? row.sequence_no
          : 0,
      type: typeof row.type === "string" ? row.type : "",
      title: typeof row.title === "string" ? row.title : "",
      status: typeof row.status === "string" ? row.status : "",
      effective_status:
        typeof row.effective_status === "string"
          ? row.effective_status
          : typeof row.status === "string"
            ? row.status
            : "",
      priority: typeof row.priority === "string" ? row.priority : "",
      parent_issue_id:
        typeof row.parent_issue_id === "string" ? row.parent_issue_id : null,
      blocked_reason:
        typeof row.blocked_reason === "string" ? row.blocked_reason : null,
      version:
        typeof row.version === "number" && Number.isFinite(row.version)
          ? row.version
          : 0,
      created_at: typeof row.created_at === "string" ? row.created_at : "",
      updated_at: typeof row.updated_at === "string" ? row.updated_at : "",
      closed_at: typeof row.closed_at === "string" ? row.closed_at : null,
      archived_at: typeof row.archived_at === "string" ? row.archived_at : null,
      labels: Array.isArray(row.labels)
        ? row.labels.filter((l): l is string => typeof l === "string")
        : [],
      unresolved_blocker_count:
        typeof row.unresolved_blocker_count === "number" &&
        Number.isFinite(row.unresolved_blocker_count)
          ? row.unresolved_blocker_count
          : 0,
      is_blocked: Boolean(row.is_blocked),
      is_claimable: Boolean(row.is_claimable),
      active_attempt_id:
        typeof row.active_attempt_id === "string" ? row.active_attempt_id : null,
    };
  });
  return {
    items,
    next_cursor:
      typeof root.next_cursor === "string" && root.next_cursor.trim()
        ? root.next_cursor
        : null,
    has_more: Boolean(root.has_more),
  };
}

export async function fetchIssueList(
  params: URLSearchParams,
  signal?: AbortSignal,
): Promise<IssueListPageDTO> {
  const query = params.toString();
  const url = query ? `/api/issue-list?${query}` : "/api/issue-list";
  const response = await fetch(url, {
    cache: "no-store",
    headers: { Accept: "application/json" },
    signal,
  });
  if (!response.ok) {
    let message = `Request failed (${response.status})`;
    try {
      const body = asRecord(await response.json());
      if (body && typeof body.error === "string" && body.error.trim()) {
        message = body.error.trim();
      }
    } catch {
      // Keep status fallback when body is not JSON.
    }
    throw new IssueListError(response.status, message);
  }
  return decodeIssueListPage(await response.json());
}
