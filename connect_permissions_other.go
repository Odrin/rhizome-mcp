//go:build !darwin && !linux && !windows

package main

import (
	"errors"
	"os"
)

func createPrivateConfigTemp(string, bool) (*os.File, error) {
	return nil, errors.New("secure config writes are unsupported on this platform")
}

func removeOpenConfigTemp(*os.File) error {
	return errors.New("secure config writes are unsupported on this platform")
}

func captureConfigSecurity(*os.File) (func(*os.File) error, error) {
	return nil, errors.New("secure config writes are unsupported on this platform")
}

func setNewConfigSecurity(*os.File) error {
	return errors.New("secure config writes are unsupported on this platform")
}
