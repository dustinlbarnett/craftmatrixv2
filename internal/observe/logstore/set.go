package logstore

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// maxText is the longest line. Longer ones are split.
const maxText = 64 << 10

// Set is the log of one server, proxy, agent or control plane.
type Set struct {
	store *Store
	id    string
	dir   string

	mu     sync.Mutex
	blocks []block // compressed, oldest first
	open   *open
	last   int64 // time of the newest line
	state  state
	dirty  bool
	notify chan struct{} // closed at the next change
}

// block is a compressed file. Its name holds the times.
type block struct {
	day         string
	first, last int64
	size        int64
}

func (b block) name() string { return fmt.Sprintf("%s/%019d-%019d.log.gz", b.day, b.first, b.last) }

// open is the plain file that new lines go to.
type open struct {
	day   string
	first int64
	file  *os.File
	size  int64
	// tail is the end of the content, in whole lines. Those who follow a log
	// need no more than this, and the rest is read from the file. It is only
	// ever appended to or replaced, so readers can keep a slice of it.
	tail []byte
}

// keepTail is how much of an open block stays in memory. It can be twice as
// much for a while.
const keepTail = 32 << 10

// grow adds lines that were written to the file.
func (o *open) grow(lines []byte) {
	o.size += int64(len(lines))
	if len(o.tail)+len(lines) <= 2*keepTail {
		o.tail = append(o.tail, lines...)
		return
	}
	all := lines
	if len(lines) < keepTail {
		all = append(o.tail[:len(o.tail):len(o.tail)], lines...)
	}
	// At least the last line stays, however long it is.
	from := min(max(0, len(all)-keepTail), len(all)-len(lastLine(all))-1)
	if from > 0 && all[from-1] != '\n' {
		from += bytes.IndexByte(all[from:], '\n') + 1
	}
	o.tail = bytes.Clone(all[from:])
}

// text reads the whole content from the file.
func (o *open) text() ([]byte, error) {
	b := make([]byte, o.size)
	_, err := io.ReadFull(io.NewSectionReader(o.file, 0, o.size), b)
	return b, err
}

func (o *open) name() string { return fmt.Sprintf("%s/%019d.log", o.day, o.first) }

// state is saved now and then. After a crash, lines newer than the state are
// dropped if the set has marks, because their source delivers them again.
type state struct {
	Open  string            `json:"open,omitempty"`
	Size  int64             `json:"size,omitempty"`
	Last  int64             `json:"last,omitempty"`
	Marks map[string]string `json:"marks,omitempty"`
	Gaps  []Gap             `json:"gaps,omitempty"`
}

func (s *Store) newSet(id string) *Set {
	return &Set{store: s, id: id, dir: filepath.Join(s.Dir, id), notify: make(chan struct{}), state: state{Marks: map[string]string{}}}
}

func (l *Set) statePath() string { return filepath.Join(l.dir, "state.json") }

var (
	dayPattern   = regexp.MustCompile(`^\d{4}-\d\d-\d\d$`)
	blockPattern = regexp.MustCompile(`^(\d{19})(?:-(\d{19})\.log\.gz|\.log)$`)
)

// load reads the index from disk, and repairs what a crash left behind.
func (l *Set) load() error {
	b, err := os.ReadFile(l.statePath())
	if err == nil {
		if e := json.Unmarshal(b, &l.state); e != nil {
			slog.Error("the state of a log is damaged, so some lines may repeat", "set", l.id, "error", e)
			l.state = state{}
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if l.state.Marks == nil {
		l.state.Marks = map[string]string{}
	}
	l.last = l.state.Last
	days, err := os.ReadDir(l.dir)
	if err != nil {
		return err
	}
	type plain struct {
		day   string
		first int64
	}
	var plains []plain
	done := map[int64]bool{}
	for _, d := range days {
		if strings.HasPrefix(d.Name(), ".tmp-") {
			os.Remove(filepath.Join(l.dir, d.Name()))
		}
		if !d.IsDir() || !dayPattern.MatchString(d.Name()) {
			continue
		}
		files, err := os.ReadDir(filepath.Join(l.dir, d.Name()))
		if err != nil {
			return err
		}
		for _, f := range files {
			m := blockPattern.FindStringSubmatch(f.Name())
			if m == nil {
				if strings.HasPrefix(f.Name(), ".tmp-") {
					os.Remove(filepath.Join(l.dir, d.Name(), f.Name()))
				}
				continue
			}
			first, _ := strconv.ParseInt(m[1], 10, 64)
			if m[2] == "" {
				plains = append(plains, plain{d.Name(), first})
				continue
			}
			last, _ := strconv.ParseInt(m[2], 10, 64)
			info, err := f.Info()
			if err != nil {
				return err
			}
			l.blocks = append(l.blocks, block{d.Name(), first, last, info.Size()})
			l.last = max(l.last, last)
			done[first] = true
		}
	}
	slices.SortFunc(l.blocks, func(a, b block) int { return int(min(1, max(-1, a.first-b.first))) })
	slices.SortFunc(plains, func(a, b plain) int { return int(min(1, max(-1, a.first-b.first))) })
	for i, p := range plains {
		o := &open{day: p.day, first: p.first}
		path := filepath.Join(l.dir, o.name())
		if done[p.first] {
			// The agent stopped between compressing a block and deleting it.
			if err := os.Remove(path); err != nil {
				return err
			}
			continue
		}
		text, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		size := bytes.LastIndexByte(text, '\n') + 1 // the last write may be half done
		if len(l.state.Marks) > 0 {
			if o.name() != l.state.Open {
				size = 0 // started after the state was saved
			} else {
				size = min(size, int(l.state.Size))
			}
		}
		if size == 0 {
			if err := os.Remove(path); err != nil {
				return err
			}
			continue
		}
		if o.file, err = os.OpenFile(path, os.O_RDWR|os.O_APPEND, 0); err != nil {
			return err
		}
		if err := o.file.Truncate(int64(size)); err != nil {
			return err
		}
		o.grow(text[:size])
		l.open = o
		if at, ok := lineTime(lastLine(o.tail)); ok {
			l.last = max(l.last, at)
		}
		if i < len(plains)-1 {
			if err := l.compress(); err != nil {
				return err
			}
		}
	}
	return nil
}

// Mark returns a value that was stored along with lines.
func (l *Set) Mark(key string) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.state.Marks[key]
}

// Marks returns all values whose key starts with prefix.
func (l *Set) Marks(prefix string) map[string]string {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := map[string]string{}
	for k, v := range l.state.Marks {
		if strings.HasPrefix(k, prefix) {
			out[k] = v
		}
	}
	return out
}

// SetMarks stores values without lines. An empty value deletes a mark.
func (l *Set) SetMarks(marks map[string]string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.mark(marks)
}

func (l *Set) mark(marks map[string]string) {
	for k, v := range marks {
		if l.state.Marks[k] == v {
			continue
		}
		l.dirty = true
		if v == "" {
			delete(l.state.Marks, k)
		} else {
			l.state.Marks[k] = v
		}
	}
}

// Append stores lines and marks together: after a crash either both are there
// or neither. That only holds for lines of one UTC day, because each day has its
// own files. A line that is not later than the one before is moved to a
// nanosecond after it. With ErrPaused nothing is stored, and a gap begins.
func (l *Set) Append(lines []Line, marks map[string]string) error {
	if len(lines) == 0 {
		l.SetMarks(marks)
		return nil
	}
	paused := l.store.Paused()
	l.mu.Lock()
	defer l.mu.Unlock()
	if paused {
		if g := l.openGap(); g == nil {
			l.state.Gaps = append(l.state.Gaps, Gap{From: time.Unix(0, max(lines[0].Time.UnixNano(), l.last+1)).UTC(), Reason: LowDisk})
			l.dirty = true
		}
		return ErrPaused
	}
	for len(lines) > 0 {
		at := max(lines[0].Time.UnixNano(), l.last+1)
		day := time.Unix(0, at).UTC().Format(time.DateOnly)
		if l.open != nil && (l.open.day != day || l.open.size >= int64(l.store.Block)) {
			if err := l.compress(); err != nil {
				return err
			}
		}
		if err := l.begin(day, at); err != nil {
			return err
		}
		// A block may grow over its size, so that a crash never splits a batch.
		var add []byte
		n, last := 0, l.last
		for _, x := range lines {
			t := max(x.Time.UnixNano(), last+1)
			if n > 0 && time.Unix(0, t).UTC().Format(time.DateOnly) != day {
				break
			}
			for _, text := range split(clean(x.Text)) {
				t = max(t, last+1)
				add, last = appendLine(add, t, x.Stream, text), t
			}
			n++
		}
		if _, err := l.open.file.Write(add); err != nil {
			// Lines that were half written must not stay.
			return errors.Join(err, l.open.file.Truncate(l.open.size))
		}
		if g := l.openGap(); g != nil {
			to := time.Unix(0, at).UTC()
			g.To = &to
		}
		l.open.grow(add)
		l.last, l.dirty = last, true
		lines = lines[n:]
	}
	l.mark(marks)
	close(l.notify)
	l.notify = make(chan struct{})
	return nil
}

func (l *Set) begin(day string, first int64) error {
	if l.open != nil {
		return nil
	}
	o := &open{day: day, first: first}
	path := filepath.Join(l.dir, o.name())
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_APPEND|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	o.file = f
	l.open = o
	return nil
}

// compress turns the open block into a compressed one. The caller has the lock.
func (l *Set) compress() error {
	o := l.open
	if err := l.save(); err != nil {
		return err
	}
	if o.size == 0 {
		l.open = nil
		o.file.Close()
		return os.Remove(filepath.Join(l.dir, o.name()))
	}
	var buf bytes.Buffer
	z := gzip.NewWriter(&buf)
	if _, err := io.Copy(z, io.NewSectionReader(o.file, 0, o.size)); err != nil {
		return err
	}
	z.Close()
	last, _ := lineTime(lastLine(o.tail))
	b := block{day: o.day, first: o.first, last: last, size: int64(buf.Len())}
	if err := writeFile(filepath.Join(l.dir, b.name()), buf.Bytes()); err != nil {
		return err
	}
	l.blocks = append(l.blocks, b)
	l.open = nil
	return errors.Join(o.file.Close(), os.Remove(filepath.Join(l.dir, o.name())))
}

// save writes the state, after the lines that it describes.
func (l *Set) save() error {
	l.state.Open, l.state.Size, l.state.Last = "", 0, l.last
	if l.open != nil {
		l.state.Open, l.state.Size = l.open.name(), l.open.size
		if err := l.open.file.Sync(); err != nil {
			return err
		}
	}
	b, err := json.Marshal(l.state)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(l.dir, 0o700); err != nil {
		return err
	}
	if err := writeFile(l.statePath(), b); err != nil {
		return err
	}
	l.dirty = false
	return nil
}

// Flush makes everything stored so far survive a crash.
func (l *Set) Flush() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.dirty {
		return nil
	}
	return l.save()
}

// openGap returns the gap that still lasts.
func (l *Set) openGap() *Gap {
	for i := range l.state.Gaps {
		if l.state.Gaps[i].To == nil {
			return &l.state.Gaps[i]
		}
	}
	return nil
}

// AddGap records a time whose lines are lost.
func (l *Set) AddGap(g Gap) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.openGap() == nil {
		l.state.Gaps = append(l.state.Gaps, g)
		l.dirty = true
	}
}

// DropGap forgets the gap that still lasts, because its lines were kept
// elsewhere and are stored now.
func (l *Set) DropGap() {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := len(l.state.Gaps)
	l.state.Gaps = slices.DeleteFunc(l.state.Gaps, func(g Gap) bool { return g.To == nil })
	l.dirty = l.dirty || len(l.state.Gaps) != n
}

// EndGap closes the gap that still lasts, because nothing more will come.
func (l *Set) EndGap(at time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if g := l.openGap(); g != nil {
		at = at.UTC()
		g.To = &at
		l.dirty = true
	}
}

func (l *Set) empty() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.blocks) == 0 && l.open == nil && len(l.state.Gaps) == 0
}

func (l *Set) summary() Summary {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := Summary{ID: l.id, Gaps: append([]Gap{}, l.state.Gaps...)}
	add := func(day string, size int64) {
		if out.FirstDay == nil {
			out.FirstDay = &day
		}
		out.LastDay = &day
		out.Size += size
	}
	for _, b := range l.blocks {
		add(b.day, b.size)
	}
	if l.open != nil {
		add(l.open.day, l.open.size)
	}
	return out
}

func (l *Set) expire(limit time.Time) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	old := func(day string) bool {
		d, err := time.Parse(time.DateOnly, day)
		return err == nil && !d.Add(24*time.Hour).After(limit)
	}
	if l.open != nil && l.open.day != l.store.Now().UTC().Format(time.DateOnly) && !l.store.Paused() {
		if err := l.compress(); err != nil {
			return err
		}
	}
	gone := map[string]bool{}
	for _, b := range l.blocks {
		if old(b.day) {
			gone[b.day] = true
		}
	}
	if l.open != nil && old(l.open.day) {
		gone[l.open.day] = true
		l.open.file.Close()
		l.open = nil
		l.dirty = true
	}
	for _, day := range slices.Sorted(maps.Keys(gone)) {
		if err := os.RemoveAll(filepath.Join(l.dir, day)); err != nil {
			return err
		}
		l.blocks = slices.DeleteFunc(l.blocks, func(b block) bool { return b.day == day })
	}
	n := len(l.state.Gaps)
	l.state.Gaps = slices.DeleteFunc(l.state.Gaps, func(g Gap) bool { return g.To != nil && !g.To.After(limit) })
	l.dirty = l.dirty || len(l.state.Gaps) != n
	if len(l.blocks) == 0 && l.open == nil && len(l.state.Gaps) == 0 && len(l.state.Marks) == 0 {
		l.dirty = false
		return os.RemoveAll(l.dir) // a removed server whose last log expired
	}
	return nil
}

// A stored line is "<nanoseconds> <stream> <text>\n".

var streamCode = map[string]byte{Stdout: 'o', Stderr: 'e', CrashReport: 'c'}
var streamName = map[byte]string{'o': Stdout, 'e': Stderr, 'c': CrashReport}

const lineHead = 19 + 3 // time, space, stream, space

func appendLine(b []byte, at int64, stream, text string) []byte {
	b = fmt.Appendf(b, "%019d %c ", at, streamCode[stream])
	return append(append(b, text...), '\n')
}

func lineTime(b []byte) (int64, bool) {
	if len(b) < lineHead {
		return 0, false
	}
	t, err := strconv.ParseInt(string(b[:19]), 10, 64)
	return t, err == nil
}

func parseLine(b []byte) (Line, bool) {
	t, ok := lineTime(b)
	if !ok {
		return Line{}, false
	}
	return Line{Time: time.Unix(0, t).UTC(), Stream: streamName[b[20]], Text: string(b[lineHead:])}, true
}

// lastLine returns the last line of a block, without its end.
func lastLine(b []byte) []byte {
	b = bytes.TrimSuffix(b, []byte("\n"))
	return b[bytes.LastIndexByte(b, '\n')+1:]
}

var escapes = regexp.MustCompile("\x1b(\\[[0-9;?]*[ -/]*[@-~]|\\][^\x07\x1b]*(\x07|\x1b\\\\)?|[@-Z\\\\^_])")

// clean removes colors and other control characters.
func clean(s string) string {
	plain := true
	for i := range len(s) {
		if s[i] < ' ' && s[i] != '\t' || s[i] >= 0x7f {
			plain = false
			break
		}
	}
	if plain {
		return s
	}
	s = escapes.ReplaceAllString(strings.ToValidUTF8(s, "\uFFFD"), "")
	return strings.Map(func(r rune) rune {
		if r < ' ' && r != '\t' || r == 0x7f {
			return -1
		}
		return r
	}, s)
}

func split(s string) (out []string) {
	for len(s) > maxText {
		n := maxText
		for !utf8.RuneStart(s[n]) {
			n--
		}
		out, s = append(out, s[:n]), s[n:]
	}
	return append(out, s)
}

func (l *Set) read(b block) ([]byte, error) {
	f, err := os.Open(filepath.Join(l.dir, b.name()))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		return nil, err
	}
	return io.ReadAll(z)
}
