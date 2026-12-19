package compose

import (
	"context"
	"errors"
	"testing"
)

func TestFailedOpenJoinsCleanupError(t *testing.T) {
	openErr := errors.New("compose failed")
	closeErr := errors.New("close failed")
	run := func() (err error) {
		defer joinFailedOpenClose(&err, func(context.Context) error { return closeErr })
		return openErr
	}
	err := run()
	if !errors.Is(err, openErr) || !errors.Is(err, closeErr) {
		t.Fatalf("joined error = %v", err)
	}
}
