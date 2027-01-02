// Package alerts is module M12: it notices when servers and hosts have a
// problem, and tells phones, browsers and Discord. See README.md.
package alerts

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"craftmatrix/internal/identity/audit"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/events"
	"craftmatrix/internal/platform/httpapi"
	"craftmatrix/internal/platform/secrets"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Config struct {
	Pool *pgxpool.Pool
	Box  *secrets.Box
	Hub  *events.Hub

	// ConsoleURL is the address of the console, for the links in Discord.
	// Without it, those messages have no link.
	ConsoleURL string
	UserAgent  string
	HTTP       *http.Client // for tests

	Every time.Duration // between two looks at everything. Default 10 seconds
}

type Service struct {
	Config
	key  *ecdsa.PrivateKey // signs push messages
	wake chan struct{}

	tokenMu sync.Mutex
	tokens  map[string]token // by push service

	// Only the loop of watch uses these. After a restart, the times start again.
	since   map[subject]time.Time // when a problem without an alert was first seen
	clearAt map[subject]time.Time // when an alert's problem was first seen to be gone
}

func New(ctx context.Context, cfg Config) (*Service, error) {
	if cfg.Every == 0 {
		cfg.Every = 10 * time.Second
	}
	if cfg.HTTP == nil {
		cfg.HTTP = &http.Client{Timeout: 20 * time.Second}
	}
	// A push service or Discord has no reason to send us elsewhere.
	client := *cfg.HTTP
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	cfg.HTTP = &client
	cfg.ConsoleURL = strings.TrimSuffix(cfg.ConsoleURL, "/")
	s := &Service{Config: cfg, wake: make(chan struct{}, 1), tokens: map[string]token{}, since: map[subject]time.Time{}, clearAt: map[subject]time.Time{}}
	if err := s.loadKey(ctx); err != nil {
		return nil, err
	}
	cfg.Hub.Register("alert", "viewer", func(ctx context.Context, id string) (any, error) {
		a, err := one(ctx, cfg.Pool, selectAlerts+` WHERE id = $1`, scanAlert, id)
		if db.NotFound(err) {
			return nil, nil
		}
		return a, err
	})
	return s, nil
}

const keyPlace = "alert_settings.push_key_enc/1"

// loadKey reads the key that identifies this control plane to the push
// services. Browsers tie their subscription to it, so it never changes.
func (s *Service) loadKey(ctx context.Context) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		var sealed []byte
		if err := tx.QueryRow(ctx, `SELECT push_key_enc FROM alert_settings FOR UPDATE`).Scan(&sealed); err != nil {
			return err
		}
		if sealed != nil {
			raw, err := s.Box.Unseal(keyPlace, sealed)
			if err != nil {
				return err
			}
			s.key, err = ecdsa.ParseRawPrivateKey(elliptic.P256(), raw)
			return err
		}
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return err
		}
		raw, err := key.Bytes()
		if err != nil {
			return err
		}
		s.key = key
		_, err = tx.Exec(ctx, `UPDATE alert_settings SET push_key_enc = $1`, s.Box.Seal(keyPlace, raw))
		return err
	})
}

func (s *Service) Handlers() map[string]httpapi.Handler {
	return map[string]httpapi.Handler{
		"listAlerts":          s.listAlerts,
		"getAlertSettings":    func(q *httpapi.Request) (any, error) { return s.settings(q.Context(), s.Pool) },
		"updateAlertSettings": s.updateSettings,
		"listAlertChannels":   s.listChannels,
		"updateAlertChannel":  s.updateChannel,
		"deleteAlertChannel":  s.deleteChannel,
		"testAlertChannel":    s.testChannel,
		"savePushDevice":      s.savePushDevice,
		"addDiscordChannel":   s.addDiscordChannel,
	}
}

// Run watches and sends until ctx ends.
func (s *Service) Run(ctx context.Context) {
	var wg sync.WaitGroup
	defer wg.Wait()
	wg.Go(func() { s.sendAll(ctx) })
	t := time.NewTicker(s.Every)
	defer t.Stop()
	var cleaned time.Time
	for {
		if err := s.watch(ctx, time.Now()); err != nil && ctx.Err() == nil {
			slog.Error("looking for problems of servers and hosts", "error", err)
		}
		if time.Since(cleaned) > time.Hour {
			if _, err := s.Pool.Exec(ctx, `DELETE FROM alerts WHERE resolved_at < now() - interval '30 days'`); err == nil {
				cleaned = time.Now()
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

type settings struct {
	CPU     int `json:"cpu_percent"`
	Memory  int `json:"memory_percent"`
	Disk    int `json:"disk_percent"`
	MinTPS  int `json:"min_tps"`
	Minutes int `json:"minutes"`
}

func (s *Service) settings(ctx context.Context, q db.Querier) (x settings, err error) {
	err = q.QueryRow(ctx, `SELECT cpu_percent, memory_percent, disk_percent, min_tps, minutes FROM alert_settings`).Scan(&x.CPU, &x.Memory, &x.Disk, &x.MinTPS, &x.Minutes)
	return x, err
}

func (s *Service) updateSettings(q *httpapi.Request) (any, error) {
	var in settings
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	ctx := q.Context()
	return in, pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		old, err := s.settings(ctx, tx)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE alert_settings SET cpu_percent = $1, memory_percent = $2, disk_percent = $3, min_tps = $4, minutes = $5`, in.CPU, in.Memory, in.Disk, in.MinTPS, in.Minutes); err != nil {
			return err
		}
		return audit.By(q, audit.Succeeded).With("before", old).With("after", in).Write(ctx, tx)
	})
}

type alert struct {
	ID         string     `json:"id"`
	Kind       string     `json:"kind"`
	Category   string     `json:"category"`
	Subject    string     `json:"subject_id"`
	Title      string     `json:"title"`
	Detail     string     `json:"detail"`
	Link       string     `json:"link"`
	OpenedAt   time.Time  `json:"opened_at"`
	ResolvedAt *time.Time `json:"resolved_at"`

	cause string
}

// ForServers hides alerts about hosts and schedules, like listAlerts.
func (a alert) ForServers(may func(string) bool) any {
	if !may(a.Subject) {
		return nil
	}
	return a
}

const selectAlerts = `SELECT id, kind, title, detail, link, opened_at, resolved_at, subject_id::text, cause FROM alerts`

func scanAlert(row pgx.CollectableRow) (a alert, err error) {
	err = row.Scan(&a.ID, &a.Kind, &a.Title, &a.Detail, &a.Link, &a.OpenedAt, &a.ResolvedAt, &a.Subject, &a.cause)
	a.Category = categoryOf[a.Kind]
	return a, err
}

func (s *Service) listAlerts(q *httpapi.Request) (any, error) {
	list, err := many(q.Context(), s.Pool, `SELECT * FROM ((`+selectAlerts+` WHERE resolved_at IS NULL AND ($1::uuid[] IS NULL OR subject_id = ANY($1))) UNION ALL
		(`+selectAlerts+` WHERE resolved_at IS NOT NULL AND ($1::uuid[] IS NULL OR subject_id = ANY($1)) ORDER BY opened_at DESC LIMIT 100)) a ORDER BY opened_at DESC, id`, scanAlert, q.Servers())
	return map[string]any{"items": append([]alert{}, list...)}, err
}

func many[T any](ctx context.Context, q db.Querier, sql string, scan pgx.RowToFunc[T], args ...any) ([]T, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scan)
}

func one[T any](ctx context.Context, q db.Querier, sql string, scan pgx.RowToFunc[T], args ...any) (none T, err error) {
	list, err := many(ctx, q, sql, scan, args...)
	if err != nil {
		return none, err
	}
	if len(list) == 0 {
		return none, pgx.ErrNoRows
	}
	return list[0], nil
}

// reason is an error in words for a person, without the address, which is a
// secret and which the errors of net/http contain.
func reason(err error) string {
	var known *sendError
	if errors.As(err, &known) {
		return known.message
	}
	return "The control plane could not connect to it"
}
