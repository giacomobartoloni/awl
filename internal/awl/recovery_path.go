package awl

import (
	"fmt"
	"os"
	"path/filepath"
)

func recoveryPathError(path string, err error) error {
	return fail("RECOVERY_UNSAFE_PATH", fmt.Sprintf("recover cannot use storage parent %q as an accessible directory without symlinks or redirects: %v", path, err))
}

func recoveryPathChanged(path string) error {
	return fail("RECOVERY_PATH_CHANGED", fmt.Sprintf("recover detected a change to storage parent %q; retry after checking the binding", path))
}

func recoveryInstallError(err error) error {
	if os.IsExist(err) {
		return fail("RECOVERY_DESTINATION_EXISTS", "managed storage appeared during recover; it was not replaced")
	}
	return fail("RECOVERY_INSTALL_FAILED", fmt.Sprintf("recover cannot install storage exclusively: %v", err))
}

// Walk root first so each new directory has an already checked parent.
func recoveryComponents(path string) []string {
	parent := filepath.Dir(path)
	if parent == path {
		return []string{path}
	}
	return append(recoveryComponents(parent), path)
}

func validRecoveryPath(p project) bool {
	return cleanRepoPath(p.GitDir) && !pathWithin(p.Root, p.GitDir) && !pathWithin(p.Common, p.GitDir)
}

// Doctor only needs to know whether the local path can be considered for
// recovery. Missing ancestors are expected and opening the existing prefix
// must not create anything.
func canSuggestRecovery(p project) bool {
	if !validRecoveryPath(p) {
		return false
	}
	for path := filepath.Dir(p.GitDir); ; path = filepath.Dir(path) {
		if _, err := os.Lstat(path); os.IsNotExist(err) && filepath.Dir(path) != path {
			continue
		} else if err != nil {
			return false
		}
		parent, err := openRecoveryParent(path, false, p.Root, p.Common)
		if err != nil {
			return false
		}
		parent.close()
		return true
	}
}
