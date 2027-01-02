// Package observe is the control plane side of module M10: access to the logs
// on the hosts, how long they are kept, and performance history. See README.md.
package observe

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"time"

	"craftmatrix/internal/hosts/agentapi"
	"craftmatrix/internal/identity/audit"
	"craftmatrix/internal/observe/logstore"
	"craftmatrix/internal/platform/events"
	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ControlPlane is the id of the control plane's own log.
const ControlPlane = "00000000-0000-0000-0000-000000000000"

// Agents is implemented by M2.
type Agents interface {
	Client(ctx context.Context, hostID string) (*agentapi.Client, error)
}

type Config struct {
	Pool   *pgxpool.Pool
	Hub    *events.Hub
	Agents Agents
	Auth   httpapi.Auth // ends live logs when a session ends
	// Own holds the log of the control plane itself, under the id ControlPlane.
	Own *logstore.Store

	Every time.Duration // how often hosts are asked for samples. Default 1 minute
}

type Service struct {
	Config
	mu   sync.Mutex
	busy map[string]bool // hosts that are being read
	sent map[string]int  // log_days that a host has confirmed

	partitions sync.Mutex
	days       map[string]bool // that have a partition
}

func New(cfg Config) *Service {
	if cfg.Every == 0 {
		cfg.Every = time.Minute
	}
	return &Service{Config: cfg, busy: map[string]bool{}, sent: map[string]int{}, days: map[string]bool{}}
}

func (s *Service) Handlers() map[string]httpapi.Handler {
	return map[string]httpapi.Handler{
		"listLogSets":        s.listLogSets,
		"readLogLines":       s.readLogLines,
		"getHostMetrics":     s.getHostMetrics,
		"getInstanceMetrics": s.getInstanceMetrics,
		"listPlayerHistory":  s.listPlayerHistory,
		"listPlayerVisits":   s.listPlayerVisits,
		"getRetention":       s.getRetention,
		"updateRetention":    s.updateRetention,
	}
}

func (s *Service) Streams() map[string]httpapi.Stream {
	return map[string]httpapi.Stream{"downloadLogs": s.downloadLogs, "streamLogs": s.streamLogs}
}

// Run reads all hosts and deletes what is too old, until ctx ends.
func (s *Service) Run(ctx context.Context) {
	var wg sync.WaitGroup
	defer wg.Wait()
	wg.Go(func() { s.Own.Run(ctx) })
	t := time.NewTicker(s.Every)
	defer t.Stop()
	var cleaned time.Time
	for {
		if time.Since(cleaned) > time.Hour {
			if err := s.clean(ctx); err == nil {
				cleaned = time.Now()
			} else if ctx.Err() == nil {
				slog.Error("old performance history could not be deleted. Trying again", "error", err)
			}
		}
		rows, err := s.Pool.Query(ctx, `SELECT id::text FROM hosts WHERE removed_at IS NULL AND status = 'online'`)
		if err == nil {
			var ids []string
			ids, err = pgx.CollectRows(rows, pgx.RowTo[string])
			for _, id := range ids {
				wg.Go(func() { s.sync(ctx, id) })
			}
		}
		if err != nil && ctx.Err() == nil {
			slog.Error("finding hosts to measure", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// HostOnline is for hosts.Service.OnOnline. The host may be a rebuilt one, so
// it gets the settings again.
func (s *Service) HostOnline(ctx context.Context, hostID string) {
	s.mu.Lock()
	delete(s.sent, hostID)
	s.mu.Unlock()
	s.sync(ctx, hostID)
}

// HostRemoved is for hosts.Service.OnRemove. The logs stay on the host, where
// nobody can read them from here any more.
func (s *Service) HostRemoved(ctx context.Context, tx pgx.Tx, hostID string, _ bool) (func(), error) {
	_, err := tx.Exec(ctx, `DELETE FROM log_sets WHERE host_id = $1`, hostID)
	return nil, err
}

// sync brings a host and our records of it up to date.
func (s *Service) sync(ctx context.Context, hostID string) {
	s.mu.Lock()
	if s.busy[hostID] {
		s.mu.Unlock()
		return
	}
	s.busy[hostID] = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.busy, hostID)
		s.mu.Unlock()
	}()
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	c, err := s.Agents.Client(ctx, hostID)
	if err != nil {
		return // removed in the meantime
	}
	for _, x := range []struct {
		what string
		do   func(context.Context, *agentapi.Client, string) error
	}{
		{"sending the time to keep logs", s.sendSettings},
		{"reading performance history", s.collect},
		{"reading the list of logs", s.index},
		{"reading who played", s.histories}, // needs the list
	} {
		err := x.do(ctx, c, hostID)
		if errors.Is(err, agentapi.ErrNotSent) || ctx.Err() != nil {
			return // offline, which M2 reports
		}
		if err != nil {
			slog.Warn(x.what, "host", hostID, "error", err)
		}
	}
}

type retention struct {
	LogDays    int `json:"log_days"`
	MetricDays int `json:"metric_days"`
}

func (s *Service) retention(ctx context.Context) (r retention, err error) {
	err = s.Pool.QueryRow(ctx, `SELECT log_days, metric_days FROM retention_settings`).Scan(&r.LogDays, &r.MetricDays)
	return r, err
}

func (s *Service) getRetention(q *httpapi.Request) (any, error) { return s.retention(q.Context()) }

func (s *Service) updateRetention(q *httpapi.Request) (any, error) {
	var in, old retention
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	err := pgx.BeginFunc(q.Context(), s.Pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(q.Context(), `SELECT log_days, metric_days FROM retention_settings FOR UPDATE`).Scan(&old.LogDays, &old.MetricDays); err != nil {
			return err
		}
		if _, err := tx.Exec(q.Context(), `UPDATE retention_settings SET log_days = $1, metric_days = $2`, in.LogDays, in.MetricDays); err != nil {
			return err
		}
		return audit.By(q, audit.Succeeded).With("before", old).With("after", in).Write(q.Context(), tx)
	})
	if err != nil {
		return nil, err
	}
	// The hosts get it with their next samples, within a minute.
	if err := s.clean(q.Context()); err != nil {
		slog.Error("old logs and history could not be deleted yet", "error", err)
	}
	return in, nil
}

func (s *Service) sendSettings(ctx context.Context, c *agentapi.Client, hostID string) error {
	r, err := s.retention(ctx)
	if err != nil {
		return err
	}
	s.mu.Lock()
	known := s.sent[hostID] == r.LogDays
	s.mu.Unlock()
	if known {
		return nil
	}
	call, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if err := c.Call(call, "PUT", "/settings", map[string]int{"log_days": r.LogDays}, nil); err != nil {
		return err
	}
	s.mu.Lock()
	s.sent[hostID] = r.LogDays
	s.mu.Unlock()
	return nil
}

const partitionPrefix = "metric_samples_"

// clean prepares the days to come, and deletes what is kept no longer.
func (s *Service) clean(ctx context.Context) error {
	r, err := s.retention(ctx)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	err = errors.Join(s.Own.SetDays(r.LogDays), s.prepare(ctx, now, now.AddDate(0, 0, 1), now.AddDate(0, 0, 2)))
	rows, err2 := s.Pool.Query(ctx, `SELECT c.relname FROM pg_inherits i JOIN pg_class c ON c.oid = i.inhrelid WHERE i.inhparent = 'metric_samples'::regclass`)
	if err2 != nil {
		return errors.Join(err, err2)
	}
	names, err2 := pgx.CollectRows(rows, pgx.RowTo[string])
	limit := now.AddDate(0, 0, -r.MetricDays)
	s.partitions.Lock()
	defer s.partitions.Unlock()
	for _, name := range names {
		day, e := time.Parse("20060102", strings.TrimPrefix(name, partitionPrefix))
		if e != nil || day.AddDate(0, 0, 1).After(limit) {
			continue
		}
		delete(s.days, day.Format(time.DateOnly))
		err2 = errors.Join(err2, s.alter(ctx, "DROP TABLE "+pgx.Identifier{name}.Sanitize()))
	}
	// The history of players ends with their server.
	for _, table := range []string{"player_visits", "player_history_reads"} {
		_, e := s.Pool.Exec(ctx, `DELETE FROM `+table+` WHERE instance_id IN (SELECT id FROM instances WHERE removed_at IS NOT NULL)`)
		err2 = errors.Join(err2, e)
	}
	return errors.Join(err, err2)
}

// prepare makes sure that samples of these days can be stored.
func (s *Service) prepare(ctx context.Context, times ...time.Time) error {
	s.partitions.Lock()
	defer s.partitions.Unlock()
	want := map[string]bool{}
	for _, t := range times {
		if day := t.UTC().Format(time.DateOnly); !s.days[day] {
			want[day] = true
		}
	}
	for _, day := range slices.Sorted(maps.Keys(want)) {
		var exists bool
		name := partitionPrefix + strings.ReplaceAll(day, "-", "")
		if err := s.Pool.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, name).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			if err := s.alter(ctx, `SELECT create_metric_partition($1::text::date)`, day); err != nil {
				return err
			}
		}
		s.days[day] = true
	}
	return nil
}

// alter creates or drops a partition. Because of the foreign keys, PostgreSQL
// also locks hosts and instances for that, which other modules change all the
// time. So it gives up before the database could see a deadlock and end the
// work of someone else, and tries again.
func (s *Service) alter(ctx context.Context, sql string, args ...any) error {
	for try := 1; ; try++ {
		err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout = '300ms'`); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, sql, args...)
			return err
		})
		var busy *pgconn.PgError
		if try == 20 || !errors.As(err, &busy) || busy.Code != "55P03" && busy.Code != "40P01" {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(100+rand.IntN(400)) * time.Millisecond):
		}
	}
}
