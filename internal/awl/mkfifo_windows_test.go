//go:build windows

package awl

import "errors"

func mkfifoForTest(path string) error { return errors.New("mkfifo unsupported on Windows") }
