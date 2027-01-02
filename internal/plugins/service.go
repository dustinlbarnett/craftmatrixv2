// Package plugins is module M9: it finds plugins and mods on Hangar, Modrinth
// and CurseForge, installs them and records what is installed. See README.md.
package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"craftmatrix/internal/hosts/agentapi"
	"craftmatrix/internal/identity/audit"
	"craftmatrix/internal/jobs"
	"craftmatrix/internal/lifecycle"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/events"
	"craftmatrix/internal/platform/httpapi"
	"craftmatrix/internal/platform/secrets"
	"craftmatrix/lobby"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type obj = map[string]any

type Config struct {
	Pool   *pgxpool.Pool
	Box    *secrets.Box
	Hub    *events.Hub
	Runner *jobs.Runner
	Agents jobs.Agents
	// Dir holds uploads and forwarding mods for a day, and pictures for 30. It is created if needed.
	Dir string
	// UserAgent tells the sources who is asking. Modrinth blocks clients
	// that do not say.
	UserAgent string
	// PlayerURL is where the games of players reach the API to download a
	// resource pack that was uploaded. Games refuse a certificate that is not
	// from a public authority, but plain HTTP is fine: they check the hash.
	PlayerURL string
	// Settings keeps the chosen resource pack of a server. M3 needs this
	// module first, so it is set after New.
	Settings Settings
}

// Settings is implemented by M3.
type Settings interface {
	Properties(ctx context.Context, instanceID string) (lifecycle.Properties, error)
	SetProperties(q *httpapi.Request, set map[string]string, restart bool) (*jobs.View, error)
}

type Service struct {
	Config
	files      *store
	hangar     *hangar
	modrinth   *modrinth
	curseforge *curseforge
	geysermc   *geysermc
	ourOwn     *ourOwn
	// packFiles download the many files of a modpack. Unlike the API, the
	// servers with the files take that many requests.
	packFiles map[string]*web
	links     *http.Client // for addresses that a person gives

	// Servers has to be set before the first request.
	Servers *lifecycle.Service

	receiving sync.Map // ids of server packs that take bytes right now

	modsMu sync.Mutex
	mods   map[target]foundMods
}

// New registers the sync_plugins jobs.
func New(cfg Config) (*Service, error) {
	files, err := openStore(cfg.Dir)
	if err != nil {
		return nil, err
	}
	s := &Service{Config: cfg, files: files, mods: map[target]foundMods{},
		hangar: newHangar(cfg.UserAgent), modrinth: newModrinth(cfg.UserAgent), curseforge: newCurseForge(cfg.UserAgent),
		packFiles: newPackFiles(cfg.UserAgent), links: newLinks(publicOnly)}
	s.geysermc = newGeyserMC(cfg.UserAgent, s.modrinth)
	s.ourOwn = newOurOwn(cfg.UserAgent, s.modrinth)
	cfg.Runner.Register("sync_plugins", jobs.Action{Request: s.request, Done: s.synced})
	return s, nil
}

// Run deletes old files until ctx ends.
func (s *Service) Run(ctx context.Context) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		if err := s.files.clean(time.Now().Add(-keepFiles)); err != nil {
			slog.Error("deleting old plugin files", "error", err)
		}
		if err := s.files.cleanPictures(time.Now().Add(-keepPictures), maxPictures); err != nil {
			slog.Error("deleting old plugin pictures", "error", err)
		}
		if err := s.cleanResourcePacks(ctx, time.Now().Add(-keepUnused)); err != nil && ctx.Err() == nil {
			slog.Error("deleting unused resource packs", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Handlers returns the operations of this module.
func (s *Service) Handlers() map[string]httpapi.Handler {
	return map[string]httpapi.Handler{
		"listPluginSources":    s.listPluginSources,
		"updatePluginSource":   s.updatePluginSource,
		"searchPlugins":        s.searchPlugins,
		"browseProjects":       s.browseProjects,
		"listPluginVersions":   s.listPluginVersions,
		"listInstancePlugins":  s.listInstancePlugins,
		"changePlugins":        s.changePlugins,
		"discardPluginChanges": s.discardPluginChanges,
		"uploadPluginFile":     s.uploadPluginFile,
		"uploadAddonFile":      s.uploadAddonFile,
		"fetchAddonFile":       s.fetchAddonFile,
		"searchModpacks":       s.searchModpacks,
		"listModpackVersions":  s.listModpackVersions,
		"getModpackContents":   s.getModpackContents,
		"createModpackFile":    s.createModpackFile,
		"getModpackFile":       s.getModpackFile,
		"deployModpack":        s.deployModpack,
		"listModpackUpdates":   s.listModpackUpdates,
		"checkModpackUpdate":   s.checkModpackUpdate,
		"updateModpack":        s.updateModpack,
		"searchWorlds":         s.searchWorlds,
		"listWorldVersions":    s.listWorldVersions,
		"searchAddons":         s.searchAddons,
		"listAddonVersions":    s.listAddonVersions,

		"listProjectCategories": s.listProjectCategories,

		"getMap":    s.getMap,
		"updateMap": s.updateMap,

		"getProtection":    s.getProtection,
		"updateProtection": s.updateProtection,

		"listDataPacks":   s.listDataPacks,
		"installDataPack": s.installDataPack,
		"uploadDataPack":  s.uploadDataPack,
		"updateDataPack":  s.updateDataPack,
		"removeDataPack":  s.removeDataPack,

		"getResourcePack":    s.getResourcePack,
		"saveResourcePack":   s.saveResourcePack,
		"removeResourcePack": s.removeResourcePack,
		"uploadResourcePack": s.uploadResourcePack,
	}
}

// Streams returns the operations that do not answer with JSON.
func (s *Service) Streams() map[string]httpapi.Stream {
	return map[string]httpapi.Stream{"getPluginPicture": s.getPluginPicture, "getMapTile": s.getMapTile, "downloadResourcePack": s.downloadResourcePack,
		"getModpackFileOffset": s.modpackFileOffset, "uploadModpackFileChunk": s.modpackFileChunk}
}

// sourceNames is the order in which the console shows them.
var sourceNames = []string{"hangar", "modrinth", "curseforge"}

// updateSources are those that can have a newer version of something installed.
var updateSources = append(slices.Clone(sourceNames), geyserMC, lobby.Source)

func (s *Service) source(name string) source {
	switch name {
	case "hangar":
		return s.hangar
	case "modrinth":
		return s.modrinth
	case "curseforge":
		return s.curseforge
	case geyserMC:
		return s.geysermc
	case lobby.Source:
		return s.ourOwn
	}
	return nil
}

// access is a row of plugin_sources.
type access struct {
	Name    string
	Enabled bool
	Key     []byte // encrypted
}

func (a access) view() obj {
	return obj{"source": a.Name, "enabled": a.Enabled, "needs_key": a.Name == "curseforge", "key_set": a.Key != nil}
}

func (s *Service) access(ctx context.Context, q db.Querier) (map[string]access, error) {
	rows, err := q.Query(ctx, `SELECT source, enabled, api_key_enc FROM plugin_sources`)
	if err != nil {
		return nil, err
	}
	all, err := pgx.CollectRows(rows, pgx.RowToStructByPos[access])
	out := map[string]access{geyserMC: {Name: geyserMC, Enabled: true}, lobby.Source: {Name: lobby.Source, Enabled: true}}
	for _, a := range all {
		out[a.Name] = a
	}
	return out, err
}

func keyPlace(source string) string { return "plugin_sources.api_key_enc/" + source }

// open returns the key of a source that can be used now.
func (s *Service) open(a access) (key string, err error) {
	w := s.source(a.Name).site()
	if !a.Enabled {
		return "", w.unavailable("is turned off")
	}
	if a.Name != "curseforge" {
		return "", nil
	}
	if a.Key == nil {
		return "", httpapi.Conflict("source_key_missing", w.name+" needs an API key")
	}
	plain, err := s.Box.Unseal(keyPlace(a.Name), a.Key)
	return string(plain), err
}

func (s *Service) listPluginSources(q *httpapi.Request) (any, error) {
	all, err := s.access(q.Context(), s.Pool)
	list := []obj{}
	for _, name := range sourceNames {
		list = append(list, all[name].view())
	}
	return httpapi.List[obj]{Items: list}, err
}

func (s *Service) updatePluginSource(q *httpapi.Request) (any, error) {
	var in struct {
		Enabled bool    `json:"enabled"`
		Key     *string `json:"api_key"`
	}
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	ctx, name := q.Context(), q.PathValue("source")
	var sealed []byte
	if in.Key != nil {
		if name != "curseforge" {
			return nil, httpapi.Invalid("This source needs no key")
		}
		key := cleanKey(*in.Key)
		if key == "" || strings.ContainsFunc(key, func(r rune) bool { return r <= ' ' || r > '~' }) {
			return nil, httpapi.Conflict("source_key_rejected", "This is not a CurseForge API key. It has a space, a line break or another character that no key has. Copy it again")
		}
		if err := s.curseforge.checkKey(ctx, key); err != nil {
			return nil, err
		}
		sealed = s.Box.Seal(keyPlace(name), []byte(key))
	}
	var out access
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `UPDATE plugin_sources SET enabled = $2, api_key_enc = coalesce($3, api_key_enc), updated_by = $4, updated_at = now()
			WHERE source = $1 RETURNING source, enabled, api_key_enc`, name, in.Enabled, sealed, q.User.ID).Scan(&out.Name, &out.Enabled, &out.Key)
		if err != nil {
			return err
		}
		return audit.By(q, audit.Succeeded).On("plugin_source", name, s.source(name).site().name).
			With("enabled", in.Enabled).With("key_changed", in.Key != nil).Write(ctx, tx)
	})
	return out.view(), err
}

// server is the instance whose plugins are managed.
type server struct {
	ID, Name, Software string
	Version            *string
	HostID             string
	VolumeID           *string
	State              string
	Online, Busy       bool
}

func (x server) target() target {
	t := target{Software: x.Software}
	if x.Version != nil {
		t.Version = *x.Version
	}
	return t
}

func (x server) available() error {
	if !x.Online {
		return httpapi.Conflict("host_offline", "The host of "+x.Name+" is not reachable")
	}
	if x.Busy {
		return httpapi.Conflict("instance_busy", "Another job is not finished on "+x.Name)
	}
	return nil
}

// getServer reads an instance that is not removed. Like in M3,
// jobs that wait in a batch count as busy, except for group restarts and backups.
func getServer(ctx context.Context, q db.Querier, id string) (server, error) {
	rows, err := q.Query(ctx, `SELECT i.id, i.name, i.software, i.minecraft_version, i.host_id, i.volume_id, i.observed_state,
			h.status = 'online' AND h.removed_at IS NULL,
			EXISTS (SELECT FROM jobs j LEFT JOIN job_batches b ON b.id = j.batch_id WHERE j.instance_id = i.id
				AND (j.state IN ('queued', 'running', 'disconnected') OR j.state = 'waiting' AND b.kind NOT IN ('group_restart', 'group_backup', 'group_start', 'group_stop')))
		FROM instances i JOIN hosts h ON h.id = i.host_id WHERE i.id = $1`, id)
	if err != nil {
		return server{}, err
	}
	x, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[server])
	if db.NotFound(err) {
		return x, httpapi.NotFound("server or proxy")
	}
	if err == nil && x.VolumeID == nil {
		err = httpapi.Conflict("wrong_state", x.Name+" was removed")
	}
	if err == nil && x.Software == "bedrock" {
		err = httpapi.Conflict("wrong_state", x.Name+" is a Bedrock server, which has add-ons instead")
	}
	return x, err
}

func lockServer(ctx context.Context, tx pgx.Tx, id string) (server, error) {
	if _, err := tx.Exec(ctx, `SELECT FROM instances WHERE id = $1 FOR NO KEY UPDATE`, id); err != nil {
		return server{}, err
	}
	return getServer(ctx, tx, id)
}

// write runs f in a transaction, and again if PostgreSQL stopped it to end a
// deadlock with the end of a job.
func (s *Service) write(ctx context.Context, f func(tx pgx.Tx) error) error {
	for try := 1; ; try++ {
		err := pgx.BeginFunc(ctx, s.Pool, f)
		var pg *pgconn.PgError
		if try < 4 && errors.As(err, &pg) && pg.Code == "40P01" {
			continue
		}
		return err
	}
}

// otherFiles returns the files on the host that the platform did not install.
func (s *Service) otherFiles(ctx context.Context, x server) ([]string, error) {
	c, err := s.Agents.Client(ctx, x.HostID)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, apiTimeout)
	defer cancel()
	var in struct {
		Items []struct {
			Name    string `json:"file_name"`
			Managed bool   `json:"managed"`
		} `json:"items"`
	}
	if err := c.Call(ctx, "GET", "/instances/"+x.ID+"/plugin-files", nil, &in); err != nil {
		return nil, err
	}
	out := []string{}
	for _, f := range in.Items {
		if !f.Managed {
			out = append(out, f.Name)
		}
	}
	slices.Sort(out)
	return out, nil
}

// hostError turns a failed call to a host into an answer for people.
func hostError(err error) error {
	var refused *agentapi.Error
	var known *httpapi.Error
	switch {
	case errors.As(err, &known), errors.Is(err, context.Canceled):
		return err
	case errors.As(err, &refused) && refused.Status == 404 && refused.Message == "The agent has no such function":
		return httpapi.Conflict("agent_outdated", "The agent on this host is too old for this. Update it on the host's page")
	case errors.As(err, &refused) && refused.Code == "not_enough_disk":
		return httpapi.Conflict("insufficient_capacity", refused.Message)
	case errors.As(err, &refused):
		return httpapi.Conflict("agent_unreachable", "The host did not take the file: "+refused.Message)
	}
	slog.Warn("sending a plugin file", "error", err)
	return httpapi.Conflict("host_offline", "The host is not reachable")
}

func decode[T any](raw json.RawMessage) (T, error) {
	var v T
	err := json.Unmarshal(raw, &v)
	return v, err
}
