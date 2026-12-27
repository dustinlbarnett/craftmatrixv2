package plugins

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"craftmatrix/internal/lifecycle"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
)

// keepUnused is how long a resource pack stays that no server offers any more,
// so that earlier settings can be saved again.
const keepUnused = 30 * 24 * time.Hour

const servedAt = "/api/v1/resource-packs/"

var sha1Text = regexp.MustCompile(`^[0-9a-f]{40}$`)

func (s *store) packs() string                { return filepath.Join(s.dir, "packs") }
func (s *store) served(sha string) string     { return filepath.Join(s.packs(), sha+".zip") }
func (s *store) packUpload(sha string) string { return filepath.Join(s.dir, "pack-"+sha) }

func (s *Service) packAddress(sha string) string {
	return strings.TrimRight(s.PlayerURL, "/") + servedAt + sha + ".zip"
}

// placeOf returns the key in resource_packs for an address in the settings.
// The files that we serve are found under any address, because that of the
// installation can change.
func placeOf(address string) (place string, hosted bool) {
	if u, err := url.Parse(address); err == nil {
		if sha, ok := strings.CutSuffix(path.Base(u.Path), ".zip"); ok && sha1Text.MatchString(sha) && u.Path == servedAt+sha+".zip" {
			return sha, true
		}
	}
	return address, false
}

// resourcePackAt returns what is known about the pack at an address, or nil.
func (s *Service) resourcePackAt(ctx context.Context, address string) (*item, bool, error) {
	if address == "" {
		return nil, false, nil
	}
	place, hosted := placeOf(address)
	i := item{Enabled: true}
	err := s.Pool.QueryRow(ctx, `SELECT source, project_id, version_id, project_name, version_name, project_url, file_name, size_bytes FROM resource_packs WHERE place = $1`, place).
		Scan(&i.Source, &i.ProjectID, &i.VersionID, &i.ProjectName, &i.VersionName, &i.URL, &i.FileName, &i.Size)
	if db.NotFound(err) {
		return nil, hosted, nil
	}
	return &i, hosted, err
}

func (s *Service) getResourcePack(q *httpapi.Request) (any, error) {
	return s.viewResourcePack(q.Context(), q.ID())
}

func (s *Service) viewResourcePack(ctx context.Context, id string) (any, error) {
	x, err := getServer(ctx, s.Pool, id)
	if err != nil {
		return nil, err
	}
	t, err := x.packTarget(resourcePack)
	if err != nil {
		return nil, err
	}
	set, err := s.Settings.Properties(ctx, x.ID)
	if err != nil {
		return nil, err
	}
	if _, ok := set.Active["resource-pack"]; !ok && x.Online {
		// An imported server can have one from before.
		if c, err := s.Agents.Client(ctx, x.HostID); err == nil {
			limited, cancel := context.WithTimeout(ctx, newsTimeout)
			defer cancel()
			if now, err := hostProperties(limited, c, x.ID); err == nil {
				set.Active = now
			}
		}
	}
	all, err := s.access(ctx, s.Pool)
	if err != nil {
		return nil, err
	}
	view := func(p map[string]string) (any, error) {
		address := p["resource-pack"]
		if address == "" {
			return nil, nil
		}
		i, hosted, err := s.resourcePackAt(ctx, address)
		if err != nil {
			return nil, err
		}
		o := obj{"address": address, "hosted": hosted, "required": p["require-resource-pack"] == "true", "prompt": null(promptText(p["resource-pack-prompt"])), "size_bytes": nil}
		found := []map[string]news{nil}
		if i != nil {
			o["size_bytes"] = i.Size
			limited, cancel := context.WithTimeout(ctx, newsTimeout)
			defer cancel()
			found, _ = s.news(limited, t, all, [][]item{{*i}})
		}
		describe(o, address, i, found[0])
		return o, nil
	}
	out := obj{"active": nil, "waiting": nil, "upload_address": strings.TrimRight(s.PlayerURL, "/")}
	if out["active"], err = view(set.Active); err != nil {
		return nil, err
	}
	if set.State != "" && differs(set) {
		pack, err := view(set.Waiting)
		if err != nil {
			return nil, err
		}
		out["waiting"] = obj{"state": set.State, "error": set.Error, "pack": pack}
	}
	return out, nil
}

// packEntries are what this module sets in server.properties. An empty value
// takes an entry back, because the host leaves alone what is not named.
var packEntries = []string{"resource-pack", "resource-pack-sha1", "require-resource-pack", "resource-pack-prompt"}

func differs(p lifecycle.Properties) bool {
	for _, k := range packEntries {
		a, b := p.Active[k], p.Waiting[k]
		if _, named := p.Waiting[k]; named && a != b && !(k == "require-resource-pack" && a+b == "false") {
			return true
		}
	}
	return false
}

// largestPack is what the game downloads at most.
func largestPack(version string) int64 {
	switch {
	case version != "" && lifecycle.CompareVersions(version, "1.15") < 0:
		return 50 << 20
	case version != "" && lifecycle.CompareVersions(version, "1.18") < 0:
		return 100 << 20
	}
	return maxGamePack
}

func (s *Service) saveResourcePack(q *httpapi.Request) (any, error) {
	var in struct {
		Pack     *packVersion `json:"pack"`
		Required bool         `json:"required"`
		Prompt   *string      `json:"prompt"`
		Restart  bool         `json:"restart"`
	}
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	ctx := q.Context()
	x, err := getServer(ctx, s.Pool, q.ID())
	if err != nil {
		return nil, err
	}
	if _, err := x.packTarget(resourcePack); err != nil {
		return nil, err
	}
	set := map[string]string{"require-resource-pack": "false", "resource-pack-prompt": ""}
	if in.Required {
		set["require-resource-pack"] = "true"
	}
	if in.Prompt != nil {
		if text := strings.Join(strings.Fields(*in.Prompt), " "); text != "" {
			b, _ := json.Marshal(obj{"text": text})
			set["resource-pack-prompt"] = string(b)
		}
	}
	if in.Pack != nil {
		if in.Restart {
			if err := x.available(); err != nil { // before a download that can take long
				return nil, err
			}
		}
		address, sha, err := s.preparePack(ctx, x, *in.Pack)
		if err != nil {
			return nil, err
		}
		set["resource-pack"], set["resource-pack-sha1"] = address, sha
	} else {
		now, err := s.Settings.Properties(ctx, x.ID)
		if err != nil {
			return nil, err
		}
		if now.State == "pending" {
			now.Active = now.Waiting
		}
		address, ok := now.Active["resource-pack"]
		if ok && address == "" {
			return nil, httpapi.Conflict("wrong_state", "Choose a resource pack first")
		}
		if sha, hosted := placeOf(address); hosted {
			set["resource-pack"] = s.packAddress(sha) // the installation may have moved
		}
	}
	return s.setResourcePack(q, set, in.Restart)
}

func (s *Service) setResourcePack(q *httpapi.Request, set map[string]string, restart bool) (any, error) {
	job, err := s.Settings.SetProperties(q, set, restart)
	if err != nil {
		return nil, err
	}
	view, err := s.viewResourcePack(q.Context(), q.ID())
	return obj{"resource_pack": view, "job": job}, err
}

func (s *Service) removeResourcePack(q *httpapi.Request) (any, error) {
	x, err := getServer(q.Context(), s.Pool, q.ID())
	if err != nil {
		return nil, err
	}
	if _, err := x.packTarget(resourcePack); err != nil {
		return nil, err
	}
	out, err := s.setResourcePack(q, map[string]string{"resource-pack": "", "resource-pack-sha1": "", "require-resource-pack": "false", "resource-pack-prompt": ""}, false)
	if err != nil {
		return nil, err
	}
	return out.(obj)["resource_pack"], nil
}

// preparePack makes a pack available to players, and returns its address and SHA-1.
func (s *Service) preparePack(ctx context.Context, x server, v packVersion) (address, sha string, err error) {
	limit := largestPack(x.target().Version)
	if v.Source == "manual" {
		i, err := s.uploadedPack(ctx, v)
		if err != nil {
			return "", "", err
		}
		if i.Size > limit {
			return "", "", errTooLarge(limit)
		}
		return s.packAddress(v.VersionID), v.VersionID, s.rememberPack(ctx, v.VersionID, true, v.VersionID, i)
	}
	i, get, err := s.publishedPack(ctx, x, resourcePack, v)
	if err != nil {
		return "", "", err
	}
	r := get.release
	if r.Size > limit {
		return "", "", errTooLarge(limit)
	}
	if v.Source == "modrinth" && sha1Text.MatchString(r.SHA1) && r.Size > 0 {
		return r.URL, r.SHA1, s.rememberPack(ctx, r.URL, false, r.SHA1, i)
	}
	// CurseForge only sends files to those with a key, so players get it here.
	got, err := s.files.download(ctx, get.source.site(), get.key, r, limit)
	if err != nil {
		return "", "", err
	}
	defer got.drop()
	if err := checkPack(got.path, resourcePack); err != nil {
		return "", "", err
	}
	if sha, err = fileSHA1(got.path); err != nil {
		return "", "", err
	}
	if err := os.Rename(got.path, s.files.served(sha)); err != nil {
		return "", "", err
	}
	i.Size = got.size
	return s.packAddress(sha), sha, s.rememberPack(ctx, sha, true, sha, i)
}

func fileSHA1(name string) (string, error) {
	f, err := os.Open(name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha1.New()
	_, err = io.Copy(h, f)
	return hex.EncodeToString(h.Sum(nil)), err
}

// uploadedPack moves an upload to the packs that players can get. A pack that
// is there already can be chosen again, also for another server.
func (s *Service) uploadedPack(ctx context.Context, v packVersion) (item, error) {
	i := item{Source: "manual", ProjectID: v.ProjectID, VersionID: v.VersionID, FileName: v.ProjectID}
	if !packFileName.MatchString(v.ProjectID) || !sha1Text.MatchString(v.VersionID) {
		return i, httpapi.NotFound("uploaded file")
	}
	err := os.Rename(s.files.packUpload(v.VersionID), s.files.served(v.VersionID))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return i, err
	}
	info, err := os.Stat(s.files.served(v.VersionID))
	if errors.Is(err, fs.ErrNotExist) {
		return i, httpapi.Fail(404, "not_found", "Upload the file first. Uploads are kept for 24 hours")
	}
	if err == nil {
		i.Size = info.Size()
	}
	return i, err
}

func (s *Service) rememberPack(ctx context.Context, place string, hosted bool, sha string, i item) error {
	_, err := s.Pool.Exec(ctx, `INSERT INTO resource_packs (place, hosted, sha1, file_name, source, project_id, version_id, project_name, version_name, project_url, size_bytes)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
		ON CONFLICT (place) DO UPDATE SET file_name = excluded.file_name, source = excluded.source, project_id = excluded.project_id, version_id = excluded.version_id,
			project_name = excluded.project_name, version_name = excluded.version_name, project_url = excluded.project_url, last_used_at = now()`,
		place, hosted, sha, i.FileName, i.Source, i.ProjectID, i.VersionID, i.ProjectName, i.VersionName, i.URL, i.Size)
	return err
}

var packFileName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,120}\.zip$`)

func (s *Service) uploadResourcePack(q *httpapi.Request) (any, error) {
	h := sha1.New()
	r, err := s.files.uploaded(q.Body, h, maxGamePack)
	if err != nil {
		return nil, err
	}
	defer r.drop()
	if err := checkPack(r.path, resourcePack); err != nil {
		return nil, err
	}
	if err := os.Rename(r.path, s.files.packUpload(r.hash)); err != nil {
		return nil, err
	}
	return obj{"project_id": *q.Query("file_name"), "version_id": r.hash, "size_bytes": r.size}, nil
}

// downloadResourcePack answers the games of players, which have no account.
func (s *Service) downloadResourcePack(q *httpapi.Request) error {
	sha, _ := strings.CutSuffix(q.PathValue("file"), ".zip") // matches the pattern in the contract
	f, err := os.Open(s.files.served(sha))
	if errors.Is(err, fs.ErrNotExist) {
		return httpapi.NotFound("resource pack")
	}
	if err != nil {
		return err
	}
	defer f.Close()
	h := q.W.Header()
	h.Set("Content-Type", "application/zip")
	h.Set("Content-Disposition", "attachment")
	h.Set("Cache-Control", "public, max-age=604800, immutable") // the name is the hash of the content
	http.ServeContent(q.W, q.Request, "", time.Time{}, f)
	return nil
}

// cleanResourcePacks deletes the packs that no server has offered since a time.
func (s *Service) cleanResourcePacks(ctx context.Context, before time.Time) error {
	var gone []string
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT DISTINCT r.settings -> 'properties' ->> 'resource-pack' FROM settings_revisions r JOIN instances i ON i.id = r.instance_id
			WHERE i.removed_at IS NULL AND r.state IN ('active', 'pending', 'failed') AND r.settings -> 'properties' ->> 'resource-pack' <> ''`)
		if err != nil {
			return err
		}
		used, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		for n := range used {
			used[n], _ = placeOf(used[n])
		}
		if _, err := tx.Exec(ctx, `UPDATE resource_packs SET last_used_at = now() WHERE place = ANY($1)`, used); err != nil {
			return err
		}
		if rows, err = tx.Query(ctx, `DELETE FROM resource_packs WHERE last_used_at < $1 RETURNING place`, before); err != nil {
			return err
		}
		gone, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	if err != nil {
		return err
	}
	for _, place := range gone {
		if sha1Text.MatchString(place) {
			if e := os.Remove(s.files.served(place)); e != nil && !errors.Is(e, fs.ErrNotExist) {
				err = errors.Join(err, e)
			}
		}
	}
	return err
}
