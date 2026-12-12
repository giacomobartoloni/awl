package awl

import (
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

type recoveryParent struct {
	path string
	dirs []windows.Handle
}

func (p *recoveryParent) close() {
	for i := len(p.dirs) - 1; i >= 0; i-- {
		windows.CloseHandle(p.dirs[i])
	}
}

func openRecoveryParent(path string, create bool, excluded ...string) (*recoveryParent, error) {
	p := &recoveryParent{path: path}
	for _, component := range recoveryComponents(path) {
		name := filepath.Base(component)
		for _, path := range excluded {
			if strings.EqualFold(component, path) {
				p.close()
				return nil, fail("RECOVERY_UNSAFE_PATH", "recover storage must be outside the source worktree and its Git directory")
			}
		}
		if len(p.dirs) > 0 && !validRecoveryWindowsName(name) {
			p.close()
			return nil, recoveryPathError(component, os.ErrInvalid)
		}
		dir, err := lockRecoveryDirectory(component)
		if create && len(p.dirs) > 0 && os.IsNotExist(err) {
			err = os.Mkdir(component, 0700)
			if err == nil || os.IsExist(err) {
				dir, err = lockRecoveryDirectory(component)
			}
		}
		if err != nil {
			p.close()
			return nil, recoveryPathError(component, err)
		}
		p.dirs = append(p.dirs, dir)
	}
	return p, nil
}

func validRecoveryWindowsName(name string) bool {
	return filepath.IsLocal(name) && !strings.Contains(name, ":") && !strings.HasSuffix(name, ".") && !strings.HasSuffix(name, " ")
}

func lockRecoveryDirectory(path string) (windows.Handle, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	// Deny delete sharing so a checked ancestor cannot be moved or removed
	// while a later operation uses its path.
	dir, err := windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return 0, err
	}
	var info windows.ByHandleFileInformation
	err = windows.GetFileInformationByHandle(dir, &info)
	if err == nil && (info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 || info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0) {
		err = os.ErrInvalid
	}
	if err != nil {
		windows.CloseHandle(dir)
	}
	return dir, err
}

func (p *recoveryParent) recheck() error { return nil }

func (p *recoveryParent) install(source, dest string, confirm func() error) error {
	if !validRecoveryWindowsName(dest) {
		return fail("RECOVERY_UNSAFE_PATH", "recover requires an ordinary Windows storage name")
	}
	container, err := os.MkdirTemp(p.path, ".awl-recover-")
	if err != nil {
		return recoveryInstallError(err)
	}
	defer os.Remove(container) // Remove only an empty container.
	dir, err := lockRecoveryDirectory(container)
	if err != nil {
		return recoveryInstallError(err)
	}
	defer windows.CloseHandle(dir)
	stage := filepath.Join(container, "store")
	if err := os.CopyFS(stage, os.DirFS(source)); err != nil {
		return recoveryInstallError(err)
	}
	if err := confirm(); err != nil {
		return err
	}
	target := filepath.Join(p.path, dest)
	if err := publishRecoveredStore(stage, target); err != nil {
		if _, statErr := os.Lstat(target); statErr == nil {
			return recoveryInstallError(os.ErrExist)
		}
		return recoveryInstallError(err)
	}
	return nil
}
