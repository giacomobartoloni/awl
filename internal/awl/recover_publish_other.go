//go:build !linux && !darwin && !windows

package awl

import "errors"

func publishRecoveredStore(from, to string) error {
	return errors.New("exclusive directory rename is unsupported on this platform")
}
