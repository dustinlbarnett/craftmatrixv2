package logstore

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"
)

// Tee is a slog.Handler that passes records on, and also keeps them for a Set.
// It never blocks and never fails, because the store logs its own problems.
type Tee struct {
	next, text slog.Handler
	out        *teeOutput
}

type teeOutput struct {
	lines   chan Line
	dropped atomic.Int64
}

// line collects the text of one record.
type line struct{ out *teeOutput }

func (w line) Write(b []byte) (int, error) {
	select {
	case w.out.lines <- Line{Time: time.Now(), Stream: Stdout, Text: string(bytes.TrimSpace(b))}:
	default:
		w.out.dropped.Add(1)
	}
	return len(b), nil
}

// NewTee wraps the handler that writes to the console. Records wait in memory
// until Run is called.
func NewTee(next slog.Handler) *Tee {
	out := &teeOutput{lines: make(chan Line, 4096)}
	text := slog.NewTextHandler(line{out}, &slog.HandlerOptions{Level: slog.LevelInfo, ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
		if len(groups) == 0 && a.Key == slog.TimeKey {
			return slog.Attr{} // every line has its own
		}
		if a.Key == "setup_token" { // only for those who can read the console
			return slog.String(a.Key, "hidden")
		}
		return a
	}})
	return &Tee{next: next, text: text, out: out}
}

func (t *Tee) Enabled(ctx context.Context, l slog.Level) bool { return t.next.Enabled(ctx, l) }

func (t *Tee) Handle(ctx context.Context, r slog.Record) error {
	if t.text.Enabled(ctx, r.Level) {
		_ = t.text.Handle(ctx, r)
	}
	return t.next.Handle(ctx, r)
}

func (t *Tee) WithAttrs(a []slog.Attr) slog.Handler {
	return &Tee{t.next.WithAttrs(a), t.text.WithAttrs(a), t.out}
}

func (t *Tee) WithGroup(name string) slog.Handler {
	return &Tee{t.next.WithGroup(name), t.text.WithGroup(name), t.out}
}

// Run stores the records in set until ctx ends, and then what is left.
func (t *Tee) Run(ctx context.Context, set *Set) {
	for {
		select {
		case x := <-t.out.lines:
			t.store(set, x)
		case <-ctx.Done():
			for {
				select {
				case x := <-t.out.lines:
					t.store(set, x)
				default:
					set.Flush()
					return
				}
			}
		}
	}
}

func (t *Tee) store(set *Set, x Line) {
	lines := []Line{x}
	if n := t.out.dropped.Swap(0); n > 0 {
		lines = append(lines, Line{Time: x.Time, Stream: Stderr, Text: fmt.Sprintf("level=WARN msg=\"%d more lines were not kept\"", n)})
	}
	if err := set.Append(lines, nil); err != nil && !strings.Contains(err.Error(), ErrPaused.Error()) {
		// Not through slog, which would come back here.
		_ = t.next.Handle(context.Background(), slog.NewRecord(time.Now(), slog.LevelError, "the program's own log could not be stored: "+err.Error(), 0))
	}
}
