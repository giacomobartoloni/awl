//go:build !windows

package awl

import (
	"os"
	"syscall"
)

// flock holds an advisory exclusive lock until the returned release function runs.
func flock(path string) (func(), error) {
	return lockFile(path, false)
}

func tryFlock(path string) (func(), error) {
	return lockFile(path, true)
}

func lockFile(path string, nonblocking bool) (func(), error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	flags := syscall.LOCK_EX
	if nonblocking {
		flags |= syscall.LOCK_NB
	}
	if err = syscall.Flock(int(file.Fd()), flags); err != nil {
		file.Close()
		if nonblocking && (err == syscall.EWOULDBLOCK || err == syscall.EAGAIN) {
			return nil, nil
		}
		return nil, err
	}
	return func() {
		syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
		file.Close()
	}, nil
}
