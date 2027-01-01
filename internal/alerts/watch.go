package alerts

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// message is what a phone or a Discord channel shows.
type message struct {
	Title string    `json:"title"`
	Body  string    `json:"body"`
	Link  string    `json:"link"` // page of the console
	Tag   string    `json:"tag"`  // a later message with the same tag replaces it
	Good  bool      `json:"good"` // the problem is over
	Time  time.Time `json:"time"`
}

// news is one change of an alert that somebody should hear about.
type news struct {
	id, category, key string // changes with the same key share a message
	message
}

// watch looks at everything once, opens and ends alerts, and queues messages
// about that.
func (s *Service) watch(ctx context.Context, now time.Time) error {
	var changed []string
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		set, err := s.settings(ctx, tx)
		if err != nil {
			return err
		}
		var found []finding
		for _, c := range checks {
			list, err := c(ctx, tx, set)
			if err != nil {
				return err
			}
			found = append(found, list...)
		}
		list, err := many(ctx, tx, selectAlerts+` WHERE resolved_at IS NULL FOR UPDATE`, scanAlert)
		if err != nil {
			return err
		}
		open := map[subject]alert{}
		for _, a := range list {
			open[subject{a.Kind, a.Subject}] = a
		}

		var all []news
		end := func(a alert, f *finding) error {
			if _, err := tx.Exec(ctx, `UPDATE alerts SET resolved_at = greatest(now(), opened_at) WHERE id = $1`, a.ID); err != nil {
				return err
			}
			delete(s.clearAt, subject{a.Kind, a.Subject})
			changed = append(changed, a.ID)
			if f != nil {
				body := a.Title + ", which lasted " + lasted(now.Sub(a.OpenedAt)) + "."
				if a.Category == failure {
					body = "The last one worked."
				}
				all = append(all, news{a.ID, a.Category, "end " + a.Kind + f.group, message{f.better, body, a.Link, a.ID, true, now}})
			}
			return nil
		}
		start := func(f finding) error {
			a, err := one(ctx, tx, `INSERT INTO alerts (kind, subject_id, cause, title, detail, link) VALUES ($1, $2, $3, $4, $5, $6)
				RETURNING id, kind, title, detail, link, opened_at, resolved_at, subject_id::text, cause`, scanAlert, f.kind, f.id, f.cause, f.title, f.detail, f.link)
			if err != nil {
				return err
			}
			delete(s.since, f.subject)
			changed = append(changed, a.ID)
			all = append(all, news{a.ID, a.Category, "start " + f.kind + f.group, message{f.title, f.detail, f.link, a.ID, false, now}})
			return nil
		}

		seen := map[subject]bool{}
		for _, f := range found {
			seen[f.subject] = true
			a, isOpen := open[f.subject]
			if f.state != problem {
				delete(s.since, f.subject)
			}
			if f.state != gone {
				delete(s.clearAt, f.subject)
			}
			switch {
			case f.state == problem && isOpen && a.cause != f.cause:
				if err := end(a, nil); err != nil {
					return err
				}
				if err := start(f); err != nil {
					return err
				}
			case f.state == problem && !isOpen:
				if now.Sub(first(s.since, f.subject, now)) >= f.after {
					if err := start(f); err != nil {
						return err
					}
				}
			case f.state == ended && isOpen:
				if err := end(a, nil); err != nil {
					return err
				}
			case f.state == gone && isOpen:
				if now.Sub(first(s.clearAt, f.subject, now)) >= f.calm {
					if err := end(a, &f); err != nil {
						return err
					}
				}
			}
		}
		// What no check mentions any more was removed.
		for k, a := range open {
			if !seen[k] {
				if err := end(a, nil); err != nil {
					return err
				}
			}
		}
		for k := range s.since {
			if !seen[k] {
				delete(s.since, k)
			}
		}
		return queue(ctx, tx, join(all))
	})
	if err != nil {
		return err
	}
	for _, id := range changed {
		s.Hub.Changed("alert", id)
	}
	if len(changed) > 0 {
		s.wakeSender()
	}
	return nil
}

func first(m map[subject]time.Time, k subject, now time.Time) time.Time {
	if t, ok := m[k]; ok {
		return t
	}
	m[k] = now
	return now
}

// join makes one message of what happened together, such as three servers that
// went down with their host.
func join(all []news) []news {
	var out []news
	at := map[string]int{}
	more := map[string][]string{}
	for _, n := range all {
		if _, ok := at[n.key]; ok {
			more[n.key] = append(more[n.key], n.Title)
			continue
		}
		at[n.key] = len(out)
		out = append(out, n)
	}
	for key, titles := range more {
		n := &out[at[key]]
		n.Title += fmt.Sprintf(", and %d more", len(titles))
		n.Body += "\nAlso: " + strings.Join(titles, ", ") + "."
		n.Link = "/alerts"
	}
	return out
}

// queue keeps messages for everyone who sees all servers, because each goes to all of a category.
func queue(ctx context.Context, tx pgx.Tx, all []news) error {
	for _, n := range all {
		if _, err := tx.Exec(ctx, `INSERT INTO alert_messages (channel_id, content) SELECT c.id, $1 FROM alert_channels c LEFT JOIN users u ON u.id = c.user_id
			WHERE $2 = ANY (c.categories) AND u.disabled_at IS NULL AND u.role IS DISTINCT FROM 'limited'`, n.message, n.category); err != nil {
			return err
		}
	}
	return nil
}

func lasted(d time.Duration) string {
	unit := func(n int, one string) string {
		if n == 1 {
			return "1 " + one
		}
		return fmt.Sprintf("%d %ss", n, one)
	}
	switch m := int(d.Round(time.Minute).Minutes()); {
	case m < 1:
		return "less than a minute"
	case m < 120:
		return unit(m, "minute")
	case m < 48*60:
		return unit(m/60, "hour")
	default:
		return unit(m/(24*60), "day")
	}
}
