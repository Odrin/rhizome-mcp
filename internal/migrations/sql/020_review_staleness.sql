ALTER TABLE review_requests ADD COLUMN known_stale INTEGER NOT NULL DEFAULT 0
    CHECK (known_stale IN (0, 1));

ALTER TABLE review_requests ADD COLUMN approval_stale INTEGER NOT NULL DEFAULT 0
    CHECK (approval_stale IN (0, 1));

UPDATE review_requests
SET known_stale = 1, approval_stale = 1
WHERE target_event_id > (SELECT COALESCE(MAX(id), 0) FROM issue_events)
   OR EXISTS (
       SELECT 1 FROM issue_events AS requested
       WHERE requested.issue_id = review_requests.issue_id
         AND requested.event_type = 'review_requested'
         AND requested.id <= review_requests.target_event_id
         AND json_extract(requested.payload, '$.request_id') = review_requests.id
   );

CREATE INDEX idx_review_requests_unmarked_event
ON review_requests(target_event_id)
WHERE known_stale = 0;

CREATE TRIGGER issue_events_preserve_future_review_staleness
BEFORE INSERT ON issue_events
BEGIN
    UPDATE review_requests SET known_stale = 1, approval_stale = 1
    WHERE known_stale = 0
      AND target_event_id > (SELECT COALESCE(MAX(id), 0) FROM issue_events);
END;

CREATE TRIGGER review_requests_approval_stale_immutable
BEFORE UPDATE OF approval_stale ON review_requests
WHEN OLD.approval_stale = 1 AND NEW.approval_stale = 0
BEGIN
    SELECT RAISE(ABORT, 'known approval staleness cannot be cleared');
END;

CREATE TRIGGER review_requests_known_stale_immutable
BEFORE UPDATE OF known_stale ON review_requests
WHEN OLD.known_stale = 1 AND NEW.known_stale = 0
BEGIN
    SELECT RAISE(ABORT, 'known review staleness cannot be cleared');
END;
