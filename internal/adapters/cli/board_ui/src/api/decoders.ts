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
export type BoardDTO = RecordValue & {
  generated_at: string;
  status_counts: (Row & { effective_status: string; count: number })[];
  active_attempts: (Row & {
    attempt_id: string; issue_id: string; issue_display_id: string; issue_title: string;
    kind: string; started_at: string; lease_expires_at: string;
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
  review_requests: (Row & {
    id: string; issue_id: string; status: string; target_issue_version: number; created_at: string;
  })[];
  planning_graph: GraphDTO & { retained_node_count: number };
  truncation: Row & {
    blocked_issues: boolean; active_attempts: boolean; active_reservations: boolean; review_requests: boolean;
  };
};
export type IssueDTO = RecordValue & {
  Issue: Row & { ID: string; DisplayID: string; Title: string; Labels: Row[] };
  RootIssueProjection: Row | null;
  Graph: GraphDTO & { warnings: string[] };
  Activity: Row & { Items: Row[]; NextCursor: string | null; HasMore: boolean };
  LatestAttempt: Row | null;
  OpenReview: Row | null;
  LatestDecision: Row | null;
  Reservations: (Row & { ID: string; IssueID: string; AttemptID: string; DisplayValue: string })[];
  HasMoreReservations: boolean;
  Gates: Row & {
    enforcement_point: string; requirement_count: number; satisfied_count: number;
    unmet: Row[]; next_actions: string[];
  };
  effective_status: string;
};
export type SearchDTO = RecordValue & {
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
export function decodeBoard(value: unknown): BoardDTO {
  const row = object(structuredClone(value));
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
  });
  row.planning_graph = graph(row.planning_graph, false);
  fields(object(row.truncation), 'blocked_issues active_attempts active_reservations review_requests', boolean);
  return row as BoardDTO;
}
export function decodeIssue(value: unknown): IssueDTO {
  const row = object(structuredClone(value));
  issue(row.Issue);
  optionalObject(row, 'RootIssueProjection', value => { issue(value, true); });
  row.Graph = graph(row.Graph, true);
  const history = object(row.Activity);
  list(history, 'Items', activity);
  nullable(history, 'NextCursor');
  boolean(history.HasMore);
  optionalObject(row, 'LatestAttempt', attempt);
  optionalObject(row, 'OpenReview', review);
  optionalObject(row, 'LatestDecision', decision);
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
