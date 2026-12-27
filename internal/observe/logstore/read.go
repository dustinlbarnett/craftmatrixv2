package logstore

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"iter"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	// maxPage limits the text in one page, whatever number of lines was asked for.
	maxPage = 4 << 20
	// searchTime ends a search that finds little. The cursor continues it.
	searchTime = 25 * time.Second
)

// ErrCursor means that a cursor was not made by Read.
var ErrCursor = errors.New("the cursor is not valid")

// Query selects lines. Zero times mean no limit.
type Query struct {
	From, To time.Time
	Text     string // plain text, ignoring case
	Limit    int
	Cursor   string
}

// Page is the LogPage schema.
type Page struct {
	Items      []Line  `json:"items"`
	NextCursor *string `json:"next_cursor"`
	Gaps       []Gap   `json:"gaps"`
}

// part is a block to read, compressed or open.
type part struct {
	block
	text []byte // of the open block, or its end if that is enough
}

// parts returns the blocks that can hold lines between two times.
func (l *Set) parts(from, to int64) ([]part, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []part
	for _, b := range l.blocks {
		if b.last >= from && b.first <= to {
			out = append(out, part{block: b})
		}
	}
	if o := l.open; o != nil && l.last >= from && o.first <= to && o.size > 0 {
		text := o.tail[:len(o.tail):len(o.tail)]
		if at, ok := lineTime(text); !ok || at > from && int64(len(text)) < o.size {
			var err error
			if text, err = o.text(); err != nil {
				return nil, fmt.Errorf("stored log %s: %w", o.name(), err)
			}
		}
		out = append(out, part{block{day: o.day, first: o.first, last: l.last}, text})
	}
	return out, nil
}

// content returns the lines of a part. A block that expired just now is empty.
func (l *Set) content(p part) ([]byte, error) {
	if p.text != nil {
		return p.text, nil
	}
	b, err := l.read(p.block)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("stored log %s: %w", p.name(), err)
	}
	return b, nil
}

func backward(b []byte) iter.Seq[[]byte] {
	return func(yield func([]byte) bool) {
		for len(b) > 0 {
			b = b[:len(b)-1]
			at := bytes.LastIndexByte(b, '\n') + 1
			if !yield(b[at:]) {
				return
			}
			b = b[:at]
		}
	}
}

func bounds(from, to time.Time) (int64, int64) {
	a, b := int64(0), int64(1<<63-1)
	if !from.IsZero() {
		a = max(0, clamp(from))
	}
	if !to.IsZero() {
		b = clamp(to)
	}
	return a, b
}

// clamp is UnixNano for any year.
func clamp(t time.Time) int64 {
	switch {
	case t.Year() < 1970:
		return 0
	case t.Year() > 2200:
		return 1<<63 - 1
	}
	return t.UnixNano()
}

// Read returns the newest matching lines, oldest first.
func (l *Set) Read(ctx context.Context, q Query) (Page, error) {
	from, to := bounds(q.From, q.To)
	top := to
	if q.Cursor != "" {
		at, err := strconv.ParseInt(q.Cursor, 10, 64)
		if err != nil || at <= 0 {
			return Page{}, ErrCursor
		}
		top = min(top, at-1)
	}
	if q.Limit <= 0 {
		q.Limit = 500
	}
	find := strings.ToLower(q.Text)
	out := Page{Items: []Line{}, Gaps: []Gap{}}
	bottom := from
	size, end := 0, time.Now().Add(searchTime)
	more := func(at int64) {
		s := strconv.FormatInt(at, 10)
		out.NextCursor, bottom = &s, at
	}
	parts, err := l.parts(from, top)
	if err != nil {
		return Page{}, err
	}
search:
	for _, p := range slices.Backward(parts) {
		if err := ctx.Err(); err != nil {
			return Page{}, err
		}
		if time.Now().After(end) {
			more(p.last + 1)
			break
		}
		b, err := l.content(p)
		if err != nil {
			return Page{}, err
		}
		if find != "" && !strings.Contains(strings.ToLower(string(b)), find) {
			continue
		}
		for raw := range backward(b) {
			at, ok := lineTime(raw)
			if !ok || at > top {
				continue
			}
			if at < from {
				break search
			}
			if find != "" && !strings.Contains(strings.ToLower(string(raw[lineHead:])), find) {
				continue
			}
			if len(out.Items) == q.Limit || size > maxPage {
				more(out.Items[len(out.Items)-1].Time.UnixNano())
				break search
			}
			x, _ := parseLine(raw)
			out.Items = append(out.Items, x)
			size += len(x.Text)
		}
	}
	slices.Reverse(out.Items)
	out.Gaps = l.gaps(bottom, top)
	return out, nil
}

// gaps returns those that touch a range of time.
func (l *Set) gaps(from, to int64) []Gap {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := []Gap{}
	for _, g := range l.state.Gaps {
		if g.From.UnixNano() <= to && (g.To == nil || g.To.UnixNano() >= from) {
			out = append(out, g)
		}
	}
	return out
}

// After returns the oldest lines after a time, and a channel that closes when
// there are more.
func (l *Set) After(at time.Time, limit int) ([]Line, <-chan struct{}, error) {
	l.mu.Lock()
	changed := l.notify
	l.mu.Unlock()
	var out []Line
	from := clamp(at) + 1
	parts, err := l.parts(from, 1<<63-1)
	if err != nil {
		return nil, nil, err
	}
	for _, p := range parts {
		b, err := l.content(p)
		if err != nil {
			return nil, nil, err
		}
		for raw := range forward(b, from) {
			if x, ok := parseLine(raw); ok {
				out = append(out, x)
			}
			if len(out) == limit {
				return out, changed, nil
			}
		}
	}
	return out, changed, nil
}

// forward returns the lines from a time on. It finds the first one by halving,
// because those who follow a log only want its end.
func forward(b []byte, from int64) iter.Seq[[]byte] {
	lo, hi := 0, len(b) // starts of lines
	for lo < hi {
		mid := bytes.LastIndexByte(b[:(lo+hi)/2], '\n') + 1
		if mid < lo {
			mid = lo
		}
		next := mid + bytes.IndexByte(b[mid:], '\n') + 1
		if at, ok := lineTime(b[mid : next-1]); ok && at >= from {
			hi = mid
		} else {
			lo = next
		}
	}
	b = b[lo:]
	return func(yield func([]byte) bool) {
		for len(b) > 0 {
			n := bytes.IndexByte(b, '\n')
			if n < 0 || !yield(b[:n]) {
				return
			}
			b = b[n+1:]
		}
	}
}

// Text writes all lines of a time range as plain text, with a note at each gap.
func (l *Set) Text(ctx context.Context, w io.Writer, from, to time.Time) error {
	a, b := bounds(from, to)
	gaps := l.gaps(a, b)
	note := func(before int64) error {
		for len(gaps) > 0 && gaps[0].From.UnixNano() <= before {
			g, end := gaps[0], "now"
			gaps = gaps[1:]
			if g.To != nil {
				end = g.To.Format(time.RFC3339)
			}
			why := map[string]string{LowDisk: "the disk was almost full", AgentStopped: "the agent was not running"}[g.Reason]
			if _, err := fmt.Fprintf(w, "[No log from %s until %s, because %s]\n", g.From.Format(time.RFC3339), end, why); err != nil {
				return err
			}
		}
		return nil
	}
	var line []byte
	parts, err := l.parts(a, b)
	if err != nil {
		return err
	}
	for _, p := range parts {
		if err := ctx.Err(); err != nil {
			return err
		}
		text, err := l.content(p)
		if err != nil {
			return err
		}
		for raw := range forward(text, a) {
			at, ok := lineTime(raw)
			if !ok {
				continue
			}
			if at > b {
				break
			}
			if err := note(at); err != nil {
				return err
			}
			line = time.Unix(0, at).UTC().AppendFormat(line[:0], "2006-01-02T15:04:05.000Z")
			line = append(append(append(line, ' '), raw[lineHead:]...), '\n')
			if _, err := w.Write(line); err != nil {
				return err
			}
		}
	}
	return note(1<<63 - 1)
}
