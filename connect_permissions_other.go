//go:build !darwin && !linux && !windows

package main

import (
	"errors"
	"os"
)

func createPrivateConfigTemp(string) (*os.File, error) {
	return nil, errors.New("secure config writes are unsupported on this platform")
}

func captureConfigSecurity(*os.File) (func(*os.File) error, error) {
	return nil, errors.New("secure config writes are unsupported on this platform")
}
