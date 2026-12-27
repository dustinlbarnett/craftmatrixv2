package alerts

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"strings"
	"time"

	"craftmatrix/internal/identity/audit"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
)

// channel is a phone, a browser or a Discord channel.
type channel struct {
	ID         string     `json:"id"`
	Type       string     `json:"type"`
	Name       string     `json:"name"`
	Categories []string   `json:"categories"`
	Endpoint   *string    `json:"endpoint"`
	CreatedAt  time.Time  `json:"created_at"`
	LastSentAt *time.Time `json:"last_sent_at"`
	Error      *string    `json:"error"`

	sealed []byte
}

const selectChannels = `SELECT id, type, name, categories, created_at, last_sent_at, error, address_enc FROM alert_channels`

func scanChannel(row pgx.CollectableRow) (c channel, err error) {
	err = row.Scan(&c.ID, &c.Type, &c.Name, &c.Categories, &c.CreatedAt, &c.LastSentAt, &c.Error, &c.sealed)
	return c, err
}

// mine selects what a person may see and change: $1 is the user, $2 is whether
// they are an Admin.
const mine = ` (user_id = $1 OR type = 'discord' AND $2)`

func who(q *httpapi.Request) (id string, admin bool) {
	return q.User.ID, httpapi.Allows(q.User.Role, "admin")
}

func channelPlace(id string) string { return "alert_channels.address_enc/" + id }

// view adds the endpoint of a device. A webhook address is never shown.
func (s *Service) view(c channel) (channel, error) {
	if c.Type != "push" {
		return c, nil
	}
	d, err := s.device(c)
	c.Endpoint = &d.Endpoint
	return c, err
}

func (s *Service) listChannels(q *httpapi.Request) (any, error) {
	user, admin := who(q)
	list, err := many(q.Context(), s.Pool, selectChannels+` WHERE`+mine+` ORDER BY type DESC, lower(name), id`, scanChannel, user, admin)
	if err != nil {
		return nil, err
	}
	out := []channel{}
	for _, c := range list {
		if c, err = s.view(c); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	key, err := s.key.PublicKey.Bytes()
	return map[string]any{"items": out, "push_key": base64.RawURLEncoding.EncodeToString(key)}, err
}

// own finds a channel that the person may change.
func own(ctx context.Context, tx db.Querier, q *httpapi.Request) (channel, error) {
	user, admin := who(q)
	c, err := one(ctx, tx, selectChannels+` WHERE`+mine+` AND id = $3 FOR UPDATE`, scanChannel, user, admin, q.ID())
	if db.NotFound(err) {
		return c, httpapi.NotFound("device or channel")
	}
	return c, err
}

type channelWrite struct {
	Name       string   `json:"name"`
	Categories []string `json:"categories"`
}

func (w *channelWrite) check() error {
	if w.Name = strings.TrimSpace(w.Name); w.Name == "" {
		return httpapi.Invalid("It needs a name")
	}
	return nil
}

func (s *Service) updateChannel(q *httpapi.Request) (any, error) {
	var in channelWrite
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	if err := in.check(); err != nil {
		return nil, err
	}
	ctx := q.Context()
	var out channel
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		c, err := own(ctx, tx, q)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE alert_channels SET name = $2, categories = $3 WHERE id = $1`, c.ID, in.Name, in.Categories); err != nil {
			return err
		}
		c.Name, c.Categories = in.Name, in.Categories
		if out, err = s.view(c); err != nil {
			return err
		}
		return audit.By(q, audit.Succeeded).On("alert_channel", c.ID, c.Name).With("categories", c.Categories).Write(ctx, tx)
	})
	return out, err
}

func (s *Service) deleteChannel(q *httpapi.Request) (any, error) {
	ctx := q.Context()
	return nil, pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		c, err := own(ctx, tx, q)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM alert_channels WHERE id = $1`, c.ID); err != nil {
			return err
		}
		return audit.By(q, audit.Succeeded).On("alert_channel", c.ID, c.Name).With("type", c.Type).Write(ctx, tx)
	})
}

func (s *Service) testChannel(q *httpapi.Request) (any, error) {
	ctx := q.Context()
	user, admin := who(q)
	c, err := one(ctx, s.Pool, selectChannels+` WHERE`+mine+` AND id = $3`, scanChannel, user, admin, q.ID())
	if db.NotFound(err) {
		return nil, httpapi.NotFound("device or channel")
	}
	if err != nil {
		return nil, err
	}
	err = s.send(ctx, c, message{Title: "Test from CraftMatrix", Body: "Alerts reach you here.", Link: "/alerts", Tag: "test", Good: true, Time: time.Now()})
	if e := s.sent(ctx, c.ID, err); e != nil {
		return nil, e
	}
	return nil, refused(err)
}

// refused is a failed message as an answer to the person who waits for it.
func refused(err error) error {
	if err == nil {
		return nil
	}
	return httpapi.Conflict("alert_not_sent", "This did not work. "+reason(err))
}

func (s *Service) savePushDevice(q *httpapi.Request) (any, error) {
	var in struct {
		device
		Name       string    `json:"name"`
		Categories *[]string `json:"categories"`
	}
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	in.P256dh, in.Auth = strings.TrimRight(in.P256dh, "="), strings.TrimRight(in.Auth, "=")
	if err := in.device.check(); err != nil {
		return nil, err
	}
	w := channelWrite{Name: in.Name}
	if err := w.check(); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(in.device)
	if err != nil {
		return nil, err
	}
	return s.save(q, "push", &q.User.ID, w.Name, in.Categories, in.Endpoint, raw)
}

func (s *Service) addDiscordChannel(q *httpapi.Request) (any, error) {
	var in struct {
		channelWrite
		URL string `json:"webhook_url"`
	}
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	if err := in.check(); err != nil {
		return nil, err
	}
	url := strings.TrimSpace(in.URL)
	if !webhookURL.MatchString(url) {
		return nil, httpapi.Invalid("This is not the address of a Discord webhook. It starts with https://discord.com/api/webhooks/")
	}
	if err := s.sendDiscord(q.Context(), url, message{Title: "CraftMatrix is connected", Body: "Alerts about your servers will appear in this channel.", Link: "/alerts", Good: true, Time: time.Now()}); err != nil {
		return nil, refused(err)
	}
	return s.save(q, "discord", nil, in.Name, &in.Categories, url, []byte(url))
}

// save adds a channel, or updates the one that has the same address.
func (s *Service) save(q *httpapi.Request, kind string, user *string, name string, categories *[]string, address string, secret []byte) (any, error) {
	ctx := q.Context()
	hash := sha256.Sum256([]byte(address))
	var out channel
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		// Two clicks at once wait for each other here.
		if _, err := tx.Exec(ctx, `SELECT FROM alert_settings FOR UPDATE`); err != nil {
			return err
		}
		var id string // its place names the row, so it comes first
		var others int
		err := tx.QueryRow(ctx, `SELECT coalesce((SELECT id FROM alert_channels WHERE address_hash = $1), gen_random_uuid())::text,
			(SELECT count(*) FROM alert_channels WHERE user_id IS NOT DISTINCT FROM $2 AND address_hash <> $1)`, hash[:], user).Scan(&id, &others)
		if err != nil {
			return err
		}
		if others >= 50 {
			return httpapi.Conflict("conflict", "There are 50 already. Remove one first")
		}
		c, err := one(ctx, tx, `INSERT INTO alert_channels (id, type, user_id, name, address_enc, address_hash, categories, last_sent_at)
			VALUES ($1, $2, $3, $4, $5, $6, coalesce($7, ARRAY['offline', 'performance', 'failure']), CASE $2 WHEN 'discord' THEN now() END)
			ON CONFLICT (address_hash) DO UPDATE SET user_id = excluded.user_id, name = excluded.name, address_enc = excluded.address_enc,
				categories = coalesce($7, alert_channels.categories), error = NULL
			RETURNING id, type, name, categories, created_at, last_sent_at, error, address_enc`, scanChannel,
			id, kind, user, name, s.Box.Seal(channelPlace(id), secret), hash[:], categories)
		if err != nil {
			return err
		}
		if out, err = s.view(c); err != nil {
			return err
		}
		return audit.By(q, audit.Succeeded).On("alert_channel", c.ID, c.Name).With("categories", c.Categories).Write(ctx, tx)
	})
	return out, err
}
