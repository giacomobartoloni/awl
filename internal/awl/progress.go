package awl

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/dustin/go-humanize"
	"golang.org/x/term"
)

type progressKey struct{}

// Progress belongs to one synchronous CLI operation. Keep it off response streams.
func (c *cli) withProgress(ctx context.Context) context.Context {
	f, ok := c.stderr.(*os.File)
	if c.jsonOut || !ok || os.Getenv("TERM") == "dumb" || !term.IsTerminal(int(f.Fd())) {
		return ctx
	}
	return context.WithValue(ctx, progressKey{}, c.stderr)
}

func progressMessage(ctx context.Context, message string) {
	if out, ok := ctx.Value(progressKey{}).(io.Writer); ok {
		fmt.Fprintln(out, message)
	}
}

type progressBar struct {
	out           io.Writer
	label         string
	total, done   int64
	bytes         bool
	started, last time.Time
}

func newProgress(ctx context.Context, label string, total int64, bytes bool) *progressBar {
	out, _ := ctx.Value(progressKey{}).(io.Writer)
	return &progressBar{out: out, label: label, total: total, bytes: bytes, started: time.Now()}
}

func (b *progressBar) update(done int64) {
	b.done = done
	if b.out != nil && time.Since(b.last) >= 100*time.Millisecond {
		b.render()
	}
}

func (b *progressBar) Write(p []byte) (int, error) {
	b.update(b.done + int64(len(p)))
	return len(p), nil
}

func (b *progressBar) finish() {
	if b.out != nil && !b.last.IsZero() {
		b.render()
		fmt.Fprintln(b.out)
	}
}

func (b *progressBar) render() {
	b.last = time.Now()
	format := func(n int64) string {
		if b.bytes {
			return humanize.IBytes(uint64(n))
		}
		return fmt.Sprint(n)
	}
	if b.total <= 0 {
		fmt.Fprintf(b.out, "\r\033[K%s %s", b.label, format(b.done))
		return
	}
	const width = 18
	percent := min(100, b.done*100/b.total)
	filled := min(width, int(b.done*width/b.total))
	eta := ""
	elapsed := b.last.Sub(b.started)
	if elapsed >= 3*time.Second && b.done > 0 && b.done < b.total {
		seconds := elapsed.Seconds() * float64(b.total-b.done) / float64(b.done)
		if seconds >= 1 && seconds < 86400 {
			eta = " ETA " + (time.Duration(seconds) * time.Second).String()
		}
	}
	fmt.Fprintf(b.out, "\r\033[K%s [%s%s] %3d%% %s/%s%s", b.label, strings.Repeat("=", filled), strings.Repeat(" ", width-filled), percent, format(b.done), format(b.total), eta)
}
