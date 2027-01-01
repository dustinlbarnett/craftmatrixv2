package lifecycle

import (
	"context"
	"fmt"

	"craftmatrix/internal/jobs"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
)

// worldMemoryMB is what a server gets that was made for a world, unless the
// request says otherwise.
const worldMemoryMB = 4096

// OwnImage returns the image for a Paper server with exactly this version, for
// a new server whose world decides it.
func (s *Service) OwnImage(ctx context.Context, version string) (string, error) {
	image, _, err := s.ImageFor(ctx, s.Pool, "paper", version)
	if err != nil {
		return "", err
	}
	ok, err := s.Versions.Has(ctx, "paper", version)
	if err == nil && !ok {
		err = httpapi.Conflict("unsupported_software", fmt.Sprintf("There is no Paper for Minecraft %s, which the world is from. Pick a template with a newer version", version))
	}
	return image, err
}

// NewWorld is what M6 passes on from replaceWorld.
type NewWorld struct {
	UploadID     string
	HostID       string // that has the upload
	World        string
	WorldVersion *string
	Check        func(software string, version *string) error // fails if the server must not load it

	InstanceID     string
	ConfirmName    string
	BackupFirst    bool
	WarningSeconds int
	Message        *string
}

// Batch is the answer to replaceWorld.
type Batch struct {
	jobs.BatchView
	instance string
}

// ReplaceWorld starts the jobs in the caller's transaction. Call AfterReplace
// with the result once it is committed. ImportDone hears about every outcome.
func (s *Service) ReplaceWorld(q *httpapi.Request, tx pgx.Tx, in NewWorld) (out Batch, err error) {
	ctx := q.Context()
	i, err := lockInstance(ctx, tx, in.InstanceID)
	if err != nil {
		return out, err
	}
	switch {
	case in.ConfirmName != i.Name:
		return out, httpapi.Conflict("confirmation_mismatch", "The name does not match")
	case i.Kind == "proxy":
		return out, httpapi.Conflict("unsupported_software", i.Name+" is a proxy, which has no world")
	case i.HostID != in.HostID:
		return out, httpapi.Conflict("wrong_state", "The files are on another host than "+i.Name)
	}
	if err := in.Check(i.Software, i.Version); err != nil {
		return out, err
	}
	if i.Software == "bedrock" {
		if err := s.requireAgent(ctx, tx, i.HostID, "replace the world of a Bedrock server"); err != nil {
			return out, err
		}
		// A world can name a correction that the server does not have, and that
		// must not look as if the data were from a newer version.
		in.WorldVersion = i.Version
	}
	if err := i.available(); err != nil {
		return out, err
	}
	if err := i.fits("replace_world"); err != nil {
		return out, err
	}
	by, list := jobs.ByUser(q), []jobs.NewJob{}
	if in.BackupFirst {
		first, err := newBackup(ctx, tx, i.ID, "before_world_change", nil, copyTo{}, by)
		if err != nil {
			return out, err
		}
		list = append(list, first)
	}
	p := params{UploadID: in.UploadID, World: &in.World, WarningSeconds: in.WarningSeconds, Message: in.Message}
	if in.WorldVersion != nil {
		p.WorldVersion = *in.WorldVersion
	}
	list = append(list, jobs.NewJob{Type: "replace_world", HostID: i.HostID, InstanceID: i.ID, VolumeID: *i.VolumeID, Params: p})
	batch, err := s.Runner.StartBatch(ctx, tx, jobs.NewBatch{Kind: jobs.ReplaceWorld, Label: i.Name, Jobs: list}, by)
	if err != nil {
		return out, err
	}
	out.instance = i.ID
	out.BatchView, err = s.Runner.BatchView(ctx, tx, batch.ID)
	return out, err
}

func (s *Service) AfterReplace(b Batch) { s.changed(b.instance) }

func requestWorld(_ context.Context, _ db.Querier, j jobs.Job, p params) (any, error) {
	body := obj{"action": j.Type, "instance_id": j.InstanceID, "upload_id": p.UploadID, "world": p.World, "warning_seconds": p.WarningSeconds}
	if p.Message != nil {
		body["message"] = p.Message
	}
	return body, nil
}

// worldReplaced records which version last opened the new world: the server's,
// or that of the world if the server is stopped.
const worldReplaced = `UPDATE volumes v SET minecraft_version = CASE WHEN i.desired_state = 'running' THEN i.minecraft_version ELSE nullif($3, '') END
	FROM instances i WHERE v.id = $1 AND i.id = $2`
