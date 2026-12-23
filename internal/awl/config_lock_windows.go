//go:build windows

package awl

import (
	"os"
	"syscall"
	"unsafe"
)

var (
	kernel32DLL      = syscall.NewLazyDLL("kernel32.dll")
	lockFileExProc   = kernel32DLL.NewProc("LockFileEx")
	unlockFileExProc = kernel32DLL.NewProc("UnlockFileEx")
)

// flock uses a blocking, one-byte Windows file lock. The lock is released if
// the process terminates, and the handle remains open for the lock's lifetime.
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

	var overlapped syscall.Overlapped
	flags := uintptr(0x2) // LOCKFILE_EXCLUSIVE_LOCK
	if nonblocking {
		flags |= 0x1 // LOCKFILE_FAIL_IMMEDIATELY
	}
	locked, _, callErr := lockFileExProc.Call(
		file.Fd(), flags, 0, 1, 0, uintptr(unsafe.Pointer(&overlapped)),
	)
	if locked == 0 {
		file.Close()
		if nonblocking && callErr == syscall.Errno(33) { // ERROR_LOCK_VIOLATION
			return nil, nil
		}
		return nil, callErr
	}
	return func() {
		unlockFileExProc.Call(file.Fd(), 0, 1, 0, uintptr(unsafe.Pointer(&overlapped)))
		file.Close()
	}, nil
}
