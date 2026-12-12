//go:build darwin || linux

package awl

import (
	"errors"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

const recoveryDirFlags = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC

type recoveryParent struct {
	path string
	dirs []*os.File
}

func (p *recoveryParent) close() {
	for _, dir := range p.dirs {
		dir.Close()
	}
}

func (p *recoveryParent) fd() int { return int(p.dirs[len(p.dirs)-1].Fd()) }

func openRecoveryParent(path string, create bool, excluded ...string) (*recoveryParent, error) {
	var excludedDirs []os.FileInfo
	for _, path := range excluded {
		info, err := os.Stat(path)
		if err != nil {
			return nil, recoveryPathError(path, err)
		}
		excludedDirs = append(excludedDirs, info)
	}
	p := &recoveryParent{path: path}
	for _, component := range recoveryComponents(path) {
		fd, name := unix.AT_FDCWD, component
		if len(p.dirs) != 0 {
			fd, name = p.fd(), filepath.Base(component)
		}
		child, err := unix.Openat(fd, name, recoveryDirFlags, 0)
		if create && len(p.dirs) != 0 && errors.Is(err, unix.ENOENT) {
			err = unix.Mkdirat(fd, name, 0700)
			if err == nil || errors.Is(err, unix.EEXIST) {
				child, err = unix.Openat(fd, name, recoveryDirFlags, 0)
			}
		}
		if err != nil {
			p.close()
			return nil, recoveryPathError(component, err)
		}
		dir := os.NewFile(uintptr(child), component)
		p.dirs = append(p.dirs, dir)
		if len(excludedDirs) != 0 {
			info, err := dir.Stat()
			if err != nil {
				p.close()
				return nil, recoveryPathError(component, err)
			}
			for _, excluded := range excludedDirs {
				if os.SameFile(info, excluded) {
					p.close()
					return nil, fail("RECOVERY_UNSAFE_PATH", "recover storage must be outside the source worktree and its Git directory")
				}
			}
		}
	}
	return p, nil
}

func (p *recoveryParent) recheck() error {
	current, err := openRecoveryParent(p.path, false)
	if err != nil {
		return recoveryPathChanged(p.path)
	}
	defer current.close()
	for i, dir := range p.dirs {
		before, firstErr := dir.Stat()
		after, secondErr := current.dirs[i].Stat()
		if firstErr != nil || secondErr != nil || !os.SameFile(before, after) {
			return recoveryPathChanged(dir.Name())
		}
	}
	return nil
}

func (p *recoveryParent) install(source, dest string, confirm func() error) error {
	if err := p.recheck(); err != nil {
		return err
	}
	name := ".awl-recover-" + filepath.Base(source)
	if err := unix.Mkdirat(p.fd(), name, 0700); err != nil {
		return fail("RECOVERY_STAGE_FAILED", "recover cannot create the private installation directory: "+err.Error())
	}
	fd, err := unix.Openat(p.fd(), name, recoveryDirFlags, 0)
	if err != nil {
		return recoveryInstallError(err)
	}
	defer unix.Close(fd)
	// Only remove the private container when empty. On interruption or a
	// copy failure, the exclusive destination remains absent.
	defer unix.Unlinkat(p.fd(), name, unix.AT_REMOVEDIR)
	if err := unix.Mkdirat(fd, "store", 0700); err != nil {
		return recoveryInstallError(err)
	}
	store, err := unix.Openat(fd, "store", recoveryDirFlags, 0)
	if err != nil {
		return recoveryInstallError(err)
	}
	defer unix.Close(store)
	if err := copyRecoveryStore(store, source); err != nil {
		return recoveryInstallError(err)
	}
	if err := confirm(); err != nil {
		return err
	}
	if err := p.recheck(); err != nil {
		return err
	}
	if err := renameRecoveryAt(fd, "store", p.fd(), dest); err != nil {
		return recoveryInstallError(err)
	}
	return p.recheck()
}

func copyRecoveryStore(dest int, source string) error {
	entries, err := os.ReadDir(source)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		path := filepath.Join(source, name)
		switch {
		case entry.IsDir():
			if err := unix.Mkdirat(dest, name, 0700); err != nil {
				return err
			}
			fd, err := unix.Openat(dest, name, recoveryDirFlags, 0)
			if err != nil {
				return err
			}
			err = copyRecoveryStore(fd, path)
			unix.Close(fd)
			if err != nil {
				return err
			}
		case entry.Type().IsRegular():
			if err := copyRecoveryFile(dest, name, path); err != nil {
				return err
			}
		default:
			return &os.PathError{Op: "copy unexpected recovery entry", Path: path, Err: os.ErrInvalid}
		}
	}
	return nil
}

func copyRecoveryFile(dest int, name, source string) error {
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	fd, err := unix.Openat(dest, name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return err
	}
	out := os.NewFile(uintptr(fd), name)
	_, copyErr := io.Copy(out, in)
	return errors.Join(copyErr, out.Close())
}
