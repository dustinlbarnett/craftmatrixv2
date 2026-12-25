// Package logstore keeps logs as files for a number of days. The agent uses it
// for its servers and for itself, and the control plane for its own log.
//
// Each log set has a folder with one folder per UTC day. New lines go to one
// plain file, the open block. A full block, or one whose day is over, is
// compressed:
//
//	<set id>/state.json
//	<set id>/2026-01-31/<first time>-<last time>.log.gz
//	<set id>/2026-01-31/<first time>.log
//
// Every line of a set has a later time than the one before, so a time is
// enough to continue reading from a line.
package logstore

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	// MinDays is the shortest time that logs are kept.
	MinDays = 30

	LowDisk      = "low_disk"
	AgentStopped = "agent_stopped"

	Stdout      = "stdout"
	Stderr      = "stderr"
	CrashReport = "crash_report"
)

// ErrPaused means that the disk is almost full, so nothing is stored.
var ErrPaused = errors.New("logging is paused, because the disk is almost full")

type Line struct {
	Time   time.Time `json:"time"`
	Stream string    `json:"stream"`
	Text   string    `json:"text"`
}

// Gap is a time without logs. To is nil while it lasts.
type Gap struct {
	From   time.Time  `json:"from"`
	To     *time.Time `json:"to"`
	Reason string     `json:"reason"`
}

// Summary describes one set, as in the LogSetList schema.
type Summary struct {
	ID       string  `json:"id"`
	FirstDay *string `json:"first_day"`
	LastDay  *string `json:"last_day"`
	Size     int64   `json:"size_bytes"`
	Gaps     []Gap   `json:"gaps"`
}

// Options can be left empty, apart from Dir.
type Options struct {
	Dir     string
	MinFree int64                 // bytes. Below it, logging pauses. Default 2 GB
	Free    func() (int64, error) // bytes free for Dir
	Block   int                   // size of a block before compression. Default 1 MB
	Now     func() time.Time
}

type Store struct {
	Options
	mu     sync.Mutex
	sets   map[string]*Set
	days   int
	paused bool
}

var idPattern = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

type settings struct {
	Days int `json:"log_days"`
}

// Open reads the index of a store. It does not write anything yet.
func Open(o Options) (*Store, error) {
	if o.MinFree == 0 {
		o.MinFree = 2 << 30
	}
	if o.Block == 0 {
		o.Block = 1 << 20
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Free == nil {
		o.Free = func() (int64, error) {
			var st syscall.Statfs_t
			err := syscall.Statfs(o.Dir, &st)
			return int64(st.Bavail) * st.Bsize, err
		}
	}
	if err := os.MkdirAll(o.Dir, 0o700); err != nil {
		return nil, err
	}
	s := &Store{Options: o, sets: map[string]*Set{}, days: MinDays}
	var kept settings
	b, err := os.ReadFile(s.settingsPath())
	switch {
	case err == nil && json.Unmarshal(b, &kept) == nil && kept.Days >= MinDays:
		s.days = kept.Days
	case !errors.Is(err, fs.ErrNotExist):
		// Too long is safe. The control plane sends the real number again.
		slog.Error("the time to keep logs could not be read, so nothing expires until it is set again", "error", err)
		s.days = 0
	}
	dirs, err := os.ReadDir(o.Dir)
	if err != nil {
		return nil, err
	}
	for _, d := range dirs {
		if !d.IsDir() || !idPattern.MatchString(d.Name()) {
			continue
		}
		set := s.newSet(d.Name())
		if err := set.load(); err != nil {
			return nil, err
		}
		s.sets[set.id] = set
	}
	s.checkDisk()
	return s, nil
}

func (s *Store) settingsPath() string { return filepath.Join(s.Dir, "settings.json") }

// SetDays changes how long logs are kept, and deletes what is now too old.
func (s *Store) SetDays(days int) error {
	if days < MinDays {
		return errors.New("logs are kept for at least 30 days")
	}
	s.mu.Lock()
	changed := s.days != days
	s.mu.Unlock()
	if !changed {
		return nil
	}
	b, _ := json.Marshal(settings{days})
	if err := writeFile(s.settingsPath(), b); err != nil {
		return err
	}
	s.mu.Lock()
	s.days = days
	s.mu.Unlock()
	s.Expire()
	return nil
}

// Set returns a set, which exists on disk from its first line on.
func (s *Store) Set(id string) *Set {
	s.mu.Lock()
	defer s.mu.Unlock()
	set := s.sets[id]
	if set == nil {
		if !idPattern.MatchString(id) {
			panic("bad log set id " + id)
		}
		set = s.newSet(id)
		s.sets[id] = set
	}
	return set
}

// Find returns a set that has something to show.
func (s *Store) Find(id string) (*Set, bool) {
	s.mu.Lock()
	set := s.sets[id]
	s.mu.Unlock()
	if set == nil || set.empty() {
		return nil, false
	}
	return set, true
}

func (s *Store) all() []*Set {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*Set, 0, len(s.sets))
	for _, set := range s.sets {
		out = append(out, set)
	}
	return out
}

// List describes every set that has something to show.
func (s *Store) List() []Summary {
	out := []Summary{}
	for _, set := range s.all() {
		if !set.empty() {
			out = append(out, set.summary())
		}
	}
	slices.SortFunc(out, func(a, b Summary) int { return strings.Compare(a.ID, b.ID) })
	return out
}

// Paused reports whether the disk is too full to store anything.
func (s *Store) Paused() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.paused
}

func (s *Store) checkDisk() {
	free, err := s.Free()
	if err != nil {
		slog.Error("the free disk space for logs could not be measured", "error", err)
		return
	}
	s.mu.Lock()
	was := s.paused
	// A little more must be free to go on, or logging would flap.
	s.paused = free < s.MinFree || was && free < s.MinFree+s.MinFree/20
	now := s.paused
	s.mu.Unlock()
	if now && !was {
		slog.Warn("logging pauses, because the disk is almost full", "free_mb", free>>20)
	} else if was && !now {
		slog.Info("logging continues", "free_mb", free>>20)
	}
}

// Expire deletes the days that ended longer ago than logs are kept.
func (s *Store) Expire() {
	s.mu.Lock()
	days := s.days
	s.mu.Unlock()
	if days == 0 {
		return
	}
	limit := s.Now().Add(-time.Duration(days) * 24 * time.Hour)
	for _, set := range s.all() {
		if err := set.expire(limit); err != nil {
			slog.Error("old logs could not be deleted", "set", set.id, "error", err)
		}
	}
}

// Flush makes everything stored so far survive a crash.
func (s *Store) Flush() {
	for _, set := range s.all() {
		if err := set.Flush(); err != nil {
			slog.Error("a log could not be saved", "set", set.id, "error", err)
		}
	}
}

// Run looks after the store until ctx ends. Call Flush after the last Append.
func (s *Store) Run(ctx context.Context) {
	flush, disk, expire := time.NewTicker(5*time.Second), time.NewTicker(10*time.Second), time.NewTicker(time.Hour)
	defer flush.Stop()
	defer disk.Stop()
	defer expire.Stop()
	s.Expire()
	for {
		select {
		case <-ctx.Done():
			return
		case <-flush.C:
			s.Flush()
		case <-disk.C:
			s.checkDisk()
		case <-expire.C:
			s.Expire()
		}
	}
}

// writeFile replaces a file so that a crash leaves the old or the new content.
func writeFile(path string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}
	return syncDir(filepath.Dir(path))
}

func syncDir(path string) error {
	d, err := os.Open(path)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// ValidID reports whether id can name a set. It is a lower case UUID.
func ValidID(id string) bool { return idPattern.MatchString(id) }

// IDs returns every set, also those with nothing to show.
func (s *Store) IDs() (out []string) {
	for _, set := range s.all() {
		out = append(out, set.id)
	}
	return out
}
