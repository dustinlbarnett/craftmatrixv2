package logstore

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const id = "00000000-0000-4000-8000-000000000001"

var start = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)

type clock struct {
	now  time.Time
	free int64
}

func openStore(t *testing.T, dir string, c *clock) *Store {
	t.Helper()
	s, err := Open(Options{Dir: dir, Block: 2000, MinFree: 1000, Now: func() time.Time { return c.now }, Free: func() (int64, error) { return c.free, nil }})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func add(t *testing.T, l *Set, at time.Time, marks map[string]string, texts ...string) {
	t.Helper()
	var lines []Line
	for _, x := range texts {
		lines = append(lines, Line{at, Stdout, x})
	}
	if err := l.Append(lines, marks); err != nil {
		t.Fatal(err)
	}
}

// all pages through a set with a small limit.
func all(t *testing.T, l *Set, q Query) (out []string) {
	t.Helper()
	for {
		p, err := l.Read(context.Background(), q)
		if err != nil {
			t.Fatal(err)
		}
		var texts []string
		for i, x := range p.Items {
			if i > 0 && !x.Time.After(p.Items[i-1].Time) {
				t.Fatal("times must go up")
			}
			texts = append(texts, x.Text)
		}
		out = append(texts, out...)
		if p.NextCursor == nil {
			return out
		}
		q.Cursor = *p.NextCursor
	}
}

func numbers(from, to int) (out []string) {
	for i := from; i < to; i++ {
		out = append(out, fmt.Sprintf("line %d", i))
	}
	return out
}

func same(t *testing.T, got, want []string) {
	t.Helper()
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("got %d lines %.300q\nwant %d lines %.300q", len(got), got, len(want), want)
	}
}

func TestReadAcrossBlocksAndRestarts(t *testing.T) {
	c := &clock{start, 1 << 40}
	dir := t.TempDir()
	s := openStore(t, dir, c)
	l := s.Set(id)
	if _, ok := s.Find(id); ok || len(s.List()) != 0 {
		t.Fatal("an empty set must not show")
	}
	for i := range 40 { // over three days, all lines of a group with one time
		add(t, l, start.Add(time.Duration(i)*90*time.Minute), nil, numbers(i*10, i*10+10)...)
	}
	check := func(l *Set) {
		t.Helper()
		same(t, all(t, l, Query{Limit: 7}), numbers(0, 400))
		same(t, all(t, l, Query{Limit: 3, Text: "LINE 39"}), append([]string{"line 39"}, numbers(390, 400)...))
		same(t, all(t, l, Query{From: start.Add(90 * time.Minute), To: start.Add(181 * time.Minute)}), numbers(10, 30))
		same(t, all(t, l, Query{To: start.Add(-time.Hour)}), nil)
		same(t, all(t, l, Query{From: time.Time{}.AddDate(1, 0, 0), To: start.AddDate(4000, 0, 0)}), numbers(0, 400))
	}
	check(l)
	s.Flush()
	s = openStore(t, dir, c)
	l = s.Set(id)
	check(l)
	sum := s.List()[0]
	if *sum.FirstDay != "2026-03-01" || *sum.LastDay != "2026-03-03" || sum.Size == 0 {
		t.Errorf("got %+v", sum)
	}
	if _, err := l.Read(context.Background(), Query{Cursor: "x"}); !errors.Is(err, ErrCursor) {
		t.Error(err)
	}
	// Older lines are placed after the newest one.
	add(t, l, start, nil, "late")
	p, _ := l.Read(context.Background(), Query{Limit: 2})
	if p.Items[1].Text != "late" || !p.Items[1].Time.After(p.Items[0].Time) {
		t.Errorf("got %v", p.Items)
	}
}

func TestExpiry(t *testing.T) {
	c := &clock{start, 1 << 40}
	dir := t.TempDir()
	s := openStore(t, dir, c)
	l := s.Set(id)
	add(t, l, start, nil, "old")
	add(t, l, start.Add(24*time.Hour), nil, "newer")
	// The first day ended at midnight, twelve hours after the line.
	c.now = start.Add(30*24*time.Hour + 11*time.Hour)
	s.Expire()
	same(t, all(t, l, Query{}), []string{"old", "newer"})
	c.now = start.Add(30*24*time.Hour + 13*time.Hour)
	if err := s.SetDays(45); err != nil {
		t.Fatal(err)
	}
	s = openStore(t, dir, c)
	l = s.Set(id)
	s.Expire()
	same(t, all(t, l, Query{}), []string{"old", "newer"})
	if s.SetDays(29) == nil {
		t.Error("under 30 days must be refused")
	}
	if err := s.SetDays(30); err != nil {
		t.Fatal(err)
	}
	same(t, all(t, l, Query{}), []string{"newer"})
	c.now = start.Add(60 * 24 * time.Hour)
	s.Expire()
	if _, ok := s.Find(id); ok {
		t.Error("nothing is left to show")
	}
	if _, err := os.Stat(filepath.Join(dir, id)); !os.IsNotExist(err) {
		t.Error("the folder must be gone", err)
	}
	add(t, l, c.now, nil, "again")
	same(t, all(t, l, Query{}), []string{"again"})
	// Unreadable settings must not delete anything.
	os.WriteFile(filepath.Join(dir, "settings.json"), []byte("{"), 0o600)
	c.now = c.now.Add(1000 * 24 * time.Hour)
	s = openStore(t, dir, c)
	s.Expire()
	same(t, all(t, s.Set(id), Query{}), []string{"again"})
}

func TestLowDisk(t *testing.T) {
	c := &clock{start, 1 << 40}
	s := openStore(t, t.TempDir(), c)
	l := s.Set(id)
	add(t, l, start, nil, "before")
	c.free = 999
	s.checkDisk()
	at := start.Add(time.Minute)
	for range 2 {
		if err := l.Append([]Line{{at, Stdout, "lost"}}, map[string]string{"k": "v"}); !errors.Is(err, ErrPaused) {
			t.Fatal(err)
		}
	}
	if l.Mark("k") != "" {
		t.Error("marks belong to stored lines")
	}
	p, _ := l.Read(context.Background(), Query{})
	if len(p.Items) != 1 || len(p.Gaps) != 1 || p.Gaps[0].To != nil || p.Gaps[0].Reason != LowDisk || !p.Gaps[0].From.Equal(at) {
		t.Fatalf("got %+v", p)
	}
	c.free = 1001
	if s.checkDisk(); !s.Paused() {
		t.Error("a few bytes more are not enough")
	}
	c.free = 1100
	s.checkDisk()
	add(t, l, start.Add(time.Hour), nil, "after")
	p, _ = l.Read(context.Background(), Query{})
	if len(p.Gaps) != 1 || p.Gaps[0].To == nil || !p.Gaps[0].To.Equal(start.Add(time.Hour)) {
		t.Fatalf("got %+v", p)
	}
	var text bytes.Buffer
	l.Text(context.Background(), &text, time.Time{}, time.Time{})
	if got := strings.Split(text.String(), "\n"); len(got) != 4 || !strings.HasPrefix(got[1], "[No log from 2026-03-01T12:01:00Z until 2026-03-01T13:00:00Z") || got[2] != "2026-03-01T13:00:00.000Z after" {
		t.Errorf("got %q", got)
	}
	if p, _ := l.Read(context.Background(), Query{To: start.Add(30 * time.Second)}); len(p.Gaps) != 0 {
		t.Errorf("this gap is outside: %v", p.Gaps)
	}
}

// A crash loses what came after the last Flush, but lines and marks agree.
func TestCrash(t *testing.T) {
	for _, extra := range []int{1, 60} { // also with new blocks since then
		c := &clock{start, 1 << 40}
		dir := t.TempDir()
		l := openStore(t, dir, c).Set(id)
		add(t, l, start, map[string]string{"at": "10"}, numbers(0, 10)...)
		if err := l.Flush(); err != nil {
			t.Fatal(err)
		}
		n := 10
		for range extra {
			add(t, l, start, map[string]string{"at": fmt.Sprint(n + 5)}, numbers(n, n+5)...)
			n += 5
		}
		l = openStore(t, dir, c).Set(id)
		var kept int
		fmt.Sscan(l.Mark("at"), &kept)
		same(t, all(t, l, Query{}), numbers(0, kept))
		if extra == 1 && kept != 10 || kept < 10 {
			t.Errorf("kept %d", kept)
		}
		add(t, l, start, map[string]string{"at": "x"}, numbers(kept, kept+5)...)
		same(t, all(t, l, Query{}), numbers(0, kept+5))
	}
	// Without marks nobody would send the lines again, so they stay.
	c := &clock{start, 1 << 40}
	dir := t.TempDir()
	l := openStore(t, dir, c).Set(id)
	add(t, l, start, nil, "a", "b")
	l.open.file.WriteString("half a li")
	l = openStore(t, dir, c).Set(id)
	same(t, all(t, l, Query{}), []string{"a", "b"})
	// Stopped after compressing a block, before deleting the plain file.
	name, text := l.open.name(), must(l.open.text())
	l.compress()
	os.WriteFile(filepath.Join(dir, id, name), text, 0o600)
	same(t, all(t, openStore(t, dir, c).Set(id), Query{}), []string{"a", "b"})
}

func must(b []byte, err error) []byte {
	if err != nil {
		panic(err)
	}
	return b
}

// Only the end of the open block is in memory. The rest comes from the file.
func TestOpenBlockLargerThanItsTail(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(Options{Dir: dir, MinFree: 1})
	if err != nil {
		t.Fatal(err)
	}
	l := s.Set(id)
	var want []string
	for i := range 90 {
		// Lines of many sizes, up to one that is longer than the tail.
		x := fmt.Sprintf("line %d %s", i, strings.Repeat("x", i*i%5000))
		if i == 70 {
			x += strings.Repeat("y", keepTail+10_000)
		}
		want = append(want, x)
		add(t, l, start.Add(time.Duration(i)*time.Second), nil, x)
		if n := len(l.open.tail); n > 2*keepTail && i != 70 || int64(n) > l.open.size {
			t.Fatalf("%d bytes in memory after line %d", n, i)
		}
		if text := must(l.open.text()); !bytes.HasSuffix(text, l.open.tail) || !strings.HasSuffix(string(lastLine(l.open.tail)), x) {
			t.Fatalf("the tail is wrong after line %d", i)
		}
	}
	check := func(l *Set) {
		t.Helper()
		if l.open == nil || l.open.size < 3*keepTail {
			t.Fatal("this needs a large open block")
		}
		same(t, all(t, l, Query{Limit: 7}), want)
		for i := range want {
			at := start.Add(time.Duration(i) * time.Second)
			same(t, all(t, l, Query{From: at}), want[i:])
			lines, _, err := l.After(at, 1000)
			if err != nil || len(lines) != len(want)-i-1 {
				t.Fatalf("%d lines after line %d, %v", len(lines), i, err)
			}
		}
	}
	check(l)
	s.Flush()
	if s, err = Open(Options{Dir: dir, MinFree: 1}); err != nil {
		t.Fatal(err)
	}
	l = s.Set(id)
	check(l)
	if err := l.compress(); err != nil {
		t.Fatal(err)
	}
	same(t, all(t, l, Query{}), want)
}

func TestCleanText(t *testing.T) {
	for in, want := range map[string]string{
		"\x1b[33mWARN\x1b[0m x\r":         "WARN x",
		"\x1b]0;title\x07ok":              "ok",
		"a\tb\x00\x07":                    "a\tb",
		"M\u00fcller \xff":                "M\u00fcller \uFFFD",
		"\x1b[38;2;255;85;85mred\x1b[K §": "red §",
	} {
		if got := clean(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
	if s := split(strings.Repeat("ä", maxText)); len(s) != 2 || s[0] != s[1] {
		t.Error("a long line must be split between letters")
	}
}

func TestFollowAndDownload(t *testing.T) {
	s, err := Open(Options{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	l := s.Set(id)
	now := time.Now()
	add(t, l, now.Add(-time.Hour), nil, "long ago")
	add(t, l, now.Add(-time.Second), nil, "recent")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/download" {
			l.Download(w, r)
			return
		}
		l.Follow(w, r, nil)
	}))
	defer srv.Close()
	follow := func(last string, want ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL, nil)
		req.Header.Set("Last-Event-ID", last)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if last == "" {
			add(t, l, time.Now(), nil, "live")
		}
		var got, buf = "", make([]byte, 4096)
		for strings.Count(got, "event: log") < len(want) {
			n, err := res.Body.Read(buf)
			if got += string(buf[:n]); err != nil {
				t.Fatal(got, err)
			}
		}
		var texts []string
		for _, x := range strings.Split(got, "\n\n") {
			if _, x, ok := strings.Cut(x, `"text":"`); ok {
				texts = append(texts, strings.TrimSuffix(x, `"}`))
			}
		}
		same(t, texts, want)
		_, id, _ := strings.Cut(got, "id: ")
		return strings.SplitN(id, "\n", 2)[0]
	}
	first := follow("", "recent", "live")
	follow(first, "live")

	res, err := http.Get(srv.URL + "/download?from=" + now.Add(-time.Minute).UTC().Format(time.RFC3339))
	if err != nil {
		t.Fatal(err)
	}
	z, err := gzip.NewReader(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(z)
	if n := strings.Count(string(b), "\n"); n != 2 || !strings.HasSuffix(string(b), "live\n") {
		t.Errorf("got %q", b)
	}
}

func TestTee(t *testing.T) {
	s, _ := Open(Options{Dir: t.TempDir()})
	var console bytes.Buffer
	tee := NewTee(slog.NewTextHandler(&console, nil))
	log := slog.New(tee)
	log.Info("before the id is known")
	log.With("host", "a").Warn("disk", "free_mb", 5)
	log.Debug("hidden")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	tee.Run(ctx, s.Set(id))
	same(t, all(t, s.Set(id), Query{}), []string{`level=INFO msg="before the id is known"`, "level=WARN msg=disk host=a free_mb=5"})
	if strings.Count(console.String(), "\n") != 2 {
		t.Error(console.String())
	}
}
