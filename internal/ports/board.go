package ports

import (
	"context"
	"time"

	"rhizome-mcp/internal/domain"
)

// LoadIssueDetailSnapshotCommand selects one issue and clock instant for a
// single-snapshot detail read.
type LoadIssueDetailSnapshotCommand struct {
	Identifier domain.IssueIdentifier
	Now        time.Time
}

// BoardSnapshotLoader reads the full bounded board aggregate within one
// storage snapshot.
type BoardSnapshotLoader interface {
	LoadBoardSnapshot(ctx context.Context, now time.Time) (domain.BoardResult, error)
}

// BoardWatermarkLoader reads a monotonic or state-derived board watermark within
// a single storage snapshot at now so live event streams can detect state
// changes cheaply, including clock-only lease expirations.
type BoardWatermarkLoader interface {
	LoadBoardWatermark(ctx context.Context, now time.Time) (string, error)
}

// IssueDetailSnapshotLoader reads one issue's full bounded detail aggregate
// within one storage snapshot.
type IssueDetailSnapshotLoader interface {
	LoadIssueDetailSnapshot(ctx context.Context, command LoadIssueDetailSnapshotCommand) (domain.IssueDetail, error)
}
