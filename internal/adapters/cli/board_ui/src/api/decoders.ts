export type RecordValue = Record<string, unknown>;
type Row = RecordValue;
type GraphDTO = Row & {
  nodes: Row[];
  edges: (Row & { source_issue_id: string; target_issue_id: string; type: string })[];
  entry_points: string[];
  blocking_nodes: string[];
  summary: Row & { node_count: number; edge_count: number; entry_point_count: number; blocking_node_count: number };
  truncated: boolean;
};
export type ReviewTargetFreshness = 'fresh' | 'stale' | 'unknown';
export type BoardReviewDTO = Row & {
  id: string;
  issue_id: string;
  issue_display_id?: string;
  issue_title?: string;
  status: string;
  target_issue_version: number;
  target_event_id?: number;
  target_freshness?: ReviewTargetFreshness;
  review_claimable?: boolean;
  purposes?: string[];
  created_at: string;
};
export type PromptReviewDTO = {
  id: string;
  issue_id: string;
  issue_display_id?: string;
  issue_title?: string;
  status: string;
  target_issue_version: number;
  target_event_id: number;
  target_freshness: ReviewTargetFreshness;
  review_claimable: boolean;
  purposes?: string[];
  created_at?: string;
};
export type BoardEntryPointPromptDTO = {
  issue_id: string;
  display_id: string;
  issue_type: string;
  is_claimable: boolean;
  is_blocked: boolean;
  resume_attempt_id?: string | null;
  review?: PromptReviewDTO | null;
};
export type PromptContextDTO = {
  is_claimable: boolean;
  is_blocked: boolean;
  review: PromptReviewDTO | null;
  resume_attempt_id: string | null;
};

export type BoardDTO = RecordValue & {
  project_id?: string;
  project_name?: string;
  generated_at: string;
  status_counts: (Row & { effective_status: string; count: number })[];
  active_attempts: (Row & {
    attempt_id: string; issue_id: string; issue_display_id: string; issue_title: string;
    kind: string; started_at: string; lease_expires_at: string;
    checkpoint_count?: number; last_checkpoint_at?: string;
  })[];
  attempt_gates: (Row & {
    attempt_id: string; issue_id: string; issue_display_id: string; enforcement_point: string;
    requirement_count: number; satisfied_count: number; unmet: Row[];
  })[];
  active_reservations: (Row & {
    id: string; issue_id: string; attempt_id: string; issue_display_id: string;
    kind: string; display_value: string;
  })[];
  blocked_issues: Row[];
  review_requests: BoardReviewDTO[];
  entry_point_prompts?: BoardEntryPointPromptDTO[];
  planning_graph: GraphDTO & { retained_node_count: number };
  truncation: Row & {
    blocked_issues: boolean; active_attempts: boolean; active_reservations: boolean; review_requests: boolean;
  };
};
export type IssueDTO = RecordValue & {
  project_id?: string;
  project_name?: string;
  prompt_context?: PromptContextDTO;
  Issue: Row & { ID: string; DisplayID: string; Title: string; Labels: Row[] };
  RootIssueProjection: Row | null;
  Graph: GraphDTO & { warnings: string[] };
  Activity: Row & { Items: Row[]; NextCursor: string | null; HasMore: boolean };
  LatestAttempt: Row | null;
  OpenReview: Row | null;
  OpenReviewState?: { target_freshness: ReviewTargetFreshness; review_claimable: boolean } | null;
  LatestDecision: Row | null;
  Decisions?: Row[];
  Reservations: (Row & { ID: string; IssueID: string; AttemptID: string; DisplayValue: string })[];
  HasMoreReservations: boolean;
  Gates: Row & {
    enforcement_point: string; requirement_count: number; satisfied_count: number;
    unmet: Row[]; next_actions: string[];
  };
  effective_status: string;
};
export type SearchDTO = RecordValue & {
  project_id?: string;
  project_name?: string;
  query: string;
  entity_types: string[];
  include_archived: boolean;
  limit: number;
  snippet_length: number;
  cursor: string;
  state: 'initial' | 'success' | 'invalid' | 'error';
  message: string;
  results: (Row & { entity_type: string; entity_id: string; title: string; snippet: string; score: number })[];
  next_cursor: string | null;
  has_more: boolean;
};

export function object(value: unknown): Row {
  if (!value || typeof value !== 'object' || Array.isArray(value)) {
    throw new Error('expected object');
  }
  return value as Row;
}
export function string(value: unknown): string {
  if (typeof value !== 'string') throw new Error('expected string');
  return value;
}
function id(value: unknown): string {
  const result = string(value);
  if (!result.trim()) throw new Error('expected ID');
  return result;
}
function number(value: unknown): void {
  if (typeof value !== 'number' || !Number.isFinite(value)) throw new Error('expected number');
}
function boolean(value: unknown): void {
  if (typeof value !== 'boolean') throw new Error('expected boolean');
}
function fields(row: Row, keys: string, check: (value: unknown) => unknown): void {
  for (const key of keys.split(' ')) check(row[key]);
}
function nullable(row: Row, keys: string, optional = false): void {
  for (const key of keys.split(' ')) {
    if (optional && row[key] === undefined) continue;
    if (row[key] !== null) string(row[key]);
  }
}
function list(row: Row, key: string, check: (value: unknown) => unknown): void {
  const value = row[key];
  if (value === null) row[key] = [];
  if (!Array.isArray(row[key])) throw new Error(`expected array: ${key}`);
  (row[key] as unknown[]).forEach(check);
}
function boardIssue(value: unknown): void {
  const row = object(value);
  id(row.id);
  fields(row, 'display_id type title status priority created_at updated_at effective_status', string);
  fields(row, 'sequence_no version unresolved_blocker_count', number);
  fields(row, 'is_blocked is_claimable', boolean);
  nullable(row, 'description acceptance_criteria parent_issue_id blocked_reason created_by_session_id closed_at archived_at archived_by_session_id active_attempt_id', true);
  list(row, 'labels', string);
}
function issue(value: unknown, projection = false): Row {
  const row = object(value);
  id(row.ID);
  fields(row, 'DisplayID Type Title Status Priority CreatedAt UpdatedAt', string);
  fields(row, 'SequenceNo Version', number);
  nullable(row, 'Description AcceptanceCriteria ParentID BlockedReason CreatedBySessionID ClosedAt ArchivedAt ArchivedBySessionID');
  list(row, 'Labels', value => {
    const label = object(value);
    id(label.ID);
    fields(label, 'Name NormalizedName CreatedAt', string);
    nullable(label, 'Description');
  });
  if (projection) {
    string(row.EffectiveStatus);
    number(row.UnresolvedBlockerCount);
    fields(row, 'IsBlocked IsClaimable', boolean);
    nullable(row, 'ActiveAttemptID');
  }
  return row;
}
function graph(value: unknown, detail: boolean): Row {
  const row = object(value);
  list(row, 'nodes', detail ? value => issue(value, true) : boardIssue);
  list(row, 'edges', value => {
    const edge = object(value);
    fields(edge, 'source_issue_id target_issue_id', id);
    string(edge.type);
  });
  list(row, 'entry_points', id);
  list(row, 'blocking_nodes', id);
  fields(object(row.summary), 'node_count edge_count entry_point_count blocking_node_count', number);
  boolean(row.truncated);
  nullable(row, 'truncation_reason', true);
  if (detail) {
    nullable(row, 'root_issue_id', true);
    list(row, 'warnings', string);
  } else {
    number(row.retained_node_count);
  }
  return row;
}
function gateRequirement(value: unknown): void {
  const row = object(value);
  fields(row, 'policy_id requirement_key reason', string);
}
function attempt(value: unknown): void {
  const row = object(value);
  fields(row, 'ID IssueID', id);
  fields(row, 'Kind Status LeaseExpiresAt StartedAt LastHeartbeatAt', string);
  fields(row, 'IssueVersionAtStart ContextEventIDAtStart', number);
  nullable(row, 'SessionID AgentLabel FinishedAt ResultSummary FailureReasonCode InterruptionReasonCode ReasonDetails');
  list(row, 'NextSteps', string);
  list(row, 'Verification', string);
}
function review(value: unknown): void {
  const row = object(value);
  fields(row, 'ID IssueID TargetID', id);
  fields(row, 'Status CreatedAt', string);
  fields(row, 'TargetIssueVersion TargetEventID Version', number);
  nullable(row, 'SupersedesID ActiveAttemptID ResolvedAt');
  list(row, 'ArtifactIDs', string);
  list(row, 'Purposes', string);
}
function decision(value: unknown): void {
  const row = object(value);
  id(row.id);
  fields(row, 'title summary content status created_at', string);
  nullable(row, 'issue_id supersedes_id created_by_session_id');
}
function reservation(value: unknown): void {
  const row = object(value);
  fields(row, 'ID IssueID AttemptID', id);
  fields(row, 'Kind DisplayValue Status CreatedAt', string);
  nullable(row, 'ReleasedAt ReleaseReason');
}
function optionalObject(row: Row, key: string, check: (value: unknown) => void): void {
  if (!(key in row)) throw new Error(`missing ${key}`);
  if (row[key] !== null) check(row[key]);
}
function activity(value: unknown): void {
  const row = object(value);
  fields(row, 'entity_id issue_id', id);
  fields(row, 'entity_type occurred_at', string);
  if (row.comment !== undefined) {
    const comment = object(row.comment);
    fields(comment, 'id issue_id', id);
    fields(comment, 'content created_at', string);
    nullable(comment, 'created_by_session_id author_label edited_at');
  }
  if (row.decision !== undefined) decision(row.decision);
  if (row.attempt !== undefined) attempt(row.attempt);
  if (row.review !== undefined) review(row.review);
  if (row.reservation !== undefined) reservation(row.reservation);
  if (row.attempt_note !== undefined) {
    const note = object(row.attempt_note);
    fields(note, 'ID AttemptID', id);
    fields(note, 'Kind Content CreatedAt', string);
    boolean(note.Important);
    list(note, 'NextSteps', string);
  }
  if (row.event !== undefined) {
    const event = object(row.event);
    number(event.id);
    fields(event, 'event_type created_at', string);
    nullable(event, 'issue_id session_id attempt_id');
    if (!('payload' in event)) throw new Error('missing event payload');
  }
  if (row.artifact !== undefined) {
    const artifact = object(row.artifact);
    fields(artifact, 'ID IssueID', id);
    fields(artifact, 'Type URI CreatedAt', string);
    nullable(artifact, 'AttemptID Title');
    if (!('Metadata' in artifact)) throw new Error('missing artifact metadata');
  }
  if (row.gate_evidence !== undefined) {
    const evidence = object(row.gate_evidence);
    fields(evidence, 'ID AttemptID IssueID', id);
    fields(evidence, 'Key Result Summary Details CreatedAt UpdatedAt', string);
    number(evidence.Version);
    list(evidence, 'ArtifactIDs', string);
  }
}
const CANONICAL_ULID_RE = /^[0-7][0-9A-HJKMNP-TV-Z]{25}$/;

export function isPositiveSafeInteger(value: unknown): value is number {
  return typeof value === 'number' && Number.isSafeInteger(value) && value > 0;
}
function isPlainObject(value: unknown): value is Row {
  return !!value && typeof value === 'object' && !Array.isArray(value);
}
function optionalCanonicalULID(value: unknown): string | undefined {
  return typeof value === 'string' && CANONICAL_ULID_RE.test(value) ? value : undefined;
}
function optionalNonEmptyString(value: unknown): string | undefined {
  return typeof value === 'string' && value.trim() !== '' ? value : undefined;
}
function optionalNonNegativeSafeInteger(value: unknown): number | undefined {
  return typeof value === 'number' && Number.isSafeInteger(value) && value >= 0 ? value : undefined;
}
function decodeStringList(value: unknown): string[] | undefined {
  if (!Array.isArray(value)) return undefined;
  const items = value.filter((item): item is string => typeof item === 'string' && item.trim() !== '');
  return items.length > 0 ? items : undefined;
}
function parseFreshness(value: unknown): ReviewTargetFreshness {
  if (value === 'fresh' || value === 'stale' || value === 'unknown') return value;
  return 'unknown';
}
function decodePromptReview(value: unknown, expectedIssueId: string, isClaimable: boolean): PromptReviewDTO | null {
  if (!isPlainObject(value)) return null;
  const r = value;
  if (
    typeof r.id !== 'string' || r.id.trim() === '' ||
    r.issue_id !== expectedIssueId ||
    typeof r.status !== 'string' || r.status.trim() === '' ||
    !isPositiveSafeInteger(r.target_issue_version) ||
    !isPositiveSafeInteger(r.target_event_id)
  ) {
    return null;
  }
  const targetFreshness = parseFreshness(r.target_freshness);
  const purposes = decodeStringList(r.purposes);
  const reviewClaimable =
    r.review_claimable === true &&
    r.status === 'open' &&
    targetFreshness === 'fresh' &&
    isClaimable;
  return {
    id: r.id,
    issue_id: r.issue_id,
    ...(typeof r.issue_display_id === 'string' && r.issue_display_id.trim() !== '' ? { issue_display_id: r.issue_display_id } : {}),
    ...(typeof r.issue_title === 'string' ? { issue_title: r.issue_title } : {}),
    status: r.status,
    target_issue_version: r.target_issue_version,
    target_event_id: r.target_event_id,
    target_freshness: targetFreshness,
    review_claimable: reviewClaimable,
    ...(purposes ? { purposes } : {}),
    ...(typeof r.created_at === 'string' ? { created_at: r.created_at } : {}),
  };
}
function decodePromptContext(value: unknown, expectedIssueId: string): PromptContextDTO | undefined {
  if (!isPlainObject(value)) return undefined;
  const knownEligibility = typeof value.is_claimable === 'boolean' && typeof value.is_blocked === 'boolean';
  const isBlocked = value.is_blocked === true;
  const isClaimable = knownEligibility ? ((value.is_claimable as boolean) && !isBlocked) : false;
  const decodedReview = decodePromptReview(value.review, expectedIssueId, isClaimable);
  const resumeAttemptId = isClaimable && !isBlocked ? (optionalCanonicalULID(value.resume_attempt_id) ?? null) : null;
  return {
    is_claimable: isClaimable,
    is_blocked: isBlocked,
    review: decodedReview,
    resume_attempt_id: resumeAttemptId,
  };
}
function decodeEntryPointPrompts(value: unknown): BoardEntryPointPromptDTO[] | undefined {
  if (!Array.isArray(value)) return undefined;
  const decoded: BoardEntryPointPromptDTO[] = [];
  for (const raw of value) {
    if (!isPlainObject(raw)) continue;
    const issueId = optionalCanonicalULID(raw.issue_id);
    const displayId = optionalNonEmptyString(raw.display_id);
    const issueType = optionalNonEmptyString(raw.issue_type);
    if (!issueId || !displayId || !issueType) continue;
    const knownEligibility = typeof raw.is_claimable === 'boolean' && typeof raw.is_blocked === 'boolean';
    const isBlocked = raw.is_blocked === true;
    const isClaimable = knownEligibility ? ((raw.is_claimable as boolean) && !isBlocked) : false;
    const resumeAttemptId = isClaimable && !isBlocked ? (optionalCanonicalULID(raw.resume_attempt_id) ?? null) : null;
    const entry: BoardEntryPointPromptDTO = {
      issue_id: issueId,
      display_id: displayId,
      issue_type: issueType,
      is_claimable: isClaimable,
      is_blocked: isBlocked,
      ...(raw.resume_attempt_id !== undefined ? { resume_attempt_id: resumeAttemptId } : {}),
    };
    if (raw.review !== undefined) {
      entry.review = decodePromptReview(raw.review, issueId, isClaimable);
    }
    decoded.push(entry);
  }
  return decoded;
}

export function decodeBoard(value: unknown): BoardDTO {
  const row = object(structuredClone(value));
  const projectId = optionalCanonicalULID(row.project_id);
  if (projectId !== undefined) {
    row.project_id = projectId;
  } else {
    delete row.project_id;
  }
  const projectName = optionalNonEmptyString(row.project_name);
  if (projectName !== undefined) {
    row.project_name = projectName;
  } else {
    delete row.project_name;
  }
  string(row.generated_at);
  list(row, 'status_counts', value => {
    const item = object(value);
    string(item.effective_status);
    number(item.count);
  });
  list(row, 'active_attempts', value => {
    const item = object(value);
    fields(item, 'attempt_id issue_id', id);
    fields(item, 'issue_display_id issue_title kind started_at lease_expires_at', string);
    nullable(item, 'session_id session_label', true);
    const checkpointCount = optionalNonNegativeSafeInteger(item.checkpoint_count);
    if (checkpointCount !== undefined) {
      item.checkpoint_count = checkpointCount;
    } else {
      delete item.checkpoint_count;
    }
    const lastCheckpointAt = optionalNonEmptyString(item.last_checkpoint_at);
    if (lastCheckpointAt !== undefined) {
      item.last_checkpoint_at = lastCheckpointAt;
    } else {
      delete item.last_checkpoint_at;
    }
  });
  list(row, 'attempt_gates', value => {
    const item = object(value);
    fields(item, 'attempt_id issue_id', id);
    fields(item, 'issue_display_id enforcement_point', string);
    fields(item, 'requirement_count satisfied_count', number);
    nullable(item, 'snapshot_fingerprint', true);
    list(item, 'unmet', gateRequirement);
  });
  list(row, 'active_reservations', value => {
    const item = object(value);
    fields(item, 'id issue_id attempt_id', id);
    fields(item, 'issue_display_id kind display_value', string);
  });
  list(row, 'blocked_issues', boardIssue);
  list(row, 'review_requests', value => {
    const item = object(value);
    fields(item, 'id issue_id', id);
    fields(item, 'status created_at', string);
    fields(item, 'target_issue_version', number);
    nullable(item, 'issue_display_id issue_title', true);
    if (isPositiveSafeInteger(item.target_event_id)) {
      item.target_event_id = item.target_event_id;
    } else {
      delete item.target_event_id;
    }
    const targetFreshness = parseFreshness(item.target_freshness);
    item.target_freshness = targetFreshness;
    const purposes = decodeStringList(item.purposes);
    if (purposes !== undefined) {
      item.purposes = purposes;
    } else {
      delete item.purposes;
    }
    item.review_claimable =
      item.review_claimable === true &&
      item.status === 'open' &&
      targetFreshness === 'fresh' &&
      isPositiveSafeInteger(item.target_issue_version) &&
      isPositiveSafeInteger(item.target_event_id);
  });
  const entryPointPrompts = decodeEntryPointPrompts(row.entry_point_prompts);
  if (entryPointPrompts !== undefined) {
    row.entry_point_prompts = entryPointPrompts;
  } else {
    delete row.entry_point_prompts;
  }
  row.planning_graph = graph(row.planning_graph, false);
  fields(object(row.truncation), 'blocked_issues active_attempts active_reservations review_requests', boolean);
  return row as BoardDTO;
}
export function decodeIssue(value: unknown): IssueDTO {
  const row = object(structuredClone(value));
  const projectId = optionalCanonicalULID(row.project_id);
  if (projectId !== undefined) {
    row.project_id = projectId;
  } else {
    delete row.project_id;
  }
  const projectName = optionalNonEmptyString(row.project_name);
  if (projectName !== undefined) {
    row.project_name = projectName;
  } else {
    delete row.project_name;
  }
  const issueRow = issue(row.Issue);
  const promptContext = decodePromptContext(row.prompt_context, string(issueRow.ID));
  if (promptContext !== undefined) {
    row.prompt_context = promptContext;
  } else {
    delete row.prompt_context;
  }
  optionalObject(row, 'RootIssueProjection', value => { issue(value, true); });
  row.Graph = graph(row.Graph, true);
  const history = object(row.Activity);
  list(history, 'Items', activity);
  nullable(history, 'NextCursor');
  boolean(history.HasMore);
  optionalObject(row, 'LatestAttempt', attempt);
  optionalObject(row, 'OpenReview', review);
  if (row.OpenReviewState === null) {
    row.OpenReviewState = null;
  } else if (isPlainObject(row.OpenReviewState)) {
    const targetFreshness = parseFreshness(row.OpenReviewState.target_freshness);
    const reviewStatus = isPlainObject(row.OpenReview) ? row.OpenReview.Status : undefined;
    row.OpenReviewState = {
      target_freshness: targetFreshness,
      review_claimable:
        row.OpenReviewState.review_claimable === true &&
        targetFreshness === 'fresh' &&
        (reviewStatus === undefined || reviewStatus === 'open'),
    };
  } else {
    delete row.OpenReviewState;
  }
  optionalObject(row, 'LatestDecision', decision);
  if (row.Decisions === null) {
    row.Decisions = [];
  } else if (Array.isArray(row.Decisions)) {
    row.Decisions = row.Decisions.filter(item => {
      try {
        decision(item);
        return true;
      } catch {
        return false;
      }
    });
  } else {
    delete row.Decisions;
  }
  list(row, 'Reservations', reservation);
  boolean(row.HasMoreReservations);
  const gates = object(row.Gates);
  string(gates.enforcement_point);
  fields(gates, 'requirement_count satisfied_count', number);
  nullable(gates, 'snapshot_fingerprint', true);
  list(gates, 'unmet', gateRequirement);
  list(gates, 'next_actions', string);
  string(row.effective_status);
  return row as IssueDTO;
}
export function decodeSearch(value: unknown): SearchDTO {
  const row = object(structuredClone(value));
  const projectId = optionalCanonicalULID(row.project_id);
  if (projectId !== undefined) {
    row.project_id = projectId;
  } else {
    delete row.project_id;
  }
  const projectName = optionalNonEmptyString(row.project_name);
  if (projectName !== undefined) {
    row.project_name = projectName;
  } else {
    delete row.project_name;
  }
  string(row.query);
  list(row, 'entity_types', string);
  fields(row, 'include_archived has_more', boolean);
  fields(row, 'limit snippet_length', number);
  fields(row, 'cursor message', string);
  if (!['initial', 'success', 'invalid', 'error'].includes(string(row.state))) throw new Error('invalid search state');
  nullable(row, 'next_cursor');
  list(row, 'results', value => {
    const item = object(value);
    fields(item, 'entity_type title snippet', string);
    id(item.entity_id);
    number(item.score);
    if (item.issue_id !== undefined) id(item.issue_id);
    if (item.issue_display_id !== undefined) string(item.issue_display_id);
  });
  return row as SearchDTO;
}
