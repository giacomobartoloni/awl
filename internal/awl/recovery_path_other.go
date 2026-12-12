//go:build !linux && !darwin && !windows

package awl

type recoveryParent struct{}

func openRecoveryParent(string, bool, ...string) (*recoveryParent, error) {
	return nil, fail("RECOVERY_INSTALL_FAILED", "recover requires secure exclusive directory installation on this platform")
}

func (*recoveryParent) close()                                     {}
func (*recoveryParent) recheck() error                             { return nil }
func (*recoveryParent) install(string, string, func() error) error { return nil }
