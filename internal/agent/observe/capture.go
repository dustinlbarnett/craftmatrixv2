package observe

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"craftmatrix/internal/observe/logstore"
)

const (
	posMark  = "pos:"
	lostMark = "lost" // a container was removed while logging was paused

	batchLines = 1000
	batchBytes = 256 << 10
	maxFrame   = 1 << 20
	maxPending = 256 << 10
	// window is how far back reading starts again after an interruption. The
	// engine can store lines a little out of order.
	window = 10 * time.Second
	// absent is how many looks in a row must miss a container before it counts
	// as removed.
	absent = 3
	// listEvery is how often containers are listed while nothing changes. A list
	// costs Docker about 10 ms of CPU time for each container.
	listEvery = 30 * time.Second
)

// capture copies the output of all instance containers into the store.
type capture struct {
	engine *engine
	store  *logstore.Store
	every  time.Duration

	mu       sync.Mutex
	watching map[string]*watch // by container id
	missing  map[string]int    // looks without this container or instance
	round    int

	// listening is true while the engine reports changes. A list is then only
	// needed for the next few looks after one, which fresh counts.
	listening atomic.Bool
	fresh     atomic.Int32
	list      []container
	listed    time.Time
}

// watch is what we know about one container.
type watch struct {
	reading sync.Mutex // held by the one who reads its log

	// The rest is guarded by capture.mu.
	cancel  context.CancelFunc // of the follower, or nil
	stopped chan struct{}      // closed when the follower has ended
	ended   string             // the last run that was read to its end
}

func newCapture(e *engine, s *logstore.Store, every time.Duration) *capture {
	return &capture{engine: e, store: s, every: every, watching: map[string]*watch{}, missing: map[string]int{}}
}

func (c *capture) run(ctx context.Context) {
	var wg sync.WaitGroup
	defer wg.Wait()
	wg.Go(func() { c.listen(ctx) })
	t := time.NewTicker(c.every)
	defer t.Stop()
	down := false
	for {
		err := c.look(ctx, &wg)
		if ctx.Err() != nil {
			return
		}
		if err != nil && !down {
			slog.Error("containers cannot be listed, so logging waits", "error", err)
		}
		down = err != nil
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// listen notes changes of containers until ctx ends. Without it, every look
// lists them.
func (c *capture) listen(ctx context.Context) {
	for {
		err := c.engine.events(ctx, func() {
			c.fresh.Store(absent + 1) // prune wants to miss a container a few times
			c.listening.Store(true)
		})
		c.listening.Store(false)
		if errors.Is(err, errNoEvents) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(c.every):
		}
	}
}

// containers returns the last list if nothing can have changed since.
func (c *capture) containers(ctx context.Context) (list []container, isNew bool, err error) {
	if c.listening.Load() && c.fresh.Load() <= 0 && time.Since(c.listed) < listEvery {
		return c.list, false, nil
	}
	c.fresh.Add(-1) // before the list, so that a change meanwhile counts
	at := time.Now()
	if list, err = c.engine.list(ctx); err != nil {
		c.listed = time.Time{}
		return nil, false, err
	}
	c.list, c.listed = list, at
	return list, true, nil
}

// look starts a follower for each running container, and reads those that
// have ended since the last look.
func (c *capture) look(ctx context.Context, wg *sync.WaitGroup) error {
	list, isNew, err := c.containers(ctx)
	if err != nil {
		return err
	}
	if isNew {
		c.prune(list)
	}
	c.round++
	if c.store.Paused() {
		return nil // the engine's own buffer keeps the newest lines meanwhile
	}
	for _, x := range list {
		if !logstore.ValidID(x.instance()) {
			continue
		}
		w := c.watch(x.ID)
		c.mu.Lock()
		following, ended := w.cancel != nil, w.ended
		if following && !x.up() {
			w.cancel() // the next look reads the rest
		}
		c.mu.Unlock()
		switch {
		case following:
			if c.round%150 == 0 { // a server can go on after writing a crash report
				wg.Go(func() { c.crashes(ctx, x.instance(), x.ID, true) })
			}
		case x.up():
			c.follow(ctx, wg, x, w)
		case ended == "" || c.round%5 == 0:
			d, err := c.engine.inspect(ctx, x.ID)
			run := d.State.StartedAt + " " + d.State.FinishedAt
			if err != nil || run == ended {
				continue
			}
			wg.Go(func() {
				if !w.reading.TryLock() {
					return
				}
				err := c.read(ctx, x.instance(), x.ID, false)
				w.reading.Unlock()
				if err == nil {
					c.crashes(ctx, x.instance(), x.ID, false)
					c.mu.Lock()
					w.ended = run
					c.mu.Unlock()
				} else {
					report(ctx, x.instance(), err)
				}
			})
		}
	}
	return nil
}

func (c *capture) watch(id string) *watch {
	c.mu.Lock()
	defer c.mu.Unlock()
	w := c.watching[id]
	if w == nil {
		w = &watch{}
		c.watching[id] = w
	}
	return w
}

func (c *capture) follow(ctx context.Context, wg *sync.WaitGroup, x container, w *watch) {
	ctx, cancel := context.WithCancel(ctx)
	stopped := make(chan struct{})
	c.mu.Lock()
	w.cancel, w.stopped, w.ended = cancel, stopped, ""
	c.mu.Unlock()
	wg.Go(func() {
		defer cancel()
		c.crashes(ctx, x.instance(), x.ID, true) // of the run before
		w.reading.Lock()
		err := c.read(ctx, x.instance(), x.ID, true)
		w.reading.Unlock()
		report(ctx, x.instance(), err)
		c.mu.Lock()
		w.cancel = nil
		c.mu.Unlock()
		close(stopped)
	})
}

func report(ctx context.Context, instance string, err error) {
	if err != nil && ctx.Err() == nil && !errors.Is(err, logstore.ErrPaused) && !errors.Is(err, errNotFound) {
		slog.Error("the output of a container could not be stored. Trying again", "instance", instance, "error", err)
	}
}

// finish reads what is left of a stopped container.
func (c *capture) finish(ctx context.Context, instance, name string) error {
	if !logstore.ValidID(instance) {
		return fmt.Errorf("bad instance id %q", instance)
	}
	d, err := c.engine.inspect(ctx, name)
	if errors.Is(err, errNotFound) {
		return nil
	} else if err != nil {
		return err
	}
	w := c.watch(d.ID)
	c.mu.Lock()
	cancel, stopped := w.cancel, w.stopped
	c.mu.Unlock()
	if cancel != nil {
		cancel()
		<-stopped
	}
	w.reading.Lock()
	err = c.read(ctx, instance, d.ID, false)
	w.reading.Unlock()
	set := c.store.Set(instance)
	if errors.Is(err, logstore.ErrPaused) || err == nil && c.store.Paused() {
		set.SetMarks(map[string]string{lostMark: "1"})
		return set.Flush()
	}
	if err != nil {
		return err
	}
	c.crashes(ctx, instance, d.ID, false)
	return set.Flush()
}

// prune forgets containers that no longer exist.
func (c *capture) prune(list []container) {
	here := map[string]bool{}
	for _, x := range list {
		here[x.ID], here[x.instance()] = true, true
	}
	gone := func(id string) bool {
		if here[id] {
			delete(c.missing, id)
			return false
		}
		c.missing[id]++
		return c.missing[id] >= absent
	}
	for _, id := range c.store.IDs() {
		set := c.store.Set(id)
		drop := map[string]string{}
		for k := range set.Marks(posMark) {
			if cid := strings.TrimPrefix(k, posMark); gone(cid) {
				drop[k] = ""
				delete(c.missing, cid)
				c.mu.Lock()
				delete(c.watching, cid)
				c.mu.Unlock()
			}
		}
		if marks := set.Marks(""); len(marks) > 0 && gone(id) {
			for k := range marks {
				drop[k] = ""
			}
			delete(c.missing, id)
			set.EndGap(time.Now()) // the server was removed while logging was paused
		}
		if len(drop) > 0 {
			set.SetMarks(drop)
		}
	}
}

// position tells where to go on in the output of a container. It is stored
// together with the lines.
//
// Time alone is not enough: Podman gives whole seconds, and Docker can store
// two streams slightly out of order. So reading starts again at From and skips
// the Count pieces that were already there. If the first piece is another one
// than before, the engine has deleted old output in the meantime.
type position struct {
	base
	Last int64 `json:"last"` // newest time so far
	next base
}

type base struct {
	From  int64  `json:"from"`
	Count int    `json:"count"`
	First uint64 `json:"first"`
}

func (b *base) add(at int64, sum uint64) {
	if b.Count == 0 {
		b.From, b.First = at, sum
	}
	if at >= b.From {
		b.Count++
	}
}

func (p *position) add(at int64, sum uint64) {
	p.base.add(at, sum)
	if p.next.Count > 0 || at >= p.From+int64(window) {
		p.next.add(at, sum)
	}
	if p.next.Count > 0 && at >= p.next.From+int64(window) {
		p.base, p.next = p.next, base{}
		p.next.add(at, sum)
	}
	p.Last = max(p.Last, at)
}

// read copies the output of a container into the log of its instance, from
// where the last read ended. With follow it goes on until the container stops.
func (c *capture) read(ctx context.Context, instance, id string, follow bool) error {
	set := c.store.Set(instance)
	key := posMark + id
	var pos position
	if m := set.Mark(key); m != "" {
		if err := json.Unmarshal([]byte(m), &pos); err != nil {
			slog.Error("the place in a log was lost, so some lines may repeat", "instance", instance, "error", err)
		}
	}
	skip, checked := pos.Count, pos.Count == 0
	in, err := c.engine.open(ctx, id, pos.From, follow)
	if err != nil {
		return err
	}
	defer in.Close()
	if checked {
		resumed(set)
	}

	var (
		lines   []logstore.Line
		size    int
		day     string
		safe    = pos // after the last complete line
		pending = map[string]*bytes.Buffer{}
	)
	store := func() error {
		if len(lines) == 0 {
			return nil
		}
		b, _ := json.Marshal(safe)
		err := set.Append(lines, map[string]string{key: string(b)})
		lines, size = nil, 0
		return err
	}
	add := func(stream string, at int64, text string) error {
		t := time.Unix(0, at)
		// The store keeps lines and position together only within one day.
		if d := t.UTC().Format(time.DateOnly); d != day {
			if err := store(); err != nil {
				return err
			}
			day = d
		}
		lines = append(lines, logstore.Line{Time: t, Stream: stream, Text: text})
		size += len(text)
		return nil
	}

	for {
		p, err := in.next()
		if err != nil {
			// Only when the container has stopped, half a line is all there is.
			// Otherwise the next read gets it again, complete.
			if err == io.EOF && !follow && len(pending) > 0 {
				for stream, b := range pending {
					if err := add(stream, pos.Last, b.String()); err != nil {
						return err
					}
				}
				safe = pos
			}
			if e := store(); e != nil {
				return e
			}
			if err == io.EOF || errors.Is(err, io.ErrUnexpectedEOF) && follow || ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		if !checked {
			checked = true
			if p.sum == pos.First {
				resumed(set)
			} else {
				if p.at > pos.Last {
					to := time.Unix(0, p.at).UTC()
					set.AddGap(logstore.Gap{From: time.Unix(0, pos.Last).UTC(), To: &to, Reason: logstore.AgentStopped})
				}
				skip = -1
			}
		}
		if skip > 0 {
			skip--
			continue
		}
		if skip < 0 { // only the time is left to go by
			if p.at <= pos.Last {
				continue
			}
			skip, pos = 0, position{}
		}
		pos.add(p.at, p.sum)
		b := pending[p.stream]
		if !p.end && (b == nil || b.Len() < maxPending) {
			if b == nil {
				b = &bytes.Buffer{}
				pending[p.stream] = b
			}
			b.Write(p.text)
			continue
		}
		text := string(p.text)
		if b != nil {
			text = b.String() + text
			delete(pending, p.stream)
		}
		if err := add(p.stream, p.at, text); err != nil {
			return err
		}
		if len(pending) > 0 {
			continue
		}
		safe = pos
		if in.idle() || len(lines) >= batchLines || size >= batchBytes {
			if err := store(); err != nil {
				return err
			}
		}
	}
}

// resumed is called when the engine still has everything since the last read.
// A pause has then lost nothing, unless a container was removed during it.
func resumed(set *logstore.Set) {
	if set.Mark(lostMark) != "" {
		set.SetMarks(map[string]string{lostMark: ""})
		return
	}
	set.DropGap()
}
