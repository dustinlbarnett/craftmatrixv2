package hosts

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"craftmatrix/internal/hosts/agentapi"
	"craftmatrix/internal/identity/audit"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/httpapi"
	"craftmatrix/pkg/enroll"

	"github.com/jackc/pgx/v5"
)

const (
	sendAgentTime = 10 * time.Minute // for the program to reach the host
	updateTime    = 15 * time.Minute // for all of an update
)

// agentUpdate is the column agent_update. It is null when nothing runs and
// the last update did not fail.
type agentUpdate struct {
	ID        string    `json:"id"`
	State     string    `json:"state"` // running or failed
	Version   string    `json:"version"`
	Message   *string   `json:"message"`
	StartedAt time.Time `json:"started_at"`
	// SentAt is when the request to the agent ended, by the database clock. A
	// later status that does not know the update means that it never arrived.
	SentAt *time.Time `json:"sent_at"`
}

func (s *Service) updateAgent(q *httpapi.Request) (any, error) {
	ctx, id := q.Context(), q.ID()
	u := agentUpdate{ID: newID(), State: "running", Version: s.Version}
	var arch string
	var out obj
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		var name, status string
		var version, runsOn *string
		var old *agentUpdate
		err := tx.QueryRow(ctx, `SELECT name, status, agent_version, agent_arch, agent_update, now() FROM hosts
			WHERE id = $1 AND removed_at IS NULL FOR NO KEY UPDATE`, id).Scan(&name, &status, &version, &runsOn, &old, &u.StartedAt)
		if db.NotFound(err) {
			return httpapi.NotFound("host")
		}
		if err != nil {
			return err
		}
		switch {
		case old != nil && old.State == "running":
			return httpapi.Conflict("wrong_state", "The agent on this host is already being updated")
		case status != "online":
			return httpapi.Conflict("host_offline", "The host does not answer, so its agent cannot be updated from here")
		case !outdated(version, s.Version):
			return httpapi.Conflict("wrong_state", "The agent on this host is up to date")
		case runsOn == nil:
			return httpapi.Conflict("agent_outdated", "This agent cannot be updated from the console yet. Run the install command on the host once more")
		}
		var busy bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM jobs WHERE host_id = $1 AND state IN ('queued', 'running', 'disconnected'))`, id).Scan(&busy); err != nil {
			return err
		}
		if busy {
			return httpapi.Conflict("instance_busy", "A job is running on this host. Update the agent when it is done")
		}
		arch = *runsOn
		if _, err := tx.Exec(ctx, `UPDATE hosts SET agent_update = $2, updated_at = now() WHERE id = $1`, id, u); err != nil {
			return err
		}
		if out, err = s.view(ctx, tx, id); err != nil {
			return err
		}
		return audit.By(q, audit.Accepted).On("host", id, name).With("version", u.Version).Write(ctx, tx)
	})
	if err != nil {
		return nil, err
	}
	s.Hub.Changed("host", id)
	s.background(func(ctx context.Context) {
		if err := s.sendAgent(ctx, id, arch, u); err != nil && ctx.Err() == nil {
			slog.Error("updating an agent", "host", id, "error", err)
		}
	})
	return out, nil
}

func newID() string {
	b := make([]byte, 16)
	rand.Read(b)
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// sendAgent sends the signed program and stores a failure. How the
// installation goes comes with the status of the host.
func (s *Service) sendAgent(ctx context.Context, hostID, arch string, u agentUpdate) error {
	err := func() error {
		c, err := s.conns.get(ctx, hostID)
		if err != nil {
			return err
		}
		f, err := s.Install.Open(program(arch))
		if err != nil {
			return err
		}
		defer f.Close()
		query, err := s.CA.SignRelease(enroll.Release{ID: u.ID, Version: u.Version, Arch: arch, SHA256: s.install[program(arch)], IssuedAt: time.Now().Unix()})
		if err != nil {
			return err
		}
		call, cancel := context.WithTimeout(ctx, sendAgentTime)
		defer cancel()
		res, err := c.Send(call, "PUT", "/agent?"+query.Encode(), f, http.Header{"Content-Type": {"application/octet-stream"}})
		if err == nil {
			res.Body.Close()
		}
		return err
	}()
	if ctx.Err() != nil {
		return ctx.Err() // endLostUpdates takes care of it after the restart
	}
	var refused *agentapi.Error
	if errors.As(err, &refused) {
		return s.endUpdate(ctx, s.Pool, hostID, u.ID, refused.Message)
	}
	if err != nil {
		// The agent may have got everything, so the next status decides.
		slog.Warn("sending an update to an agent", "host", hostID, "error", err)
	}
	if _, err := s.Pool.Exec(ctx, `UPDATE hosts SET agent_update = agent_update || jsonb_build_object('sent_at', clock_timestamp())
		WHERE id = $1 AND agent_update->>'id' = $2`, hostID, u.ID); err != nil {
		return err
	}
	s.Kick(hostID)
	return nil
}

// endUpdate stores that a running update failed.
func (s *Service) endUpdate(ctx context.Context, q db.Querier, hostID, updateID, message string) error {
	var name, version string
	err := q.QueryRow(ctx, `UPDATE hosts SET agent_update = agent_update || jsonb_build_object('state', 'failed', 'message', $3::text)
		WHERE id = $1 AND agent_update->>'id' = $2 AND agent_update->>'state' = 'running' RETURNING name, agent_update->>'version'`,
		hostID, updateID, message).Scan(&name, &version)
	if db.NotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	slog.Warn("the update of an agent failed", "host", hostID, "version", version, "reason", message)
	s.Hub.Changed("host", hostID)
	return audit.System("updateAgent", audit.Failed).On("host", hostID, name).With("version", version).With("error", message).Write(ctx, q)
}

// storeUpdate follows the update with a status that was asked for at a time.
func (s *Service) storeUpdate(ctx context.Context, tx pgx.Tx, hostID, name string, st *agentapi.Status, asked time.Time) error {
	var arch *string
	var last *agentapi.Update
	if st.Update != nil {
		last = st.Update.Last
		if a := st.Update.Arch; s.install[program(a)] != "" {
			arch = &a
		}
	}
	var u *agentUpdate
	if err := tx.QueryRow(ctx, `UPDATE hosts SET agent_arch = $2 WHERE id = $1 RETURNING agent_update`, hostID, arch).Scan(&u); err != nil || u == nil {
		return err
	}
	drop := func() error {
		_, err := tx.Exec(ctx, `UPDATE hosts SET agent_update = NULL WHERE id = $1`, hostID)
		return err
	}
	known := last != nil && last.ID == u.ID
	switch {
	case u.State == "failed":
		if !outdated(&st.AgentVersion, u.Version) {
			return drop() // somebody ran the install command since
		}
	case known && last.State == "succeeded":
		slog.Info("an agent was updated", "host", hostID, "version", st.AgentVersion)
		if err := drop(); err != nil {
			return err
		}
		return audit.System("updateAgent", audit.Succeeded).On("host", hostID, name).With("version", u.Version).Write(ctx, tx)
	case known && last.State == "failed":
		message := "The host gave no reason"
		if last.Message != nil {
			message = *last.Message
		}
		return s.endUpdate(ctx, tx, hostID, u.ID, message)
	case !known && st.Update != nil && u.SentAt != nil && asked.After(*u.SentAt):
		return s.endUpdate(ctx, tx, hostID, u.ID, "The connection broke before the new version was on the host. Try again")
	}
	return nil
}

// endLostUpdates gives up on updates whose end nobody reported.
func (s *Service) endLostUpdates(ctx context.Context) error {
	rows, err := s.Pool.Query(ctx, `SELECT id::text, agent_update->>'id' FROM hosts
		WHERE removed_at IS NULL AND agent_update->>'state' = 'running' AND (agent_update->>'started_at')::timestamptz < now() - $1::interval`, updateTime)
	if err != nil {
		return err
	}
	type update struct{ Host, ID string }
	lost, err := pgx.CollectRows(rows, pgx.RowToStructByPos[update])
	if err != nil {
		return err
	}
	for _, l := range lost {
		if err := s.endUpdate(ctx, s.Pool, l.Host, l.ID, "The host did not say how the update ended. If it stays offline, run the install command on it"); err != nil {
			return err
		}
	}
	return nil
}
