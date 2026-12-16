//go:build !windows

package awl

import "syscall"

func mkfifoForTest(path string) error { return syscall.Mkfifo(path, 0600) }
