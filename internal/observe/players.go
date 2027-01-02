package observe

import (
	"cmp"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"craftmatrix/internal/hosts/agentapi"
	"craftmatrix/internal/observe/logstore"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
)

const (
	// historyStep is how much of a log is read and stored at once. The first
	// read covers the whole log.
	historyStep = 24 * time.Hour
	linePage    = 5000
	// bootLines is how far back to look for the end of a run that left no word.
	bootLines = 500
)

type playerEvent int

const (
	joined playerEvent = iota
	left
	stopped   // the server ends, and everybody is gone
	started   // the run before is over, whatever its log says
	linesLost // nobody knows who left meanwhile
)

// phrase finds the lines of one event. The agent searches for text, and the
// pattern then makes sure that it is not something that a player wrote in the
// chat: the name has to come first, and there is no space in it.
type phrase struct {
	event   playerEvent
	text    string
	pattern *regexp.Regexp // with the name, if there is one
}

// The game itself writes these, so they are the same with every loader, and
// plugins that change the messages in the chat do not change them.
var javaPhrases = []phrase{
	{joined, "logged in with entity id", regexp.MustCompile(`^(?:\[[^\]]*\] ?)+: ([^\s\[\]<>:*/]+)\[.*\] logged in with entity id \d`)},
	{left, "lost connection:", regexp.MustCompile(`^(?:\[[^\]]*\] ?)+: ([^\s\[\]<>:*/]+) lost connection: `)},
	{stopped, "stopping server", regexp.MustCompile(`^(?:\[[^\]]*\] ?)+: Stopping server$`)},
	{started, "starting minecraft server version", regexp.MustCompile(`^(?:\[[^\]]*\] ?)+: Starting minecraft server version `)},
}

// Names of Bedrock players can have spaces, but no commas.
var bedrockPhrases = []phrase{
	{joined, "player connected:", regexp.MustCompile(`^(?:NO LOG FILE! - )?\[[^\]]*\] Player connected: ([^,]+), xuid:`)},
	{left, "player disconnected:", regexp.MustCompile(`^(?:NO LOG FILE! - )?\[[^\]]*\] Player disconnected: ([^,]+), xuid:`)},
	{stopped, "server stop requested", regexp.MustCompile(`^(?:NO LOG FILE! - )?\[[^\]]*\] Server stop requested`)},
	{started, "starting server", regexp.MustCompile(`^(?:NO LOG FILE! - )?\[[^\]]*\] Starting Server`)},
}

// found is an event in a log.
type found struct {
	event playerEvent
	at    time.Time
	name  string
}

type visit struct {
	name     string
	from     time.Time
	to       *time.Time
	unstored bool
}

// reading is a server whose log is read for its history.
type reading struct {
	id      string
	phrases []phrase
	down    bool
	since   time.Time
	readTo  int64 // in nanoseconds. Lines up to here are done
	open    []*visit
}

// histories brings the history of players of all servers on a host up to date.
func (s *Service) histories(ctx context.Context, c *agentapi.Client, hostID string) error {
	// Whether a server is down is asked before its log is read. So the log has
	// everything from before it went down.
	rows, err := s.Pool.Query(ctx, `SELECT i.id::text, i.software, i.observed_state IN ('stopped', 'crashed', 'missing'), r.read_to,
			coalesce(r.since, greatest(i.created_at, now() - make_interval(days => k.log_days), l.first_day::timestamp AT TIME ZONE 'UTC'))
		FROM instances i CROSS JOIN retention_settings k LEFT JOIN player_history_reads r ON r.instance_id = i.id LEFT JOIN log_sets l ON l.id = i.id
		WHERE i.host_id = $1 AND i.kind = 'server' AND i.removed_at IS NULL ORDER BY i.id`, hostID)
	if err != nil {
		return err
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*reading, error) {
		r, software, to := &reading{phrases: javaPhrases}, "", (*int64)(nil)
		if err := row.Scan(&r.id, &software, &r.down, &to, &r.since); err != nil {
			return nil, err
		}
		if software == "bedrock" {
			r.phrases = bedrockPhrases
		}
		if r.readTo = r.since.UnixNano() - 1; to != nil {
			r.readTo = *to
		}
		return r, nil
	})
	if err != nil {
		return err
	}
	for _, r := range list {
		if err := s.history(ctx, c, r); err != nil {
			if ctx.Err() != nil {
				return err
			}
			slog.Warn("reading who played on a server", "instance", r.id, "error", err)
		}
	}
	return nil
}

// history reads what is new in the log of one server.
func (s *Service) history(ctx context.Context, c *agentapi.Client, r *reading) error {
	rows, err := s.Pool.Query(ctx, `SELECT name, joined_at FROM player_visits WHERE instance_id = $1 AND left_at IS NULL ORDER BY joined_at`, r.id)
	if err != nil {
		return err
	}
	if r.open, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (*visit, error) {
		v := &visit{}
		return v, row.Scan(&v.name, &v.from)
	}); err != nil {
		return err
	}
	asked := time.Now()
	// Lines can arrive late, such as after a pause of the agent, but always in
	// order. So the newest line tells how far the log goes, and not the clock.
	newest, err := logLines(ctx, c, r.id, r.readTo+1, 0, "", 1, "")
	if err != nil {
		return err
	}
	if n := len(newest.Items); n > 0 {
		for end := newest.Items[n-1].Time.UnixNano(); r.readTo < end; {
			to := min(end, r.readTo+int64(historyStep))
			events, err := findEvents(ctx, c, r, r.readTo+1, to)
			if err != nil {
				return err
			}
			visits, err := r.follow(events, func(from, start time.Time) (time.Time, error) { return endOfRun(ctx, c, r.id, from, start) })
			if err != nil {
				return err
			}
			r.readTo = to
			if err := s.storeVisits(ctx, r, visits, time.Unix(0, to)); err != nil {
				return err
			}
		}
	}
	var gone []*visit
	if r.down {
		gone = r.leave(time.Unix(0, r.readTo))
	}
	return s.storeVisits(ctx, r, gone, asked)
}

// leave ends the visits of everybody.
func (r *reading) leave(at time.Time) []*visit {
	out := r.open
	for _, v := range out {
		v.end(at)
	}
	r.open = nil
	return out
}

func (v *visit) end(at time.Time) {
	if at.Before(v.from) {
		at = v.from
	}
	v.to = &at
}

// follow goes through events in their order, and returns the visits that are
// new or have ended. endOfRun tells when a server ended that was killed.
func (r *reading) follow(events []found, endOfRun func(from, start time.Time) (time.Time, error)) (out []*visit, err error) {
	for _, e := range events {
		at := slices.IndexFunc(r.open, func(v *visit) bool { return v.name == e.name })
		switch e.event {
		case joined, left:
			if at >= 0 {
				r.open[at].end(e.at)
				out = append(out, r.open[at])
				r.open = slices.Delete(r.open, at, at+1)
			}
			if e.event == joined {
				r.open = append(r.open, &visit{name: e.name, from: e.at, unstored: true})
			}
		case started:
			if len(r.open) == 0 {
				continue
			}
			end, err := endOfRun(r.open[len(r.open)-1].from, e.at)
			if err != nil {
				return nil, err
			}
			out = append(out, r.leave(end)...)
		case stopped, linesLost:
			out = append(out, r.leave(e.at)...)
		}
	}
	for _, v := range r.open {
		if v.unstored {
			out, v.unstored = append(out, v), false
		}
	}
	return out, nil
}

// storeVisits also notes how far the log was read, so nothing counts twice.
func (s *Service) storeVisits(ctx context.Context, r *reading, visits []*visit, checked time.Time) error {
	// A player who left and came back has the old visit ended first.
	slices.SortStableFunc(visits, func(a, b *visit) int { return a.from.Compare(b.from) })
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		b := &pgx.Batch{}
		for _, v := range visits {
			b.Queue(`INSERT INTO player_visits (instance_id, name, joined_at, left_at) VALUES ($1, $2, $3, $4)
				ON CONFLICT (instance_id, name, joined_at) DO UPDATE SET left_at = excluded.left_at`, r.id, v.name, v.from, v.to)
		}
		b.Queue(`INSERT INTO player_history_reads (instance_id, since, read_to, checked_at) VALUES ($1, $2, $3, $4)
			ON CONFLICT (instance_id) DO UPDATE SET read_to = excluded.read_to, checked_at = excluded.checked_at`, r.id, r.since, r.readTo, checked)
		return tx.SendBatch(ctx, b).Close()
	})
	if err == nil && len(visits) > 0 {
		s.Hub.Changed("instance", r.id)
	}
	return err
}

// logLines reads lines between two times in nanoseconds, both included.
func logLines(ctx context.Context, c *agentapi.Client, id string, from, to int64, text string, limit int, cursor string) (p logstore.Page, err error) {
	q := url.Values{"from": {time.Unix(0, from).UTC().Format(time.RFC3339Nano)}, "limit": {strconv.Itoa(limit)}}
	if to > 0 {
		q.Set("to", time.Unix(0, to).UTC().Format(time.RFC3339Nano))
	}
	if text != "" {
		q.Set("q", text)
	}
	if cursor != "" {
		q.Set("cursor", cursor)
	}
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second) // a search takes up to 25
	defer cancel()
	res, err := c.Send(ctx, "GET", "/log-sets/"+id+"/lines?"+q.Encode(), nil, nil)
	if agentapi.HasCode(err, "not_found") {
		return p, nil // nothing was logged yet
	}
	if err != nil {
		return p, err
	}
	defer res.Body.Close()
	return p, json.NewDecoder(io.LimitReader(res.Body, 64<<20)).Decode(&p)
}

// findEvents returns what happened between two times, in order.
func findEvents(ctx context.Context, c *agentapi.Client, r *reading, from, to int64) (out []found, err error) {
	for i, x := range r.phrases {
		for cursor := ""; ; {
			p, err := logLines(ctx, c, r.id, from, to, x.text, linePage, cursor)
			if err != nil {
				return nil, err
			}
			for _, l := range p.Items {
				if l.Stream == logstore.CrashReport {
					continue
				}
				if m := x.pattern.FindStringSubmatch(l.Text); m != nil {
					e := found{event: x.event, at: l.Time}
					if len(m) > 1 {
						e.name = m[1]
					}
					out = append(out, e)
				}
			}
			for _, g := range p.Gaps {
				// Each search tells of the same gaps. One that lasts is for later.
				if i == 0 && g.To != nil && g.To.UnixNano() >= from && g.To.UnixNano() <= to {
					out = append(out, found{event: linesLost, at: g.From})
				}
			}
			if p.NextCursor == nil {
				break
			}
			cursor = *p.NextCursor
		}
	}
	slices.SortStableFunc(out, func(a, b found) int {
		if d := a.at.Compare(b.at); d != 0 {
			return d
		}
		return -cmp.Compare(a.event, b.event) // everybody leaves before somebody joins
	})
	return out, nil
}

// endOfRun guesses when a server ended that was killed, and whose next run
// began to write before start. The longest silence is most likely between the
// two. Without one, little time is lost anyway.
func endOfRun(ctx context.Context, c *agentapi.Client, id string, from, start time.Time) (time.Time, error) {
	p, err := logLines(ctx, c, id, from.UnixNano(), start.UnixNano(), "", bootLines, "")
	if err != nil || len(p.Items) == 0 {
		return start, err
	}
	end, longest := p.Items[0].Time, time.Duration(-1)
	for i, l := range p.Items[1:] {
		if d := l.Time.Sub(p.Items[i].Time); d > longest {
			end, longest = p.Items[i].Time, d
		}
	}
	return end, nil
}

// visits is the history of one server. A visit that has not ended lasts until
// the log was last read. Once the host or the server is gone, it ends there.
const visits = `WITH visits AS (
		SELECT v.name, v.joined_at, v.left_at IS NULL AND i.observed_state IN ('running', 'unhealthy', 'stopping') AS online,
			greatest(coalesce(v.left_at, r.checked_at), v.joined_at) AS until
		FROM player_visits v JOIN instances i ON i.id = v.instance_id JOIN player_history_reads r ON r.instance_id = v.instance_id
		WHERE v.instance_id = $1
	) `

func (s *Service) hasHistory(q *httpapi.Request) (since *time.Time, err error) {
	var kind string
	err = s.Pool.QueryRow(q.Context(), `SELECT i.kind, r.since FROM instances i LEFT JOIN player_history_reads r ON r.instance_id = i.id
		WHERE i.id = $1 AND i.removed_at IS NULL`, q.ID()).Scan(&kind, &since)
	if db.NotFound(err) {
		return nil, httpapi.NotFound("server")
	}
	if err == nil && kind == "proxy" {
		return nil, httpapi.Invalid("A proxy has no players of its own")
	}
	return since, err
}

type player struct {
	Name     string    `json:"name"`
	Online   bool      `json:"online"`
	First    time.Time `json:"first_seen_at"`
	Last     time.Time `json:"last_seen_at"`
	Visits   int       `json:"visits"`
	Seconds  int64     `json:"seconds_played"`
	position int
}

func (s *Service) listPlayerHistory(q *httpapi.Request) (any, error) {
	since, err := s.hasHistory(q)
	if err != nil {
		return nil, err
	}
	from, err := q.Time("from")
	if err != nil {
		return nil, err
	}
	skip, err := httpapi.Cursor[int](q)
	if err != nil {
		return nil, err
	}
	if skip == nil {
		skip = new(int)
	} else if *skip < 0 {
		return nil, httpapi.Invalid("The cursor is not valid")
	}
	played := strings.EqualFold(q.URL.Query().Get("sort"), "time_played")
	rows, err := s.Pool.Query(q.Context(), visits+`SELECT name, bool_or(online), min(joined_at), max(until), count(*) FILTER (WHERE until >= $2),
			coalesce(sum(extract(epoch FROM until - greatest(joined_at, $2))) FILTER (WHERE until >= $2), 0)::bigint AS seconds
		FROM visits WHERE $3::text IS NULL OR strpos(lower(name), lower($3)) > 0
		GROUP BY name HAVING max(until) >= $2
		ORDER BY CASE WHEN $4 THEN sum(extract(epoch FROM until - greatest(joined_at, $2))) FILTER (WHERE until >= $2) END DESC, bool_or(online) DESC, max(until) DESC, name
		LIMIT $5 OFFSET $6`, q.ID(), orBeginning(from), q.Query("q"), played, q.Limit()+1, *skip)
	if err != nil {
		return nil, err
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (p player, err error) {
		return p, row.Scan(&p.Name, &p.Online, &p.First, &p.Last, &p.Visits, &p.Seconds)
	})
	for i := range items {
		items[i].First, items[i].Last, items[i].position = items[i].First.UTC(), items[i].Last.UTC(), *skip+i+1
	}
	return struct {
		httpapi.Page[player]
		Since *time.Time `json:"since"`
	}{httpapi.NewPage(items, q.Limit(), func(p player) int { return p.position }), since}, err
}

func orBeginning(t *time.Time) time.Time {
	if t == nil {
		return time.Unix(0, 0)
	}
	return *t
}

type playerVisit struct {
	Name    string     `json:"name"`
	Joined  time.Time  `json:"joined_at"`
	Left    *time.Time `json:"left_at"`
	Seconds int64      `json:"seconds"`
}

type visitKey struct {
	Joined time.Time
	Name   string
}

func (s *Service) listPlayerVisits(q *httpapi.Request) (any, error) {
	if _, err := s.hasHistory(q); err != nil {
		return nil, err
	}
	from, err := q.Time("from")
	if err != nil {
		return nil, err
	}
	to, err := q.Time("to")
	if err != nil {
		return nil, err
	}
	after, err := httpapi.Cursor[visitKey](q)
	if err != nil {
		return nil, err
	}
	if after == nil {
		after = &visitKey{Joined: time.Now().AddDate(1, 0, 0)}
	}
	rows, err := s.Pool.Query(q.Context(), visits+`SELECT name, joined_at, CASE WHEN NOT online THEN until END, extract(epoch FROM until - joined_at)::bigint
		FROM visits WHERE ($2::text IS NULL OR name = $2) AND until >= $3 AND ($4::timestamptz IS NULL OR joined_at <= $4) AND (joined_at, name) < ($5, $6)
		ORDER BY joined_at DESC, name DESC LIMIT $7`, q.ID(), q.Query("name"), orBeginning(from), to, after.Joined, after.Name, q.Limit()+1)
	if err != nil {
		return nil, err
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (v playerVisit, err error) {
		err = row.Scan(&v.Name, &v.Joined, &v.Left, &v.Seconds)
		v.Joined = v.Joined.UTC()
		if v.Left != nil {
			v.Left = new(v.Left.UTC())
		}
		return v, err
	})
	return httpapi.NewPage(items, q.Limit(), func(v playerVisit) visitKey { return visitKey{v.Joined, v.Name} }), err
}
