package lifecycle

import (
	"context"
	"fmt"
	"strconv"

	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
)

// ModpackInstance is what M9 passes on from deployModpack.
type ModpackInstance struct {
	CreateBody
	HostID    string   `json:"host_id"`
	Whitelist []string `json:"initial_whitelist"`
	Operators []string `json:"initial_operators"`

	Pack     string `json:"-"` // what people know it by
	Software string `json:"-"` // fabric, forge or neoforge
	Version  string `json:"-"` // of Minecraft
	Image    string `json:"-"` // from ImageFor
	DiskMB   int64  `json:"-"` // needed on the host
}

// officialImage has a tag for each version of Java.
const officialImage = "docker.io/itzg/minecraft-server:java"

// ImageFor returns the image for a new server that cannot choose its version,
// and whether it is approved already. Old versions of Forge do not start with a
// newer Java than their own, so it has to be exactly the one that Minecraft names.
func (s *Service) ImageFor(ctx context.Context, q db.Querier, software, version string) (image string, approved bool, err error) {
	if !versionPattern.MatchString(version) || !supportsForwarding(software, &version) {
		return "", false, httpapi.Conflict("unsupported_software", fmt.Sprintf("It is made for Minecraft %s. The oldest version that can run here with this loader is %s", version, oldest[software]))
	}
	if s.Versions == nil {
		return "", false, httpapi.Conflict("source_unavailable", "The list of versions is not available")
	}
	java, err := s.Versions.Java(ctx, version)
	if err != nil {
		return "", false, err
	}
	if java == 16 {
		java = 17 // the image with Java 16 gets no updates, and Minecraft 1.17 runs on 17
	}
	image = officialImage + strconv.Itoa(java)
	all, err := column[string](ctx, q, `SELECT reference FROM approved_images WHERE kind = 'server' ORDER BY reference <> $1, created_at, reference`, image)
	if err != nil {
		return "", false, err
	}
	for _, known := range all {
		if m := javaTag.FindStringSubmatch(known); m != nil && m[1] == strconv.Itoa(java) {
			return known, true, nil
		}
	}
	return image, false, nil
}

// CreateModpack is deployInstance for M9. It writes everything in the caller's
// transaction, which must be rolled back after an error, except for the audit
// event of deployModpack. Call AfterCommit with the result once it is
// committed. The files come from Modpacks when the job runs.
func (s *Service) CreateModpack(q *httpapi.Request, tx pgx.Tx, in ModpackInstance) (Accepted, error) {
	t, err := s.ownTemplate(q.Context(), tx, in.Pack, in.Software, in.Version, in.Image, *in.MemoryMB)
	if err != nil {
		return Accepted{}, err
	}
	return s.create(q, tx, creation{CreateBody: in.CreateBody, template: &t, hostID: in.HostID, source: "new", diskMB: &in.DiskMB,
		params: params{Whitelist: in.Whitelist, Operators: in.Operators}})
}

// ownTemplate takes the place of the template that people choose, and approves
// the image. It is archived, so it is only there for the history, as if
// somebody had deleted it since.
func (s *Service) ownTemplate(ctx context.Context, tx pgx.Tx, name, software, version, image string, memoryMB int) (template, error) {
	t := template{Name: name, Kind: "server", Software: software, Version: &version, MemoryMB: memoryMB, StopTimeout: 120}
	if _, err := tx.Exec(ctx, `INSERT INTO approved_images (reference, kind) VALUES ($1, 'server') ON CONFLICT DO NOTHING`, image); err != nil {
		return t, err
	}
	err := tx.QueryRow(ctx, `INSERT INTO templates (name, kind, software, minecraft_version, image_id, memory_mb, stop_timeout_seconds, archived_at)
		SELECT $1, kind, $2, $3, id, $4, $5, now() FROM approved_images WHERE reference = $6 AND kind = 'server' RETURNING id, image_id`,
		t.Name, t.Software, t.Version, t.MemoryMB, t.StopTimeout, image).Scan(&t.ID, &t.ImageID)
	return t, err
}

// TooOld reports whether servers with this version cannot run here.
func TooOld(software, version string) bool { return !supportsForwarding(software, &version) }
