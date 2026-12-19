CREATE TABLE review_approval_staleness (
    approval_id TEXT PRIMARY KEY REFERENCES review_approvals(id)
) STRICT;

UPDATE review_requests SET known_stale = 1
WHERE status IN ('open', 'claimed') AND approval_stale = 1 AND known_stale = 0;

CREATE TRIGGER review_approval_staleness_immutable_update
BEFORE UPDATE ON review_approval_staleness
BEGIN
    SELECT RAISE(ABORT, 'review approval staleness is immutable');
END;

CREATE TRIGGER review_approval_staleness_immutable_delete
BEFORE DELETE ON review_approval_staleness
BEGIN
    SELECT RAISE(ABORT, 'review approval staleness is never deleted');
END;
