package lifecycle

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"craftmatrix/internal/identity/audit"
	"craftmatrix/internal/jobs"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
)

// The shared bans and whitelist are kept here, but each server only reads its
// own files. After a change, and after every start, a server's files are
// compared with the shared lists, and a manage_players job makes up for what
// is missing. Its files are then read again, until nothing is.

// mostChanges is what fits in one manage_players job.
const mostChanges = 100

// trySyncAfter is the pause after each failed try. The last one repeats.
var trySyncAfter = []time.Duration{time.Minute, 15 * time.Minute, time.Hour, 4 * time.Hour}

type sharedPlayer struct {
	List      string    `json:"-"`
	Name      string    `json:"name"`
	Reason    *string   `json:"reason"`
	AddedBy   string    `json:"added_by"`
	ChangedAt time.Time `json:"added_at"`
	Revision  int64     `json:"-"`
	Removed   bool      `json:"-"`
}

const selectShared = `SELECT list, name, reason, added_by, changed_at, revision, removed FROM shared_players`

// list and removes tell what an action does to which list.
func (c playerChange) list() string {
	switch c.Action {
	case "whitelist_add", "whitelist_remove":
		return "whitelist"
	case "ban", "unban":
		return "ban"
	}
	return ""
}

func (c playerChange) removes() bool { return c.Action == "whitelist_remove" || c.Action == "unban" }

func (p sharedPlayer) change() playerChange {
	switch {
	case p.List == "ban" && p.Removed:
		return playerChange{Action: "unban", Name: p.Name}
	case p.List == "ban":
		return playerChange{Action: "ban", Name: p.Name, Reason: p.Reason}
	case p.Removed:
		return playerChange{Action: "whitelist_remove", Name: p.Name}
	}
	return playerChange{Action: "whitelist_add", Name: p.Name}
}

type sharedServer struct {
	InstanceID string  `json:"instance_id"`
	Name       string  `json:"name"`
	State      string  `json:"state"`
	Running    bool    `json:"running"`
	Problem    *string `json:"problem"`
	Whitelist  bool    `json:"whitelist_enabled"`
}

func (s *Service) sharedView(ctx context.Context, q db.Querier) (any, error) {
	lists := map[string][]sharedPlayer{"whitelist": {}, "ban": {}}
	all, err := collect[sharedPlayer](ctx, q, selectShared+` WHERE NOT removed ORDER BY lower(name)`)
	if err != nil {
		return nil, err
	}
	for _, p := range all {
		p.ChangedAt = p.ChangedAt.UTC()
		lists[p.List] = append(lists[p.List], p)
	}
	servers, err := collect[sharedServer](ctx, q, `SELECT x.id::text, x.name, x.state, x.running, CASE WHEN x.state = 'failed' THEN x.problem END, x.whitelist FROM (
		SELECT i.id, i.name, p.problem, i.observed_state = 'running' AND h.status = 'online' AS running, coalesce((r.settings ->> 'whitelist_enabled')::boolean, false) AS whitelist,
			CASE WHEN coalesce(p.checked, false) OR NOT EXISTS (SELECT FROM shared_players) THEN 'synced' WHEN p.retry_at IS NOT NULL THEN 'failed' ELSE 'waiting' END AS state
		FROM instances i JOIN hosts h ON h.id = i.host_id
		JOIN settings_revisions r ON r.instance_id = i.id AND r.state = 'active'
		LEFT JOIN shared_player_syncs p ON p.volume_id = i.volume_id
		WHERE i.kind = 'server' AND i.software <> 'bedrock' AND i.removed_at IS NULL) x ORDER BY x.name`)
	if servers == nil {
		servers = []sharedServer{}
	}
	return obj{"whitelist": lists["whitelist"], "bans": lists["ban"], "servers": servers}, err
}

func (s *Service) listSharedPlayers(q *httpapi.Request) (any, error) {
	return s.sharedView(q.Context(), s.Pool)
}

// lockShared lets one change of the shared lists happen at a time. Nobody can
// then see a revision before one that is lower, or call a server up to date
// while there is something new.
func lockShared(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `LOCK TABLE shared_players IN SHARE ROW EXCLUSIVE MODE`)
	return err
}

func (s *Service) changeSharedPlayers(q *httpapi.Request) (any, error) {
	var in struct {
		Changes []playerChange `json:"changes"`
	}
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	ctx := q.Context()
	var out any
	err := s.write(ctx, func(tx pgx.Tx) error {
		if err := lockShared(ctx, tx); err != nil {
			return err
		}
		made := []playerChange{}
		for _, c := range in.Changes {
			if err := checkPlayer("", c); err != nil {
				return err
			}
			var reason *string
			if c.Reason != nil && c.Action == "ban" {
				if r := strings.TrimSpace(*c.Reason); r != "" {
					reason = &r
				}
			}
			tag, err := tx.Exec(ctx, `INSERT INTO shared_players AS p (list, name, reason, added_by, changed_at, revision, removed)
				SELECT $1, $2, $3, $4, clock_timestamp(), (SELECT coalesce(max(revision), 0) + 1 FROM shared_players), $5
				WHERE NOT $5 OR EXISTS (SELECT FROM shared_players WHERE list = $1 AND lower(name) = lower($2) AND NOT removed)
				ON CONFLICT (list, lower(name)) DO UPDATE SET name = excluded.name, reason = excluded.reason, added_by = excluded.added_by,
					changed_at = excluded.changed_at, revision = excluded.revision, removed = excluded.removed WHERE p.removed <> excluded.removed
					OR excluded.reason IS NOT NULL AND excluded.reason IS DISTINCT FROM p.reason`,
				c.list(), c.Name, reason, q.User.Name, c.removes())
			if err != nil {
				return err
			}
			if tag.RowsAffected() > 0 {
				made = append(made, playerChange{Action: c.Action, Name: c.Name, Reason: reason})
			}
		}
		if len(made) > 0 {
			if _, err := tx.Exec(ctx, `UPDATE shared_player_syncs SET checked = false, open = NULL, problem = NULL, tries = 0, retry_at = NULL`); err != nil {
				return err
			}
			if err := audit.By(q, audit.Succeeded).On("shared_players", "", someNames(made)).With("changes", made).Write(ctx, tx); err != nil {
				return err
			}
		}
		var err error
		out, err = s.sharedView(ctx, tx)
		return err
	})
	if err == nil {
		s.wakePlayers()
	}
	return out, err
}

// someNames lists the players of a few changes, and counts the others.
func someNames(changes []playerChange) string {
	names := []string{}
	for _, c := range changes {
		names = append(names, c.Name)
	}
	names = slices.Compact(names) // a new reason takes an unban and a ban
	if more := len(names) - 5; more > 0 {
		names = append(names[:5], fmt.Sprint(more, " more"))
	}
	return strings.Join(names, ", ")
}

// refuseShared keeps a change on one server from undoing what is meant for all.
func refuseShared(ctx context.Context, q db.Querier, changes []playerChange) error {
	for _, c := range changes {
		if !c.removes() {
			continue
		}
		var shared bool
		if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT FROM shared_players WHERE list = $1 AND lower(name) = lower($2) AND NOT removed)`, c.list(), c.Name).Scan(&shared); err != nil {
			return err
		}
		if shared {
			return httpapi.Conflict("wrong_state", c.Name+" is on the list for all servers. Remove the name there")
		}
	}
	return nil
}

func (s *Service) wakePlayers() {
	select {
	case s.wakeSync <- struct{}{}:
	default: // it is awake
	}
}

// runPlayers keeps servers up to date with the shared lists until ctx ends. It
// is on its own, because a host can be slow to answer.
func (s *Service) runPlayers(ctx context.Context) {
	t := time.NewTicker(s.CheckEvery)
	defer t.Stop()
	for {
		if err := s.syncPlayers(ctx); err != nil && ctx.Err() == nil {
			slog.Error("bringing player lists up to date", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-s.wakeSync:
		}
	}
}

// behind is a server whose files have to be compared with the shared lists.
type behind struct {
	ID, HostID, VolumeID string
	Known                int64 // removals up to this revision are done
	Open                 *int
	Failed               bool // the last job
	Since                time.Time
}

// knownAt is the newest revision at some time. Files from then may have what
// was removed later, while a name removed earlier was added by hand since.
const knownAt = `(SELECT coalesce(max(revision), 0) FROM shared_players WHERE changed_at <= %s)`

func (s *Service) syncPlayers(ctx context.Context) error {
	// A job of a batch that is still to come must not find the server busy.
	due, err := collect[behind](ctx, s.Pool, `SELECT i.id::text, i.host_id::text, i.volume_id::text, coalesce(p.revision, `+fmt.Sprintf(knownAt, "v.created_at")+`), p.open, p.problem IS NOT NULL, now()
		FROM instances i JOIN hosts h ON h.id = i.host_id JOIN volumes v ON v.id = i.volume_id
		LEFT JOIN shared_player_syncs p ON p.volume_id = i.volume_id
		WHERE i.kind = 'server' AND i.software <> 'bedrock' AND i.removed_at IS NULL AND i.observed_state = 'running' AND h.status = 'online' AND h.removed_at IS NULL
			AND NOT coalesce(p.checked, false) AND (p.retry_at IS NULL OR p.retry_at <= now()) AND EXISTS (SELECT FROM shared_players)
			AND NOT EXISTS (SELECT FROM jobs j WHERE j.instance_id = i.id AND j.finished_at IS NULL)
		ORDER BY i.host_id, i.name`)
	if err != nil {
		return err
	}
	byHost := map[string][]behind{}
	for _, b := range due {
		byHost[b.HostID] = append(byHost[b.HostID], b)
	}
	var wg sync.WaitGroup
	for _, list := range byHost {
		wg.Go(func() {
			for _, b := range list {
				if err := s.syncServer(ctx, b); err != nil && ctx.Err() == nil {
					slog.Error("bringing the player lists of a server up to date", "instance", b.ID, "error", err)
				}
			}
		})
	}
	wg.Wait()
	return nil
}

type banned struct {
	Name   string  `json:"name"`
	Reason *string `json:"reason"`
}

// missing is what a server's files need to match the shared lists. A ban with
// another reason only counts if that is newer than what is known, and wanted
// by reasons. The game needs an unban first to take it.
func missing(shared []sharedPlayer, known int64, whitelist []string, bans []banned, reasons bool) (out []playerChange) {
	for _, p := range shared {
		if p.Removed && p.Revision <= known {
			continue
		}
		there := slices.ContainsFunc(whitelist, func(n string) bool { return strings.EqualFold(n, p.Name) })
		if p.List == "ban" {
			at := slices.IndexFunc(bans, func(b banned) bool { return strings.EqualFold(b.Name, p.Name) })
			there = at >= 0
			if there && !p.Removed && reasons && p.Revision > known && p.Reason != nil && (bans[at].Reason == nil || *bans[at].Reason != *p.Reason) {
				out = append(out, playerChange{Action: "unban", Name: p.Name}, p.change())
			}
		}
		if there == p.Removed {
			out = append(out, p.change())
		}
	}
	return out
}

func (s *Service) syncServer(ctx context.Context, b behind) error {
	shared, err := collect[sharedPlayer](ctx, s.Pool, selectShared+` ORDER BY revision`)
	if err != nil || len(shared) == 0 {
		return err
	}
	newest := shared[len(shared)-1].Revision
	whitelist, bans, err := s.readPlayers(ctx, b)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return s.syncFailed(ctx, b, b.Known, agentError(err).Error())
	}
	changes := missing(shared, b.Known, whitelist, bans, true)
	if b.Open != nil && !b.Failed && len(changes) >= *b.Open {
		// The server took the reasons, but writes them in its own way.
		changes = missing(shared, b.Known, whitelist, bans, false)
	}

	if len(changes) == 0 {
		return s.write(ctx, func(tx pgx.Tx) error {
			if err := lockShared(ctx, tx); err != nil {
				return err
			}
			// Not if the lists have changed, or a job may have changed the files.
			_, err := tx.Exec(ctx, `INSERT INTO shared_player_syncs (volume_id, revision, checked)
				SELECT $1, $2, true WHERE $2 = (SELECT max(revision) FROM shared_players)
					AND NOT EXISTS (SELECT FROM jobs WHERE instance_id = $3 AND (finished_at IS NULL OR finished_at >= $4))
				ON CONFLICT (volume_id) DO UPDATE SET revision = excluded.revision, checked = true, open = NULL, problem = NULL, tries = 0, retry_at = NULL`,
				b.VolumeID, newest, b.ID, b.Since)
			return err
		})
	}
	if b.Open != nil && len(changes) >= *b.Open {
		if !slices.ContainsFunc(changes, playerChange.removes) {
			b.Known = newest // the removals are done, so they need no other try
		}
		return s.syncFailed(ctx, b, b.Known, "The server did not take the change for "+someNames(changes))
	}

	err = s.write(ctx, func(tx pgx.Tx) error {
		i, err := lockInstance(ctx, tx, b.ID)
		if err != nil {
			return err
		}
		if err := i.available(); err != nil {
			return err
		}
		if i.State != "running" || i.VolumeID == nil || *i.VolumeID != b.VolumeID {
			return httpapi.Conflict("wrong_state", "The server has changed")
		}
		if _, err := tx.Exec(ctx, `INSERT INTO shared_player_syncs (volume_id, revision, open) VALUES ($1, $2, $3)
			ON CONFLICT (volume_id) DO UPDATE SET open = excluded.open, problem = NULL, retry_at = NULL`, b.VolumeID, b.Known, len(changes)); err != nil {
			return err
		}
		_, err = s.Runner.Start(ctx, tx, jobs.NewJob{Type: "manage_players", HostID: b.HostID, InstanceID: b.ID, VolumeID: b.VolumeID,
			Params: params{Shared: true, Changes: changes[:min(len(changes), mostChanges)]}}, jobs.BySystem())
		return err
	})
	var refused *httpapi.Error
	if errors.As(err, &refused) {
		return nil // something else came first. The next round tries again
	}
	if err == nil {
		s.changed(b.ID)
	}
	return err
}

func (s *Service) readPlayers(ctx context.Context, b behind) (whitelist []string, bans []banned, err error) {
	ctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	c, err := s.client(ctx, b.HostID)
	if err != nil {
		return nil, nil, err
	}
	var out struct {
		Whitelist []string `json:"whitelist"`
		Bans      []banned `json:"bans"`
	}
	var raw json.RawMessage
	if err := c.Call(ctx, "GET", "/instances/"+b.ID+"/players", nil, &raw); err != nil {
		return nil, nil, err
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, nil, err
	}
	return out.Whitelist, out.Bans, nil
}

// syncFailed plans the next try. The reason that the server gave for its last
// job says more than why.
func (s *Service) syncFailed(ctx context.Context, b behind, known int64, why string) error {
	var tries int
	if err := s.Pool.QueryRow(ctx, `SELECT coalesce((SELECT tries FROM shared_player_syncs WHERE volume_id = $1), 0)`, b.VolumeID).Scan(&tries); err != nil {
		return err
	}
	_, err := s.Pool.Exec(ctx, `INSERT INTO shared_player_syncs AS p (volume_id, revision, problem, tries, retry_at) VALUES ($1, $2, $3, 1, now() + $4::interval)
		ON CONFLICT (volume_id) DO UPDATE SET revision = excluded.revision, problem = coalesce(p.problem, excluded.problem), tries = p.tries + 1, retry_at = excluded.retry_at, open = NULL`,
		b.VolumeID, known, why, trySyncAfter[min(tries, len(trySyncAfter)-1)])
	return err
}

// donePlayers has the files read again after a job for the shared lists.
func (s *Service) donePlayers(ctx context.Context, tx pgx.Tx, j jobs.Job, p params, o jobs.Outcome) error {
	if !p.Shared {
		return nil
	}
	// The job only counts as finished after the commit, which follows shortly.
	time.AfterFunc(300*time.Millisecond, s.wakePlayers)
	if o.State == jobs.Succeeded {
		return nil
	}
	_, err := tx.Exec(ctx, `UPDATE shared_player_syncs SET problem = nullif($2, '') WHERE volume_id = $1`, j.VolumeID, o.Message)
	return err
}

// comparePlayers has a server compared with the shared lists again once it
// runs. Someone may have unbanned a player in the game.
const comparePlayers = `UPDATE shared_player_syncs SET checked = false, open = NULL, problem = NULL, tries = 0, retry_at = NULL
	WHERE volume_id = (SELECT volume_id FROM instances WHERE id = $1)`

// playersRestored notes that the files are as old as the backup.
var playersRestored = `UPDATE shared_player_syncs SET checked = false, open = NULL, problem = NULL, tries = 0, retry_at = NULL,
	revision = ` + fmt.Sprintf(knownAt, "(SELECT created_at FROM backups WHERE id = $2)") + ` WHERE volume_id = $1`
