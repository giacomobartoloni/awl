package awl

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// A symlinked or non-regular canonical binding must never be followed or block
// resolution, regardless of which command resolves project configuration.
func TestCLIContractCanonicalBindingMustBeOrdinaryFile(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, c testCLI, localPath string)
	}{
		{
			name: "symlink",
			setup: func(t *testing.T, c testCLI, localPath string) {
				target := filepath.Join(filepath.Dir(c.Source), "redirected.yaml")
				data, err := os.ReadFile(localPath)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(target, data, 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.Remove(localPath); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, localPath); err != nil {
					t.Skipf("symlinks unavailable: %v", err)
				}
			},
		},
		{
			name: "fifo",
			setup: func(t *testing.T, c testCLI, localPath string) {
				if runtime.GOOS == "windows" {
					t.Skip("named pipes are not created with mkfifo on Windows")
				}
				if err := os.Remove(localPath); err != nil {
					t.Fatal(err)
				}
				if runtime.GOOS == "windows" {
					t.Skip("named pipes are not created with mkfifo on Windows")
				}
				if err := mkfifoForTest(localPath); err != nil {
					t.Skipf("mkfifo unavailable: %v", err)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := fixture(t)
			c.mustCall(t, nil, "init", "--slug", "demo", "--remote", "git@example.invalid:demo.git", "--json")
			localPath := filepath.Join(c.Source, ".git", "awl", "local.yaml")
			tc.setup(t, c, localPath)
			for _, args := range [][]string{
				{"ls", "--json"},
				{"read", "Docs/one.md", "--json"},
				{"doctor", "--json"},
				{"init", "--json"},
				{"remote", "add", "git@example.invalid:other.git", "--json"},
				{"remote", "set-branch", "worklog/awl", "--json"},
				{"recover", "--json"},
			} {
				done := make(chan struct{})
				var code int
				var out []byte
				go func(args []string) {
					code, out, _ = c.call(nil, args...)
					close(done)
				}(args)
				select {
				case <-done:
				case <-time.After(10 * time.Second):
					t.Fatalf("command %v blocked on unsafe canonical binding", args)
				}
				if code == 0 || !bytes.Contains(out, []byte("UNSAFE_PATH")) {
					t.Fatalf("command %v accepted unsafe canonical binding: %d %s", args, code, out)
				}
			}
		})
	}
}

// A configuration directory replaced by a symlink is rejected before reading
// the binding file it would point to.
func TestCLIContractCanonicalConfigDirectoryCannotBeSymlink(t *testing.T) {
	c := fixture(t)
	c.mustCall(t, nil, "init", "--slug", "demo", "--json")
	c.mustCall(t, []byte("present"), "create", "Docs/one.md", "--json")
	configDir := filepath.Join(c.Source, ".git", "awl")
	realDir := filepath.Join(filepath.Dir(c.Source), "real-awl-config")
	if err := os.Rename(configDir, realDir); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realDir, configDir); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	rc, out, _ := c.call(nil, "read", "Docs/one.md", "--json")
	if rc == 0 || !bytes.Contains(out, []byte("UNSAFE_PATH")) {
		t.Fatalf("symlinked configuration directory accepted: %d %s", rc, out)
	}
	// init's preflight must not read through the symlinked directory either.
	rc, out, _ = c.call(nil, "init", "--json")
	if rc == 0 || !bytes.Contains(out, []byte("UNSAFE_PATH")) {
		t.Fatalf("init preflight followed a symlinked configuration directory: %d %s", rc, out)
	}
}
