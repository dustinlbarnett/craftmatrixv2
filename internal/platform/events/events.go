// Package events feeds the live updates of the streamEvents operation.
//
// A module registers how to read one of its objects, and calls Changed after
// it commits a change. The hub reads the object once and sends it to everyone
// who is listening. Changes to the same object in quick succession are sent
// as one event with the latest state.
package events

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"
)

// Event is one message of the stream.
type Event struct {
	Name string
	Data []byte
	// MinRole is the lowest role that may see the object.
	MinRole string
	// Object is what Load returned.
	Object any
}

// PerServer is an object that somebody with MinRole on a single server may see
// too. ForServers returns what they see of it, or nil for nothing.
type PerServer interface {
	ForServers(may func(instanceID string) bool) any
}

// For returns the data that a user may see, or nil. may says whether they have
// a role on a server, and everywhere whether they have it on all of them.
func (e Event) For(everywhere bool, may func(instanceID, role string) bool) []byte {
	if everywhere {
		return e.Data
	}
	o, ok := e.Object.(PerServer)
	if !ok {
		return nil
	}
	part := o.ForServers(func(id string) bool { return may(id, e.MinRole) })
	if part == nil {
		return nil
	}
	data, err := json.Marshal(part)
	if err != nil {
		slog.Error("encoding an event", "event", e.Name, "error", err)
		return nil
	}
	return data
}

// Load returns an object with the schema of its GET operation, or nil if it
// no longer exists.
type Load func(ctx context.Context, id string) (any, error)

type source struct {
	minRole string
	load    Load
}

type change struct{ name, id string }

type Hub struct {
	mu      sync.Mutex
	sources map[string]source
	subs    map[chan Event]bool
	queue   []change
	queued  map[change]bool
	wake    chan struct{}
}

func NewHub() *Hub {
	return &Hub{sources: map[string]source{}, subs: map[chan Event]bool{}, queued: map[change]bool{}, wake: make(chan struct{}, 1)}
}

// Register names an event: job, batch, instance, host, import or updates. minRole is
// the role that the object's GET operation needs.
func (h *Hub) Register(name, minRole string, load Load) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.sources[name] = source{minRole, load}
}

// Changed announces a committed change. It never blocks. Changes to a kind of
// object that nobody registered are ignored.
func (h *Hub) Changed(name, id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	c := change{name, id}
	if _, known := h.sources[name]; !known || len(h.subs) == 0 || h.queued[c] {
		return
	}
	h.queued[c] = true
	h.queue = append(h.queue, c)
	select {
	case h.wake <- struct{}{}:
	default:
	}
}

// Run sends events until ctx ends.
func (h *Hub) Run(ctx context.Context) {
	for {
		h.mu.Lock()
		var c change
		var src source
		found := len(h.queue) > 0
		if found {
			c, h.queue = h.queue[0], h.queue[1:]
			// From here on, a new change needs a new read.
			delete(h.queued, c)
			src = h.sources[c.name]
		}
		h.mu.Unlock()
		if !found {
			select {
			case <-ctx.Done():
				return
			case <-h.wake:
			}
			continue
		}
		obj, err := src.load(ctx, c.id)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			slog.Error("reading an object for the event stream", "event", c.name, "id", c.id, "error", err)
			continue
		}
		if obj == nil {
			continue
		}
		data, err := json.Marshal(obj)
		if err != nil {
			slog.Error("encoding an event", "event", c.name, "error", err)
			continue
		}
		h.send(Event{Name: c.name, Data: data, MinRole: src.minRole, Object: obj})
	}
}

func (h *Hub) send(e Event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.subs {
		select {
		case ch <- e:
		default:
			// This reader is too slow. Closing makes the browser reconnect and
			// reload its lists, instead of silently missing one event.
			delete(h.subs, ch)
			close(ch)
		}
	}
}

// Subscribe returns a channel of events. The hub closes it if the reader
// falls behind. Call stop when done.
func (h *Hub) Subscribe() (ch <-chan Event, stop func()) {
	c := make(chan Event, 256)
	h.mu.Lock()
	h.subs[c] = true
	h.mu.Unlock()
	return c, func() {
		h.mu.Lock()
		delete(h.subs, c)
		h.mu.Unlock()
	}
}
