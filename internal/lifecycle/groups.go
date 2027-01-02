package lifecycle

import (
	"context"
	"strings"

	"craftmatrix/internal/identity/audit"
	"craftmatrix/internal/jobs"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
)

type group struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	InstanceIDs []string `json:"instance_ids"`
}

const selectGroups = `SELECT g.id, g.name, ARRAY(SELECT instance_id::text FROM group_members WHERE group_id = g.id ORDER BY position) FROM groups g`

func (s *Service) listGroups(q *httpapi.Request) (any, error) {
	return items(collect[group](q.Context(), s.Pool, selectGroups+` ORDER BY lower(g.name)`))
}

func (s *Service) createGroup(q *httpapi.Request) (any, error) {
	return s.saveGroup(q, func(ctx context.Context, tx pgx.Tx, name string) (id string, err error) {
		err = tx.QueryRow(ctx, `INSERT INTO groups (name) VALUES ($1) RETURNING id`, name).Scan(&id)
		return id, err
	})
}

func (s *Service) replaceGroup(q *httpapi.Request) (any, error) {
	return s.saveGroup(q, func(ctx context.Context, tx pgx.Tx, name string) (string, error) {
		tag, err := tx.Exec(ctx, `UPDATE groups SET name = $2, updated_at = now() WHERE id = $1`, q.ID(), name)
		if err == nil && tag.RowsAffected() == 0 {
			err = httpapi.NotFound("group")
		}
		if err != nil {
			return "", err
		}
		_, err = tx.Exec(ctx, `DELETE FROM group_members WHERE group_id = $1`, q.ID())
		return q.ID(), err
	})
}

func (s *Service) saveGroup(q *httpapi.Request, store func(ctx context.Context, tx pgx.Tx, name string) (string, error)) (any, error) {
	var in group
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return nil, httpapi.Invalid("The group needs a name")
	}
	ctx := q.Context()
	var out group
	err := s.write(ctx, func(tx pgx.Tx) error {
		id, err := store(ctx, tx, in.Name)
		if db.IsUnique(err, "groups_name_key") {
			return httpapi.Conflict("name_taken", "Another group already has that name")
		}
		if err != nil {
			return err
		}
		// A server that is being removed waits for this lock, and then leaves
		// the group again.
		if err := lockInstances(ctx, tx, in.InstanceIDs...); err != nil {
			return err
		}
		for n, member := range in.InstanceIDs {
			if _, err := getInstance(ctx, tx, member); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO group_members (group_id, instance_id, position) VALUES ($1, $2, $3)`, id, member, n+1); err != nil {
				return err
			}
		}
		if out, err = one[group](ctx, tx, "group", selectGroups+` WHERE g.id = $1`, id); err != nil {
			return err
		}
		return audit.By(q, audit.Succeeded).On("group", id, in.Name).Write(ctx, tx)
	})
	return out, err
}

func (s *Service) deleteGroup(q *httpapi.Request) (any, error) {
	ctx := q.Context()
	return nil, s.write(ctx, func(tx pgx.Tx) error {
		var name string
		err := tx.QueryRow(ctx, `DELETE FROM groups WHERE id = $1 RETURNING name`, q.ID()).Scan(&name)
		if db.NotFound(err) {
			return httpapi.NotFound("group")
		}
		if err != nil {
			return err
		}
		return audit.By(q, audit.Succeeded).On("group", q.ID(), name).Write(ctx, tx)
	})
}

func (s *Service) restartGroup(q *httpapi.Request) (any, error) {
	p, err := bindStop(q)
	if err != nil {
		return nil, err
	}
	ctx := q.Context()
	var out jobs.BatchView
	err = s.write(ctx, func(tx pgx.Tx) error {
		b, err := s.startGroup(ctx, tx, q.ID(), "restart", p, jobs.ByUser(q))
		if err != nil {
			return err
		}
		if err := audit.By(q, audit.Accepted).On("group", q.ID(), b.Label).With("batch_id", b.ID).Write(ctx, tx); err != nil {
			return err
		}
		out, err = s.Runner.BatchView(ctx, tx, b.ID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// startGroup restarts, starts or stops the members in their order, and leaves
// out those that need nothing. A restart keeps those stopped that somebody
// stopped on purpose.
func (s *Service) startGroup(ctx context.Context, tx pgx.Tx, id, action string, p params, by jobs.Requester) (jobs.Batch, error) {
	var none jobs.Batch
	g, err := one[group](ctx, tx, "group", selectGroups+` WHERE g.id = $1 FOR SHARE`, id)
	if err != nil {
		return none, err
	}
	kind, missing := jobs.GroupRestart, "running"
	where, args := `i.desired_state = 'running' AND i.observed_state <> 'stopped'`, []any{id}
	if action != "restart" {
		where, args = `i.observed_state = ANY($2)`, append(args, fitting[action])
	}
	switch action {
	case "start":
		kind, missing = jobs.GroupStart, "stopped"
	case "stop":
		kind = jobs.GroupStop
	}
	type member struct{ ID, HostID string }
	members, err := collect[member](ctx, tx, `SELECT i.id, i.host_id FROM group_members m JOIN instances i ON i.id = m.instance_id
		WHERE m.group_id = $1 AND `+where+` AND i.removed_at IS NULL ORDER BY m.position`, args...)
	if err != nil {
		return none, err
	}
	if len(members) == 0 {
		return none, httpapi.Conflict("wrong_state", "No server in the group "+g.Name+" is "+missing)
	}
	list := []jobs.NewJob{}
	for _, m := range members {
		list = append(list, jobs.NewJob{Type: action, HostID: m.HostID, InstanceID: m.ID, Params: p})
	}
	return s.Runner.StartBatch(ctx, tx, jobs.NewBatch{Kind: kind, GroupID: g.ID, Label: g.Name, Jobs: list}, by)
}
