package timeutil

import (
	"errors"
	"time"
)

func ParseStorageTimestamp(value string) (time.Time, error) {
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return time.Time{}, err
	}
	if _, offset := parsed.Zone(); offset != 0 {
		return time.Time{}, errors.New("storage timestamp must be UTC")
	}
	return parsed.UTC(), nil
}
