package observe

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"

	"craftmatrix/internal/hosts/agentapi"
	"craftmatrix/internal/observe/logstore"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
)

// index stores which logs a host has.
func (s *Service) index(ctx context.Context, c *agentapi.Client, hostID string) error {
	var list struct {
		Items []logstore.Summary `json:"items"`
	}
	call, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if err := c.Call(call, "GET", "/log-sets", nil, &list); err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		var here bool
		err := tx.QueryRow(ctx, `SELECT true FROM hosts WHERE id = $1 AND removed_at IS NULL FOR KEY SHARE`, hostID).Scan(&here)
		if db.NotFound(err) {
			return nil // removed in the meantime
		}
		if err != nil {
			return err
		}
		ids := []string{}
		for _, x := range list.Items {
			if !logstore.ValidID(x.ID) {
				continue
			}
			gaps := x.Gaps
			if gaps == nil {
				gaps = []logstore.Gap{}
			}
			// Logs of an instance that we do not know of are left out.
			tag, err := tx.Exec(ctx, `INSERT INTO log_sets (id, source, host_id, instance_id, first_day, last_day, size_bytes, gaps)
				SELECT $1::uuid, CASE WHEN $1::uuid = $2::uuid THEN 'agent' ELSE 'instance' END, $2::uuid, i.id, $3::text::date, $4::text::date, $5, $6
				FROM (SELECT) one LEFT JOIN instances i ON i.id = $1 AND i.host_id = $2 WHERE $1 = $2 OR i.id IS NOT NULL
				ON CONFLICT (id) DO UPDATE SET host_id = excluded.host_id, first_day = excluded.first_day, last_day = excluded.last_day, size_bytes = excluded.size_bytes,
					gaps = excluded.gaps, updated_at = now()`,
				x.ID, hostID, x.FirstDay, x.LastDay, x.Size, gaps)
			if err != nil {
				return err
			}
			if tag.RowsAffected() > 0 {
				ids = append(ids, x.ID)
			}
		}
		// What the host no longer has, has expired.
		_, err = tx.Exec(ctx, `DELETE FROM log_sets WHERE host_id = $1 AND id <> ALL($2::uuid[])`, hostID, ids)
		return err
	})
}

type logSet struct {
	ID       string          `json:"id"`
	Source   string          `json:"source"`
	Name     string          `json:"name"`
	HostID   *string         `json:"host_id"`
	Removed  bool            `json:"removed"`
	FirstDay *string         `json:"first_day"`
	LastDay  *string         `json:"last_day"`
	Size     int64           `json:"size_bytes"`
	Gaps     json.RawMessage `json:"gaps"`
}

func (s *Service) listLogSets(q *httpapi.Request) (any, error) {
	servers := q.Servers()
	own := logSet{ID: ControlPlane, Source: "control_plane", Name: "Control plane", Gaps: json.RawMessage("[]")}
	for _, x := range s.Own.List() {
		if x.ID == ControlPlane {
			own.FirstDay, own.LastDay, own.Size = x.FirstDay, x.LastDay, x.Size
			own.Gaps, _ = json.Marshal(x.Gaps)
		}
	}
	// A server that exists is listed even before its first log arrives.
	rows, err := s.Pool.Query(q.Context(), `SELECT x.id::text, x.source, x.name, x.host_id::text, x.removed, l.first_day::text, l.last_day::text, coalesce(l.size_bytes, 0), coalesce(l.gaps, '[]')
		FROM (SELECT id, 'agent' AS source, name, id AS host_id, false AS removed FROM hosts WHERE removed_at IS NULL AND status <> 'pending'
			UNION ALL SELECT i.id, 'instance', i.name, i.host_id, i.removed_at IS NOT NULL FROM instances i JOIN hosts h ON h.id = i.host_id WHERE h.removed_at IS NULL) x
		LEFT JOIN log_sets l ON l.id = x.id
		WHERE (NOT x.removed OR l.id IS NOT NULL) AND ($1::uuid[] IS NULL OR x.id = ANY($1))
		ORDER BY x.source, x.removed, x.name, x.id`, servers)
	if err != nil {
		return nil, err
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[logSet])
	if servers == nil {
		items = append([]logSet{own}, items...)
	}
	return httpapi.List[logSet]{Items: items}, err
}

// find returns the host and the name of a log set. online is what we last
// knew, so that nobody waits for a host that is off.
func (s *Service) find(ctx context.Context, id string) (hostID, name string, online bool, err error) {
	err = s.Pool.QueryRow(ctx, `SELECT h.id::text, x.name, h.status = 'online' FROM (
			SELECT host_id, name FROM instances WHERE id = $1 UNION ALL SELECT id, name FROM hosts WHERE id = $1) x
		JOIN hosts h ON h.id = x.host_id WHERE h.removed_at IS NULL`, id).Scan(&hostID, &name, &online)
	if db.NotFound(err) {
		err = httpapi.NotFound("log")
	}
	return hostID, name, online, err
}

var errOffline = httpapi.Conflict("host_offline", "The host is not reachable. Its logs can be read again when it is back")

// ask sends a request to the agent that has a log.
func (s *Service) ask(ctx context.Context, hostID, path string, header http.Header) (*http.Response, error) {
	c, err := s.Agents.Client(ctx, hostID)
	if err != nil {
		return nil, err
	}
	res, err := c.Send(ctx, "GET", path, nil, header)
	var refused *agentapi.Error
	switch {
	case err == nil || ctx.Err() != nil:
		return res, err
	case !errors.As(err, &refused):
		slog.Warn("a host did not answer a request for logs", "host", hostID, "error", err)
		return nil, errOffline
	case refused.Code == "invalid_request":
		return nil, httpapi.Invalid(refused.Message)
	}
	return nil, err
}

// params passes on the checked parameters of the request.
func params(q *httpapi.Request, names ...string) string {
	out := url.Values{}
	for _, n := range names {
		if v := q.Query(n); v != nil {
			out.Set(n, *v)
		}
	}
	return "?" + out.Encode()
}

func (s *Service) readLogLines(q *httpapi.Request) (any, error) {
	if q.ID() == ControlPlane {
		p, err := s.Own.Set(ControlPlane).Read(q.Context(), logstore.ParseQuery(q.URL.Query()))
		if errors.Is(err, logstore.ErrCursor) {
			return nil, httpapi.Invalid("The cursor is not valid")
		}
		return p, err
	}
	hostID, _, online, err := s.find(q.Context(), q.ID())
	if err != nil {
		return nil, err
	}
	if !online {
		return nil, errOffline
	}
	ctx, cancel := context.WithTimeout(q.Context(), time.Minute)
	defer cancel()
	res, err := s.ask(ctx, hostID, "/log-sets/"+q.ID()+"/lines"+params(q, "from", "to", "q", "limit", "cursor"), nil)
	if agentapi.HasCode(err, "not_found") {
		return logstore.Page{Items: []logstore.Line{}, Gaps: []logstore.Gap{}}, nil // nothing was logged yet
	}
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	var p logstore.Page
	if err := json.NewDecoder(io.LimitReader(res.Body, 64<<20)).Decode(&p); err != nil {
		return nil, err
	}
	return p, nil
}

func (s *Service) downloadLogs(q *httpapi.Request) error {
	attach := func(name string) {
		file := "log-" + strings.Map(func(r rune) rune {
			if r < ' ' || strings.ContainsRune(`/\:*?"<>|`, r) {
				return '-'
			}
			return r
		}, name) + ".txt.gz"
		q.W.Header().Set("Content-Type", "application/gzip")
		q.W.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": file}))
	}
	if q.ID() == ControlPlane {
		attach("control-plane")
		return s.Own.Set(ControlPlane).Download(q.W, q.Request)
	}
	hostID, name, online, err := s.find(q.Context(), q.ID())
	if err != nil {
		return err
	}
	if !online {
		return errOffline
	}
	res, err := s.ask(q.Context(), hostID, "/log-sets/"+q.ID()+"/download"+params(q, "from", "to"), nil)
	if agentapi.HasCode(err, "not_found") {
		return httpapi.NotFound("log yet, because nothing was logged")
	}
	if err != nil {
		return err
	}
	defer res.Body.Close()
	attach(name)
	if _, err := io.Copy(q.W, res.Body); err != nil {
		// Without its end, the browser sees that the file is not complete.
		panic(http.ErrAbortHandler)
	}
	return nil
}

const (
	checkEvery   = 20 * time.Second // whether the session is still valid
	silence      = 50 * time.Second // agents send something every 20 seconds
	retryStream  = 3 * time.Second
	writeTimeout = 20 * time.Second
)

// alive reports whether the session still exists and may read logs.
func (s *Service) alive(q *httpapi.Request) bool {
	u, err := s.Auth.Authenticate(q.Request)
	return err == nil && u != nil && u.Ready && u.On(q.ID(), "operator")
}

// streamLogs passes live lines on. If the agent goes away, it waits for it,
// because the browser gives up for good after one refused connection.
func (s *Service) streamLogs(q *httpapi.Request) error {
	if q.ID() == ControlPlane {
		s.Own.Set(ControlPlane).Follow(q.W, q.Request, func() bool { return s.alive(q) })
		return nil
	}
	hostID, _, online, err := s.find(q.Context(), q.ID())
	if err != nil {
		return err
	}
	if !online {
		return errOffline
	}
	out := http.NewResponseController(q.W)
	send := func(b string) error {
		out.SetWriteDeadline(time.Now().Add(writeTimeout)) // not every writer supports it
		if _, err := io.WriteString(q.W, b); err != nil {
			return err
		}
		return nil
	}
	q.W.Header().Set("Content-Type", "text/event-stream")
	q.W.Header().Set("X-Accel-Buffering", "no")
	if send(": connected\n\n") != nil || out.Flush() != nil {
		return nil
	}
	last, checked := q.Header.Get("Last-Event-ID"), time.Now()
	for {
		err := s.relay(q, hostID, &last, &checked, func(b string, flush bool) error {
			if err := send(b); err != nil || !flush {
				return err
			}
			return out.Flush()
		})
		if err != nil || !s.alive(q) || send(": waiting for the host\n\n") != nil || out.Flush() != nil {
			return nil
		}
		checked = time.Now()
		select {
		case <-q.Context().Done():
			return nil
		case <-time.After(retryStream):
		}
	}
}

var errEnded = errors.New("the reader is gone")

// relay copies events until the agent stops sending, which is no error.
func (s *Service) relay(q *httpapi.Request, hostID string, last *string, checked *time.Time, send func(string, bool) error) error {
	ctx, cancel := context.WithCancel(q.Context())
	defer cancel()
	quiet := time.AfterFunc(silence, cancel) // a host without power does not say goodbye
	defer quiet.Stop()
	header := http.Header{}
	if *last != "" {
		header.Set("Last-Event-ID", *last)
	}
	res, err := s.ask(ctx, hostID, "/log-sets/"+q.ID()+"/stream", header)
	if err != nil {
		return nil // also if nothing was logged yet
	}
	defer res.Body.Close()
	in := bufio.NewReader(res.Body)
	var event strings.Builder
	id := ""
	for {
		line, err := in.ReadString('\n')
		if q.Context().Err() != nil {
			return errEnded
		}
		if err != nil {
			return nil
		}
		quiet.Reset(silence)
		event.WriteString(line)
		if v, ok := strings.CutPrefix(line, "id: "); ok {
			id = strings.TrimSpace(v)
		}
		if line != "\n" {
			continue
		}
		// Only whole events are passed on, so a retry can start after the last.
		if send(event.String(), in.Buffered() == 0) != nil {
			return errEnded
		}
		event.Reset()
		if id != "" {
			*last = id
		}
		if time.Since(*checked) > checkEvery {
			if !s.alive(q) {
				return errEnded
			}
			*checked = time.Now()
		}
	}
}
