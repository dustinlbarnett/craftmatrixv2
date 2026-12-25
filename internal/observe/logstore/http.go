package logstore

import (
	"compress/gzip"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

const (
	// overlap repeats the last lines to a new follower, so that none is lost
	// between reading a page and following.
	overlap      = 10 * time.Second
	heartbeat    = 20 * time.Second
	writeTimeout = 20 * time.Second
	batch        = 500
)

// ParseQuery reads the parameters of the read and download calls. Their format
// was already checked against the contract.
func ParseQuery(v url.Values) Query {
	q := Query{Text: v.Get("q"), Cursor: v.Get("cursor")}
	q.From, _ = time.Parse(time.RFC3339, v.Get("from"))
	q.To, _ = time.Parse(time.RFC3339, v.Get("to"))
	q.Limit, _ = strconv.Atoi(v.Get("limit"))
	return q
}

// Download answers with compressed text.
func (l *Set) Download(w http.ResponseWriter, r *http.Request) error {
	q := ParseQuery(r.URL.Query())
	w.Header().Set("Content-Type", "application/gzip")
	z, _ := gzip.NewWriterLevel(w, gzip.BestSpeed)
	if err := l.Text(r.Context(), z, q.From, q.To); err != nil {
		// Without its end, the browser sees that the file is not complete.
		panic(http.ErrAbortHandler)
	}
	return z.Close()
}

// Follow sends new lines as events until the reader leaves. alive is asked now
// and then whether to go on, and can be nil.
func (l *Set) Follow(w http.ResponseWriter, r *http.Request, alive func() bool) {
	at, err := time.Parse(time.RFC3339, r.Header.Get("Last-Event-ID"))
	if err != nil {
		at = l.store.Now().Add(-overlap)
	}
	out := http.NewResponseController(w)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	flush := func() error {
		out.SetWriteDeadline(time.Now().Add(writeTimeout)) // not every writer supports it
		return out.Flush()
	}
	fmt.Fprint(w, ": connected\n\n")
	if flush() != nil {
		return
	}
	beat := time.NewTicker(heartbeat)
	defer beat.Stop()
	for {
		lines, changed, err := l.After(at, batch)
		if err != nil {
			return
		}
		for _, x := range lines {
			b, _ := json.Marshal(x)
			fmt.Fprintf(w, "id: %s\nevent: log\ndata: %s\n\n", x.Time.Format(time.RFC3339Nano), b)
			at = x.Time
		}
		if len(lines) > 0 && flush() != nil {
			return
		}
		if len(lines) == batch {
			changed = nil // there may be more already
			if r.Context().Err() == nil {
				continue
			}
		}
		select {
		case <-r.Context().Done():
			return
		case <-changed:
			// A busy server writes many lines, so send them in small groups.
			select {
			case <-r.Context().Done():
				return
			case <-time.After(100 * time.Millisecond):
			}
		case <-beat.C:
			if alive != nil && !alive() {
				return
			}
			fmt.Fprint(w, ": still here\n\n")
			if flush() != nil {
				return
			}
		}
	}
}
