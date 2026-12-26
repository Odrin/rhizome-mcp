//go:build !darwin && !linux && !windows

package connect

import (
	"errors"
	"os"
)

func captureConfigSecurity(*os.File) (configSecurity, error) {
	return configSecurity{}, errors.New("secure config writes are unsupported on this platform")
}

func setNewConfigSecurity(*os.File) error {
	return errors.New("secure config writes are unsupported on this platform")
}
