package imports

import (
	"encoding/json"

	"craftmatrix/internal/identity/audit"
	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
)

// NewWorld is what M3 needs to replace the world of a server.
type NewWorld struct {
	UploadID string `json:"-"`
	HostID   string `json:"-"`
	World    string `json:"-"`
	// WorldVersion is the Minecraft version that last saved it, nil if unknown.
	WorldVersion *string `json:"-"`
	// Check fails if a server with this software and Minecraft version must not load it.
	Check func(software string, version *string) error `json:"-"`

	InstanceID     string  `json:"instance_id"`
	ConfirmName    string  `json:"confirm_name"`
	BackupFirst    bool    `json:"backup_first"`
	WarningSeconds int     `json:"warning_seconds"`
	Message        *string `json:"message"`
}

func (s *Service) replaceWorld(q *httpapi.Request) (any, error) {
	in := struct {
		NewWorld
		Pick          *string `json:"world"`
		AcceptUpgrade bool    `json:"accept_world_upgrade"`
	}{NewWorld: NewWorld{BackupFirst: true, WarningSeconds: 30}}
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	ctx := q.Context()
	var answer any
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		r, err := get(ctx, tx, q.ID(), "FOR UPDATE")
		if err != nil {
			return err
		}
		if r.State != "ready" {
			return notReady()
		}
		var found inspection
		if err := json.Unmarshal(r.Inspection, &found); err != nil {
			return err
		}
		if len(found.Worlds) == 0 {
			return httpapi.Conflict("wrong_state", "There is no world in the files")
		}
		w, err := found.pick(r.Content, in.Pick)
		if err != nil {
			return err
		}
		out := in.NewWorld
		out.UploadID, out.HostID, out.World, out.WorldVersion = r.ID, r.HostID, w.Path, w.Version
		out.Check = func(software string, version *string) error {
			if err := w.fits(software); err != nil {
				return err
			}
			return w.loads(version, in.AcceptUpgrade, "the server")
		}
		if answer, err = s.Deployer.ReplaceWorld(ctx, tx, q, out); err != nil {
			return err
		}
		// Back to ready if the job fails, see ImportDone.
		if _, err := tx.Exec(ctx, `UPDATE imports SET state = 'consumed', instance_id = $2 WHERE id = $1`, r.ID, in.InstanceID); err != nil {
			return err
		}
		return audit.By(q, audit.Accepted).On("instance", in.InstanceID, in.ConfirmName).With("import", r.Filename).With("backup_first", in.BackupFirst).Write(ctx, tx)
	})
	if err != nil {
		return nil, err
	}
	s.Deployer.AfterCommit(answer)
	s.changed(q.ID())
	return answer, nil
}
