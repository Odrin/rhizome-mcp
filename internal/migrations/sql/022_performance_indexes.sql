CREATE INDEX idx_events_issue_created_id
ON issue_events(issue_id, created_at DESC, id ASC);

CREATE INDEX idx_review_requests_issue_created_id
ON review_requests(issue_id, created_at DESC, id ASC);

CREATE INDEX idx_decisions_issue_created_id
ON decisions(issue_id, created_at DESC, id ASC);

CREATE INDEX idx_attempts_issue_finished_id
ON work_attempts(issue_id, finished_at DESC, id ASC);
