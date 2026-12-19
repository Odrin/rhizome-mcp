package querycursor

import (
	"errors"
	"fmt"
	"math"

	"rhizome-mcp/internal/domain"
	"rhizome-mcp/internal/ids"
	"rhizome-mcp/internal/pagination"
	"rhizome-mcp/internal/timeutil"
)

type Issue struct {
	Sort         string `json:"sort,omitempty"`
	PriorityRank int    `json:"priority_rank,omitempty"`
	IsClaimable  bool   `json:"is_claimable,omitempty"`
	SequenceNo   int64  `json:"sequence_no"`
	CreatedAt    string `json:"created_at,omitempty"`
	UpdatedAt    string `json:"updated_at,omitempty"`
}

type Search struct {
	Score      float64 `json:"score"`
	EntityType string  `json:"entity_type"`
	EntityID   string  `json:"entity_id"`
}

func DecodeIssue(encoded string, effectiveSort domain.IssueSortOrder) (Issue, error) {
	decoded, err := pagination.NewCodec[Issue](0).Decode(encoded)
	if err != nil {
		return Issue{}, cursorError("issue", err)
	}
	cursorSort := domain.IssueSortOrder(decoded.Sort)
	if cursorSort == "" {
		cursorSort = domain.IssueSortPriority
	}
	if !cursorSort.Valid() {
		return Issue{}, cursorError("issue", errors.New("invalid issue cursor sort"))
	}
	if cursorSort != effectiveSort {
		message := fmt.Sprintf("issue cursor sort %q does not match requested sort %q", cursorSort, effectiveSort)
		return Issue{}, domain.NewError(domain.CodeInvalidArgument, message, false,
			domain.Detail{Field: "cursor", Code: "INVALID_CURSOR", Message: message})
	}
	if decoded.SequenceNo < 1 {
		return Issue{}, cursorError("issue", errors.New("invalid issue cursor payload"))
	}
	switch effectiveSort {
	case domain.IssueSortPriority:
		if decoded.PriorityRank < 1 || decoded.PriorityRank > 4 {
			return Issue{}, cursorError("issue", errors.New("invalid issue cursor payload"))
		}
	case domain.IssueSortCreatedDesc:
		if _, err := timeutil.ParseStorageTimestamp(decoded.CreatedAt); err != nil {
			return Issue{}, cursorError("issue", errors.New("invalid issue cursor payload"))
		}
	case domain.IssueSortUpdatedDesc:
		if _, err := timeutil.ParseStorageTimestamp(decoded.UpdatedAt); err != nil {
			return Issue{}, cursorError("issue", errors.New("invalid issue cursor payload"))
		}
	case domain.IssueSortSequenceDesc:
	}
	return decoded, nil
}

func DecodeSearch(encoded string) (Search, error) {
	decoded, err := pagination.NewCodec[Search](0).Decode(encoded)
	if err != nil {
		return Search{}, cursorError("search", err)
	}
	if math.IsNaN(decoded.Score) || math.IsInf(decoded.Score, 0) || !domain.SearchEntityType(decoded.EntityType).Valid() {
		return Search{}, cursorError("search", errors.New("search cursor payload is invalid"))
	}
	if _, err := ids.ParseStrict(decoded.EntityID); err != nil {
		return Search{}, cursorError("search", errors.New("search cursor payload is invalid"))
	}
	return decoded, nil
}

func cursorError(kind string, err error) error {
	code := "MALFORMED_CURSOR"
	if errors.Is(err, pagination.ErrCursorTooLarge) {
		code = "CURSOR_TOO_LARGE"
	} else if errors.Is(err, pagination.ErrUnsupportedVersion) {
		code = "UNSUPPORTED_CURSOR_VERSION"
	}
	return domain.NewError(domain.CodeInvalidArgument, kind+" cursor is invalid", false,
		domain.Detail{Field: "cursor", Code: code})
}
