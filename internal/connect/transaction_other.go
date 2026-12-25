//go:build !darwin && !linux && !windows

package connect

import (
	"errors"
	"os"
)

type configDirectory struct{}
type configStage struct{ file *os.File }

func openConfigDirectory(string) (*configDirectory, error) {
	return nil, errors.New("secure config writes are unsupported on this platform")
}

func (*configDirectory) Close() error {
	return errors.New("secure config writes are unsupported on this platform")
}

func (*configDirectory) sync() error {
	return errors.New("secure config writes are unsupported on this platform")
}

func (*configDirectory) openSource(string) (*os.File, error) {
	return nil, errors.New("secure config writes are unsupported on this platform")
}

func (*configDirectory) sourceMatches(string, *os.File) error {
	return errors.New("secure config writes are unsupported on this platform")
}

func (*configDirectory) createStage(bool) (*configStage, error) {
	return nil, errors.New("secure config writes are unsupported on this platform")
}

func (*configStage) publish(string, bool) error {
	return errors.New("secure config writes are unsupported on this platform")
}

func (*configStage) sync() error {
	return errors.New("secure config writes are unsupported on this platform")
}

func (*configStage) Close() error {
	return errors.New("secure config writes are unsupported on this platform")
}
