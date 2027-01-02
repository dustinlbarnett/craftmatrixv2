package observe

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"craftmatrix/internal/observe/logstore"
)

const (
	sampleEvery = 30 * time.Second
	// keepSamples is a little more than the 24 hours of the protocol, because
	// they are deleted by the hour.
	keepSamples = 25 * time.Hour
	hourFormat  = "2006-01-02T15"
)

// Sample is one measurement, as in the MetricSampleList schema.
type Sample struct {
	Time     time.Time `json:"time"`
	Instance *string   `json:"instance_id"` // nil for the host
	CPU      float64   `json:"cpu_cores"`   // average since the sample before
	Memory   int64     `json:"memory_mb"`
	Disk     *int64    `json:"disk_used_mb"`
	TPS      *float64  `json:"tps"` // ticks per second of the game, nil if not known
}

// sampler measures the host and its running containers. It keeps the samples
// in memory and in one file per hour, so that a restart of the agent does not
// lose what the control plane has not read yet.
type sampler struct {
	Options
	engine *engine
	dir    string

	mu    sync.Mutex
	items []Sample           // oldest first
	ids   map[string]*string // one copy of each instance id for all samples

	// Only used by run.
	host     cpuTimes
	used     map[string]int64 // CPU time of what ran, by container id. -1 if unknown
	listed   bool             // used is complete
	measured time.Time
	warned   bool
}

func newSampler(o Options, e *engine) (*sampler, error) {
	s := &sampler{Options: o, engine: e, dir: filepath.Join(o.StateDir, "metrics"), used: map[string]int64{}, ids: map[string]*string{}}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return nil, err
	}
	files, err := filepath.Glob(filepath.Join(s.dir, "*.jsonl")) // sorted
	if err != nil {
		return nil, err
	}
	oldest := time.Now().Add(-keepSamples)
	for _, name := range files {
		f, err := os.Open(name)
		if err != nil {
			return nil, err
		}
		in := bufio.NewScanner(f)
		for in.Scan() {
			var x Sample
			if json.Unmarshal(in.Bytes(), &x) == nil && x.Time.After(oldest) { // the last line may be half written
				if x.Instance != nil {
					x.Instance = s.instance(*x.Instance)
				}
				s.items = append(s.items, x)
			}
		}
		f.Close()
	}
	slices.SortStableFunc(s.items, func(a, b Sample) int { return a.Time.Compare(b.Time) })
	return s, nil
}

// instance returns the shared copy of an id. A day has thousands of samples of
// each instance.
func (s *sampler) instance(id string) *string {
	if s.ids[id] == nil {
		s.ids[id] = &id
	}
	return s.ids[id]
}

// after returns samples newer than a time, and whether there are more. It
// never splits the samples of one moment, because the caller goes on after
// the last time it saw.
func (s *sampler) after(t time.Time, limit int) ([]Sample, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	from, _ := slices.BinarySearchFunc(s.items, t, func(x Sample, t time.Time) int {
		if x.Time.After(t) {
			return 1
		}
		return -1
	})
	left := s.items[from:]
	if len(left) <= limit {
		return append([]Sample{}, left...), false
	}
	end := limit
	for end > 0 && left[end-1].Time.Equal(left[end].Time) {
		end--
	}
	if end == 0 { // one moment has more than limit
		for end = limit; end < len(left) && left[end].Time.Equal(left[0].Time); end++ {
		}
	}
	return slices.Clone(left[:end]), end < len(left)
}

func (s *sampler) run(ctx context.Context) {
	s.measure(ctx, time.Now(), true)
	for {
		at := time.Now().Truncate(sampleEvery).Add(sampleEvery)
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Until(at)):
		}
		s.keep(s.measure(ctx, at.UTC(), false))
	}
}

// measure takes one sample of everything. The first call only notes where the
// CPU counters are.
func (s *sampler) measure(ctx context.Context, at time.Time, first bool) (out []Sample) {
	defer func() {
		if ctx.Err() != nil {
			out = nil
		}
	}()
	now := time.Now()
	elapsed := now.Sub(s.measured)
	s.measured = now

	if cpu, err := readCPU(); err != nil {
		slog.Error("the host's CPU use could not be measured", "error", err)
	} else {
		cores, ok := cpu.since(s.host)
		s.host = cpu
		memory, err := usedMemory()
		if err != nil {
			slog.Error("the host's memory could not be measured", "error", err)
		} else if ok && !first {
			out = append(out, Sample{Time: at, CPU: cores, Memory: memory, Disk: s.usedDisk(ctx)})
		}
	}

	list, err := s.engine.list(ctx)
	listed := s.listed
	s.listed = err == nil
	if err != nil {
		return out // capture reports it
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	used := map[string]int64{}
	for _, x := range list {
		id := x.instance()
		if x.State != "running" || !logstore.ValidID(id) {
			continue
		}
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			cpu, memory, err := s.engine.usage(ctx, x.ID)
			mu.Lock()
			defer mu.Unlock()
			if err == nil && cpu == 0 {
				// Rootless Podman answers like this without cgroups v2.
				err = errors.New("the container engine does not report the use of a container")
			}
			if err != nil {
				used[x.ID] = -1
				if ctx.Err() == nil && !errors.Is(err, errNotFound) && !s.warned {
					s.warned = true
					slog.Warn("the use of a server could not be measured", "instance", id, "error", err)
				}
				return
			}
			used[x.ID] = cpu
			before, ran := s.used[x.ID]
			if before < 0 || !ran && !listed {
				return // it is not known what it used before
			}
			if cpu < before { // it was restarted
				before = 0
			}
			cores := min(float64(cpu-before)/float64(elapsed), float64(runtime.NumCPU()))
			y := Sample{Time: at, Instance: &id, CPU: round(cores), Memory: memory >> 20}
			if s.VolumeSizeMB != nil {
				if mb, ok := s.VolumeSizeMB(id); ok {
					y.Disk = &mb
				}
			}
			if s.TPS != nil {
				if tps, ok := s.TPS(id); ok {
					y.TPS = &tps
				}
			}
			out = append(out, y)
		})
	}
	wg.Wait()
	s.used = used
	return out
}

func round(v float64) float64 { return float64(int64(v*1000+0.5)) / 1000 }

// keep adds samples to the memory and the file of this hour, and deletes the
// oldest ones.
func (s *sampler) keep(items []Sample) {
	if len(items) == 0 {
		return
	}
	at := items[0].Time
	s.mu.Lock()
	defer s.mu.Unlock()
	// After the clock was set back, samples from the future would never be read
	// in order again.
	s.items = slices.DeleteFunc(s.items, func(x Sample) bool { return !x.Time.Before(at) || x.Time.Before(at.Add(-keepSamples)) })
	for _, x := range items {
		if x.Instance != nil {
			x.Instance = s.instance(*x.Instance)
		}
		s.items = append(s.items, x)
	}
	if len(s.ids) > 2*len(items)+100 { // most belong to removed instances
		clear(s.ids)
	}

	var b []byte
	for _, x := range items {
		line, _ := json.Marshal(x)
		b = append(append(b, line...), '\n')
	}
	f, err := os.OpenFile(filepath.Join(s.dir, at.Format(hourFormat)+".jsonl"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err == nil {
		_, err = f.Write(b)
		err = errors.Join(err, f.Close())
	}
	if err != nil {
		slog.Error("measurements could not be saved, so they are lost if the agent restarts", "error", err)
	}
	files, _ := filepath.Glob(filepath.Join(s.dir, "*.jsonl"))
	for _, name := range files {
		hour, err := time.Parse(hourFormat, strings.TrimSuffix(filepath.Base(name), ".jsonl"))
		if err == nil && hour.Before(at.Add(-keepSamples)) {
			os.Remove(name)
		}
	}
}

func (s *sampler) usedDisk(ctx context.Context) *int64 {
	dirs := []string{s.StateDir}
	if s.EngineDir != nil {
		if d := s.EngineDir(ctx); d != "" {
			dirs = []string{d, s.StateDir} // the first is often closed to the agent
		}
	}
	for _, d := range dirs {
		var st syscall.Statfs_t
		if syscall.Statfs(d, &st) == nil {
			mb := int64(st.Blocks-st.Bavail) * st.Bsize >> 20 // as in the status: all that servers cannot use
			return &mb
		}
	}
	return nil
}

func usedMemory() (int64, error) {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, err
	}
	var total, free int64
	for line := range strings.Lines(string(b)) {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		kb, _ := strconv.ParseInt(f[1], 10, 64)
		switch f[0] {
		case "MemTotal:":
			total = kb
		case "MemAvailable:":
			free = kb
		}
	}
	if total == 0 {
		return 0, errors.New("/proc/meminfo has no total")
	}
	return (total - free) >> 10, nil
}

// cpuTimes are the kernel's counters over all cores.
type cpuTimes struct{ busy, total int64 }

func readCPU() (cpuTimes, error) {
	b, err := os.ReadFile("/proc/stat")
	if err != nil {
		return cpuTimes{}, err
	}
	return parseCPU(string(b))
}

func parseCPU(stat string) (t cpuTimes, err error) {
	line, _, _ := strings.Cut(stat, "\n")
	f := strings.Fields(line)
	if len(f) < 9 || f[0] != "cpu" {
		return t, fmt.Errorf("/proc/stat starts with %q", line)
	}
	for i, x := range f[1:9] { // guest time is already part of user time
		n, err := strconv.ParseInt(x, 10, 64)
		if err != nil {
			return t, err
		}
		t.total += n
		if i != 3 && i != 4 { // idle and waiting for the disk
			t.busy += n
		}
	}
	return t, nil
}

// since returns the cores in use between two readings.
func (t cpuTimes) since(old cpuTimes) (float64, bool) {
	if old.total == 0 || t.total <= old.total || t.busy < old.busy {
		return 0, false
	}
	return round(float64(t.busy-old.busy) / float64(t.total-old.total) * float64(runtime.NumCPU())), true
}
