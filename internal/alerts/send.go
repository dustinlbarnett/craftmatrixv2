package alerts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

// tooOld is when a message is no longer worth sending.
const tooOld = 24 * time.Hour

// sendError is a refusal by a push service or Discord.
type sendError struct {
	message string
	final   bool          // the same message will never be accepted
	unknown bool          // the address does not exist any more
	wait    time.Duration // how long we are asked to wait
}

func (e *sendError) Error() string { return e.message }

func (s *Service) wakeSender() {
	select {
	case s.wake <- struct{}{}:
	default: // it is awake
	}
}

// sendAll sends what is queued until ctx ends. Every channel gets its messages
// in order, and a slow one does not hold up the others.
func (s *Service) sendAll(ctx context.Context) {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		more, err := s.sendDue(ctx)
		if err != nil && ctx.Err() == nil {
			slog.Error("sending alerts", "error", err)
		}
		if more && err == nil {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		case <-t.C:
		}
	}
}

type queued struct {
	id      int64
	channel channel
	message message
	tries   int
	created time.Time
}

// sendDue sends the oldest message of each channel. It returns whether there
// can be more to send right now.
func (s *Service) sendDue(ctx context.Context) (bool, error) {
	list, err := many(ctx, s.Pool, `SELECT * FROM (SELECT DISTINCT ON (m.channel_id) m.id, m.content, m.tries, m.created_at, m.retry_at, c.id::text, c.type, c.name, c.address_enc
		FROM alert_messages m JOIN alert_channels c ON c.id = m.channel_id ORDER BY m.channel_id, m.id) x WHERE retry_at <= now()`, func(row pgx.CollectableRow) (x queued, err error) {
		var retry time.Time
		err = row.Scan(&x.id, &x.message, &x.tries, &x.created, &retry, &x.channel.ID, &x.channel.Type, &x.channel.Name, &x.channel.sealed)
		return x, err
	})
	if err != nil {
		return false, err
	}
	errs := make([]error, len(list))
	var wg sync.WaitGroup
	slots := make(chan struct{}, 8)
	for i, x := range list {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			errs[i] = s.sendOne(ctx, x)
		})
	}
	wg.Wait()
	return len(list) > 0, errors.Join(errs...)
}

func (s *Service) sendOne(ctx context.Context, x queued) error {
	failed := s.send(ctx, x.channel, x.message)
	if ctx.Err() != nil {
		return nil // it is sent after the restart
	}
	if err := s.sent(ctx, x.channel.ID, failed); err != nil {
		return err
	}
	var e *sendError
	known := errors.As(failed, &e)
	if failed == nil || known && e.final || time.Since(x.created) > tooOld {
		_, err := s.Pool.Exec(ctx, `DELETE FROM alert_messages WHERE id = $1`, x.id)
		return err
	}
	wait := min(15*time.Second<<min(x.tries, 10), 30*time.Minute)
	if known {
		wait = max(wait, min(e.wait, time.Hour))
	}
	slog.Warn("an alert could not be sent. Trying again", "to", x.channel.Name, "in", wait, "error", reason(failed))
	_, err := s.Pool.Exec(ctx, `UPDATE alert_messages SET tries = tries + 1, retry_at = now() + $2::interval WHERE id = $1`, x.id, wait)
	return err
}

// sent notes how a message went. A device that turned its alerts off is
// forgotten, because its address never works again.
func (s *Service) sent(ctx context.Context, id string, failed error) error {
	var e *sendError
	switch {
	case failed == nil:
		_, err := s.Pool.Exec(ctx, `UPDATE alert_channels SET last_sent_at = now(), error = NULL WHERE id = $1`, id)
		return err
	case errors.As(failed, &e) && e.unknown:
		tag, err := s.Pool.Exec(ctx, `DELETE FROM alert_channels WHERE id = $1 AND type = 'push'`, id)
		if err != nil || tag.RowsAffected() > 0 {
			return err
		}
	}
	_, err := s.Pool.Exec(ctx, `UPDATE alert_channels SET error = $2 WHERE id = $1`, id, reason(failed))
	return err
}

func (s *Service) send(ctx context.Context, c channel, m message) error {
	if c.Type == "push" {
		d, err := s.device(c)
		if err != nil {
			return err
		}
		return s.sendPush(ctx, d, m)
	}
	url, err := s.Box.Unseal(channelPlace(c.ID), c.sealed)
	if err != nil {
		return err
	}
	return s.sendDiscord(ctx, string(url), m)
}

// post sends a request and turns a refusal into a sendError. The errors of
// net/http contain the address, so nothing may log them as they are.
func (s *Service) post(req *http.Request, who string) error {
	if s.UserAgent != "" {
		req.Header.Set("User-Agent", s.UserAgent)
	}
	res, err := s.HTTP.Do(req)
	if err != nil {
		return &sendError{message: "The control plane cannot reach " + who}
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 4<<10))
	if res.StatusCode < 300 {
		return nil
	}
	e := &sendError{message: fmt.Sprintf("%s answered with an error (%d)", who, res.StatusCode)}
	if n, err := strconv.ParseFloat(res.Header.Get("Retry-After"), 64); err == nil && n > 0 {
		e.wait = time.Duration(min(n, 3600) * float64(time.Second))
	}
	switch res.StatusCode {
	case http.StatusNotFound, http.StatusGone:
		e.unknown, e.final = true, true
	case http.StatusTooManyRequests, http.StatusRequestTimeout:
	default:
		e.final = res.StatusCode < 500
	}
	slog.Warn("an alert was refused", "by", who, "status", res.StatusCode, "answer", string(body))
	return e
}

var webhookURL = regexp.MustCompile(`^https://(?:(?:ptb|canary)\.)?discord(?:app)?\.com/api/(?:v\d+/)?webhooks/\d+/[A-Za-z0-9_-]+$`)

// plain keeps names such as my_server from becoming italic.
var plain = strings.NewReplacer(`\`, `\\`, "*", `\*`, "_", `\_`, "~", `\~`, "`", "\\`", "|", `\|`, "[", `\[`, "<", `\<`)

func (s *Service) sendDiscord(ctx context.Context, url string, m message) error {
	color := 0xD64545
	if m.Good {
		color = 0x2E9E5B
	}
	embed := map[string]any{"title": cut(plain.Replace(m.Title), 250), "description": cut(plain.Replace(m.Body), 2000), "color": color, "timestamp": m.Time.UTC().Format(time.RFC3339)}
	if s.ConsoleURL != "" && m.Link != "" {
		embed["url"] = s.ConsoleURL + m.Link
	}
	body, err := json.Marshal(map[string]any{"username": "CraftMatrix", "embeds": []any{embed}, "allowed_mentions": map[string]any{"parse": []string{}}})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url+"?wait=true", bytes.NewReader(body))
	if err != nil {
		return &sendError{message: "The address of the webhook is not valid", final: true}
	}
	req.Header.Set("Content-Type", "application/json")
	err = s.post(req, "Discord")
	var e *sendError
	if errors.As(err, &e) && e.unknown {
		e.message = "Discord does not know this webhook. It may have been deleted"
	}
	return err
}

// cut shortens a text to at most n bytes, between two letters.
func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	n -= len("…")
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}
