package awl

import (
	"bufio"
	"context"
	"encoding/hex"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Stream large read-only Git responses without changing the bounded capture
// policy used by other Git operations. The consumer must read complete records;
// on error cancel and reap the child before returning.
func readGitStream(ctx context.Context, dir string, args []string, consume func(io.Writer, *bufio.Reader) error) error {
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(child, "git", append([]string{"--git-dir=" + dir}, args...)...)
	cmd.Env = gitEnv(localInspectionEnv())
	cmd.WaitDelay = 2 * time.Second
	stderr := &boundedOutput{limit: gitStderrLimit}
	cmd.Stderr = stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	defer out.Close()
	if err := cmd.Start(); err != nil {
		return err
	}
	reader := bufio.NewReaderSize(out, 64<<10)
	readErr := consume(in, reader)
	closeErr := in.Close()
	if readErr == nil && closeErr != nil {
		readErr = closeErr
	}
	if readErr == nil {
		if _, err := reader.ReadByte(); err == nil {
			readErr = fail("MANAGED_REPO_CORRUPT", "unexpected trailing Git stream output")
		} else if err != io.EOF {
			readErr = err
		}
	}
	if readErr != nil {
		cancel()
	}
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if readErr != nil {
		return readErr
	}
	if stderr.overflow {
		return fail("GIT_OUTPUT_LIMIT", "Git command stderr exceeded the bounded capture limit")
	}
	if waitErr != nil {
		return fmt.Errorf("git %q failed: %w: %s", args, waitErr, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// Requests contain only full object IDs from the captured managed tree.
// The batch header declares the exact payload size before allocation.
func readBatchBlob(in io.Writer, out *bufio.Reader, oid string, maxBytes int) ([]byte, error) {
	if len(oid) != 40 && len(oid) != 64 {
		return nil, fail("MANAGED_REPO_CORRUPT", "invalid Git object ID")
	}
	if _, err := hex.DecodeString(oid); err != nil {
		return nil, fail("MANAGED_REPO_CORRUPT", "invalid Git object ID")
	}
	if _, err := fmt.Fprintln(in, oid); err != nil {
		return nil, err
	}
	header, err := out.ReadSlice('\n')
	if err != nil {
		return nil, err
	}
	fields := strings.Fields(string(header))
	if len(fields) != 3 || fields[0] != oid || fields[1] != "blob" {
		return nil, fail("MANAGED_REPO_CORRUPT", "unexpected Git batch blob header")
	}
	size, err := strconv.ParseInt(fields[2], 10, 64)
	if err != nil || size < 0 {
		return nil, fail("MANAGED_REPO_CORRUPT", "invalid Git batch blob size")
	}
	if size > int64(maxBytes) {
		return nil, fail("SEARCH_LIMIT", "document exceeds structural parser byte limit")
	}
	body := make([]byte, int(size))
	if _, err := io.ReadFull(out, body); err != nil {
		return nil, err
	}
	if separator, err := out.ReadByte(); err != nil || separator != '\n' {
		return nil, fail("MANAGED_REPO_CORRUPT", "invalid Git batch blob terminator")
	}
	return body, nil
}

// Index construction consumes one source at a time. Unlike interactive
// scanning, the total number and size of documents are not output budgets.
func scanIndexBlobs(ctx context.Context, label string, p project, blobs []documentBlob, visit func(path, body string) error) error {
	if len(blobs) == 0 {
		return searchScanError(ctx, ctx.Err())
	}
	bar := newProgress(ctx, label, int64(len(blobs)), false)
	bar.update(0)
	defer bar.finish()
	err := readGitStream(ctx, p.GitDir, []string{"cat-file", "--batch"}, func(in io.Writer, out *bufio.Reader) error {
		for i, blob := range blobs {
			if err := ctx.Err(); err != nil {
				return err
			}
			if !utf8.ValidString(blob.path) {
				return fail("INVALID_CONTENT", "document path is not valid UTF-8")
			}
			raw, err := readBatchBlob(in, out, blob.oid, maxStructuralDocumentBytes)
			if err != nil {
				return err
			}
			if !utf8.Valid(raw) {
				return fail("INVALID_CONTENT", "document is not valid UTF-8")
			}
			if err := visit(blob.path, string(raw)); err != nil {
				return err
			}
			bar.update(int64(i + 1))
		}
		return nil
	})
	if ctx.Err() != nil {
		return fail("SEARCH_LIMIT", "index refresh deadline exceeded")
	}
	return err
}
