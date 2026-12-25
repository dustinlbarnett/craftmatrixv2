package events

import (
	"context"
	"testing"
	"time"
)

func TestHub(t *testing.T) {
	h := NewHub()
	value := "old"
	h.Register("host", "viewer", func(_ context.Context, id string) (any, error) {
		if id == "gone" {
			return nil, nil
		}
		return map[string]string{"id": id, "value": value}, nil
	})
	ch, stop := h.Subscribe()
	defer stop()

	h.Changed("host", "1")
	value = "new"
	h.Changed("host", "1") // joins the first
	h.Changed("unknown", "1")
	h.Changed("host", "gone")
	h.Changed("host", "2")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go h.Run(ctx)

	for _, want := range []string{`{"id":"1","value":"new"}`, `{"id":"2","value":"new"}`} {
		select {
		case e := <-ch:
			if string(e.Data) != want || e.Name != "host" || e.MinRole != "viewer" {
				t.Errorf("got %+v %s, want %s", e, e.Data, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("no event")
		}
	}
}

func TestSlowReaderIsClosed(t *testing.T) {
	h := NewHub()
	ch, stop := h.Subscribe()
	defer stop()
	for range 300 {
		h.send(Event{Name: "host"})
	}
	n := 0
	for range ch { // ends only because the hub closed it
		n++
	}
	if n != 256 {
		t.Errorf("got %d events", n)
	}
}
