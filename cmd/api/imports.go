package main

import (
	"context"
	"encoding/json"

	"craftmatrix/internal/imports"
	"craftmatrix/internal/lifecycle"
	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
)

// importDeployer lets M6 create instances through M3, without either module
// knowing the other.
type importDeployer struct{ servers *lifecycle.Service }

func (d importDeployer) CreateImported(_ context.Context, tx pgx.Tx, q *httpapi.Request, in imports.Imported) (any, string, error) {
	var out lifecycle.ImportedInstance
	if err := json.Unmarshal(in.Request, &out); err != nil {
		return nil, "", httpapi.Invalid("The request body is not valid")
	}
	out.HostID, out.UploadID, out.World, out.DiskMB = in.HostID, in.UploadID, in.World, in.DiskMB
	if out.Image = in.Image; out.Image != "" {
		out.Version = *in.WorldVersion
	}
	out.Newest = in.Newest
	if in.Proxy != nil {
		b, err := json.Marshal(in.Proxy)
		if err != nil {
			return nil, "", err
		}
		if err := json.Unmarshal(b, &out.ProxyFile); err != nil {
			return nil, "", err
		}
	}
	if in.Secret != "" {
		out.Secret = &in.Secret
	}
	a, err := d.servers.CreateImported(q, tx, out)
	if err != nil {
		return nil, "", err
	}
	return a, a.InstanceID(), nil
}

func (d importDeployer) OwnImage(ctx context.Context, version string) (string, error) {
	return d.servers.OwnImage(ctx, version)
}

func (d importDeployer) Newest(ctx context.Context, templateID string) (*string, error) {
	return d.servers.Newest(ctx, templateID)
}

func (d importDeployer) ReplaceWorld(_ context.Context, tx pgx.Tx, q *httpapi.Request, in imports.NewWorld) (any, error) {
	return d.servers.ReplaceWorld(q, tx, lifecycle.NewWorld(in))
}

func (d importDeployer) AfterCommit(answer any) {
	switch a := answer.(type) {
	case lifecycle.Accepted:
		d.servers.AfterCommit(a)
	case lifecycle.Batch:
		d.servers.AfterReplace(a)
	}
}
