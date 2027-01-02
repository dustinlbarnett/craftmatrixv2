// Package lifecycle is module M3: it decides what servers and proxies should
// look like, and starts the jobs that make it so. See README.md.
package lifecycle

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"craftmatrix/internal/hosts/agentapi"
	"craftmatrix/internal/jobs"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/events"
	"craftmatrix/internal/platform/httpapi"
	"craftmatrix/internal/platform/secrets"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ForwardingMods manages the mod that a modded server needs behind a
// proxy. M9 implements it. Paper needs none, so it never comes up there.
type ForwardingMods interface {
	// Available reports whether there is a mod for this server.
	Available(ctx context.Context, q db.Querier, software, minecraftVersion string) (bool, error)
	// AddNew runs for every new server that runs mods. Behind a proxy it
	// records the mod for the volume. Otherwise it turns off a mod that a
	// reused volume still has from its time behind a proxy.
	AddNew(ctx context.Context, tx pgx.Tx, volumeID, software, minecraftVersion string, behindProxy bool) error
	// NewFiles sends the files recorded by AddNew to the host, before the
	// deploy or import that installs them. It also returns those of
	// PluginLists.PrepareNewProxy. The list can be empty.
	NewFiles(ctx context.Context, q db.Querier, hostID, volumeID string) ([]PluginFile, error)
	// Join locks the mod of a server that joins a proxy. It returns the
	// sync_plugins job that stages it, or nil if the mod is already installed.
	Join(ctx context.Context, tx pgx.Tx, instanceID string) (*jobs.NewJob, error)
	// Leave unlocks the mod again. It returns the sync_plugins job that turns
	// it off, or nil if there is nothing to send. Without that, the server
	// would turn away everybody who does not come through the proxy.
	Leave(ctx context.Context, tx pgx.Tx, instanceID string) (*jobs.NewJob, error)
}

// Modpacks downloads what a server that is made from a modpack needs. M9
// implements it.
type Modpacks interface {
	// Prepare sends everything to the host before the deploy job. It does
	// nothing for other servers.
	Prepare(ctx context.Context, j jobs.Job, note func(message string)) error
	// Files is the hash of the pack's own files, or empty without a modpack.
	Files(ctx context.Context, q db.Querier, volumeID string) (string, error)
	// PrepareUpdate sends everything of another version to the host, and adds
	// the mods to the sync_plugins job of the same batch. data is that of the
	// ModpackUpdate. It returns the hash of the pack's own files, and that of
	// those of the old version if the host needs them to compare.
	PrepareUpdate(ctx context.Context, j jobs.Job, data json.RawMessage, note func(message string)) (files, old string, err error)
	// Updated stores the new version, once the server runs with it.
	Updated(ctx context.Context, tx pgx.Tx, instanceID string, data json.RawMessage, files string) error
}

// AddonFiles downloads add-ons, and keeps those for new
// servers. M9 implements it.
type AddonFiles interface {
	// FetchAddon downloads and checks a file, which the caller deletes.
	FetchAddon(ctx context.Context, from AddonDownload) (path, fileName string, err error)
	// CheckAddons refuses files that are no longer there.
	CheckAddons(files []AddonFile) error
	// SendAddons sends such files to a host, before the deploy that uses them.
	SendAddons(ctx context.Context, hostID string, files []AddonFile) error
}

// AddonDownload is the schema of the same name: a file on CurseForge, or a link.
type AddonDownload struct {
	ProjectID string `json:"project_id"`
	VersionID string `json:"version_id"`
	URL       string `json:"url"`
}

// AddonFile has the schema of the same name in the agent API.
type AddonFile struct {
	FileName string `json:"file_name"`
	SHA256   string `json:"sha256"`
}

// PluginFile has the schema of the same name in the agent API.
type PluginFile struct {
	FileName string `json:"file_name"`
	SHA256   string `json:"sha256"`
	Enabled  bool   `json:"enabled"`
	Folder   string `json:"folder,omitempty"` // for an extension of Geyser
}

type Config struct {
	Pool   *pgxpool.Pool
	Box    *secrets.Box
	Hub    *events.Hub
	Runner *jobs.Runner
	Agents jobs.Agents

	// Mods may be nil. Modded servers then cannot join a proxy.
	Mods ForwardingMods
	// Modpacks may be nil. Servers then cannot be made from one.
	Modpacks Modpacks
	// Addons may be nil. Add-ons then have to be uploaded to a server.
	Addons AddonFiles
	// Plugins may be nil. Backups then know nothing about plugins.
	Plugins PluginLists
	// Versions may be nil. The version of a server then cannot be changed.
	Versions Versions
	// AgentOutdated may be nil. It says if an agent is older than this program.
	AgentOutdated func(agentVersion *string) bool
	// ImportDone may be nil. It runs with the outcome of every job that takes
	// an uploaded archive.
	ImportDone func(ctx context.Context, tx pgx.Tx, uploadID string, succeeded bool) error
	// Started may be nil. It runs after every job that can have started an
	// instance, so that M9 learns which plugins are in use. For deploy and
	// import it runs with every outcome. The instance may be removed by then,
	// but the job still names the volume.
	Started func(ctx context.Context, tx pgx.Tx, j jobs.Job, o jobs.Outcome) error

	// Timing. Zero uses the default.
	CheckEvery time.Duration // schedules, due volumes and due backups, 10 seconds
	SendAgain  time.Duration // after a transfer between two hosts broke off, 5 seconds
	UndoFor    time.Duration // before deleted data is really deleted, 7 days
}

type Service struct {
	Config
	wake      chan struct{} // runCopies has something to do
	wakeSync  chan struct{} // and so has runPlayers
	wakeLobby chan struct{} // and so has runLobbies
}

// New registers the module's job types and events.
func New(cfg Config) *Service {
	if cfg.CheckEvery == 0 {
		cfg.CheckEvery = 10 * time.Second
	}
	if cfg.UndoFor == 0 {
		cfg.UndoFor = 7 * 24 * time.Hour
	}
	if cfg.SendAgain == 0 {
		cfg.SendAgain = 5 * time.Second
	}
	s := &Service{Config: cfg, wake: make(chan struct{}, 1), wakeSync: make(chan struct{}, 1), wakeLobby: make(chan struct{}, 1)}
	s.registerJobs()
	s.Hub.Register("instance", "viewer", func(ctx context.Context, id string) (any, error) {
		v, err := s.instanceView(ctx, s.Pool, id)
		var gone *httpapi.Error
		if errors.As(err, &gone) {
			return nil, nil
		}
		return instanceEvent(v), err
	})
	return s
}

// Handlers returns the operations of this module.
func (s *Service) Handlers() map[string]httpapi.Handler {
	return map[string]httpapi.Handler{
		"listImages":      s.listImages,
		"approveImage":    s.approveImage,
		"deleteImage":     s.deleteImage,
		"listTemplates":   s.listTemplates,
		"createTemplate":  s.createTemplate,
		"replaceTemplate": s.replaceTemplate,
		"archiveTemplate": s.archiveTemplate,
		"checkPlacement":  s.checkPlacement,

		"listInstances":       s.listInstances,
		"getInstance":         func(q *httpapi.Request) (any, error) { return s.instanceView(q.Context(), s.Pool, q.ID()) },
		"deployInstance":      s.deployInstance,
		"removeInstance":      s.removeInstance,
		"startInstance":       s.startInstance,
		"stopInstance":        s.stopInstance,
		"restartInstance":     s.restartInstance,
		"killInstance":        s.killInstance,
		"moveInstance":        s.moveInstance,
		"copyInstance":        s.copyInstance,
		"setInstanceExposure": s.setInstanceExposure,
		"sendCommand":         s.sendCommandRequest,

		"checkInstanceVersion":  s.checkInstanceVersion,
		"changeInstanceVersion": s.changeInstanceVersion,

		"getInstanceSettings":     s.getInstanceSettings,
		"saveInstanceSettings":    s.saveInstanceSettings,
		"discardInstanceSettings": s.discardInstanceSettings,
		"listSettingsRevisions":   s.listSettingsRevisions,
		"listPlayers":             s.listPlayers,
		"changePlayers":           s.changePlayers,
		"listOnlinePlayers":       s.listOnlinePlayers,
		"kickPlayer":              s.kickPlayer,
		"listSharedPlayers":       s.listSharedPlayers,
		"changeSharedPlayers":     s.changeSharedPlayers,
		"listConfigFiles":         s.listConfigFiles,
		"readConfigFile":          s.readConfigFile,
		"saveConfigFile":          s.saveConfigFile,
		"discardConfigFile":       s.discardConfigFile,
		"listFiles":               s.listFiles,
		"changeFiles":             s.changeFiles,
		"unzipFile":               s.unzipFile,

		"listAddons":     s.listAddons,
		"uploadAddon":    s.uploadAddon,
		"installAddon":   s.installAddon,
		"updateAddon":    s.updateAddon,
		"removeAddon":    s.removeAddon,
		"turnOnBetaApis": s.turnOnBetaAPIs,

		"listVolumes":   s.listVolumes,
		"deleteVolume":  s.deleteVolume,
		"restoreVolume": s.restoreVolume,

		"listBackups":        s.listBackups,
		"createBackup":       s.createBackup,
		"deleteBackup":       s.deleteBackup,
		"restoreBackup":      s.restoreBackup,
		"listBackupFiles":    s.listBackupFiles,
		"listBackupPlayers":  s.listBackupPlayers,
		"restoreBackupFiles": s.restoreBackupFiles,
		"copyBackup":         s.copyBackup,

		"listBackupStorage":    s.listBackupStorage,
		"createBackupStorage":  s.createBackupStorage,
		"replaceBackupStorage": s.replaceBackupStorage,
		"deleteBackupStorage":  s.deleteBackupStorage,

		"getProxyConfig":      func(q *httpapi.Request) (any, error) { return s.proxyView(q.Context(), s.Pool, q.ID()) },
		"previewProxyServers": s.previewProxyServers,
		"assignProxyServers":  s.assignProxyServers,
		"setProxyAddressHost": s.setProxyAddressHost,
		"setProxyBedrock":     s.setProxyBedrock,
		"getLobby":            s.getLobby,
		"updateLobby":         s.updateLobby,

		"listGroups":       s.listGroups,
		"createGroup":      s.createGroup,
		"replaceGroup":     s.replaceGroup,
		"deleteGroup":      s.deleteGroup,
		"restartGroup":     s.restartGroup,
		"listSchedules":    s.listSchedules,
		"createSchedule":   s.createSchedule,
		"replaceSchedule":  s.replaceSchedule,
		"deleteSchedule":   s.deleteSchedule,
		"listScheduleRuns": s.listScheduleRuns,
	}
}

// Scopes returns how to find the servers of backups and schedules. A schedule
// of a group belongs to nobody who has single servers.
func (s *Service) Scopes() map[string]httpapi.Scope {
	ask := func(sql string) httpapi.Scope {
		return func(ctx context.Context, id string, servers []string) (ok bool, err error) {
			err = s.Pool.QueryRow(ctx, sql, id, servers).Scan(&ok)
			return ok, err
		}
	}
	return map[string]httpapi.Scope{
		"backup":   ask(`SELECT EXISTS (SELECT FROM backups WHERE id = $1 AND instance_id = ANY($2::uuid[]))`),
		"schedule": ask(`SELECT EXISTS (SELECT FROM schedules WHERE id = $1 AND instance_id = ANY($2::uuid[]))`),
	}
}

// instanceEvent is an instance in the event stream.
type instanceEvent obj

func (e instanceEvent) ForServers(may func(string) bool) any {
	if id, _ := e["id"].(string); !may(id) {
		return nil
	}
	return e
}

// Streams returns the operations that do not answer with JSON.
func (s *Service) Streams() map[string]httpapi.Stream {
	return map[string]httpapi.Stream{"downloadFile": s.downloadFile, "uploadFile": s.uploadFile, "downloadBackup": s.downloadBackup}
}

// Run starts what is scheduled, deletes volumes and backups that are due,
// copies backups to their storage, and keeps the player lists of servers and
// the portals of lobbies up to date, until ctx ends.
func (s *Service) Run(ctx context.Context) {
	if err := s.addFirstTemplates(ctx); err != nil && ctx.Err() == nil {
		slog.Error("adding the first templates", "error", err)
	}
	var others sync.WaitGroup
	others.Go(func() { s.runCopies(ctx) })
	others.Go(func() { s.runPlayers(ctx) })
	others.Go(func() { s.runLobbies(ctx) })
	defer others.Wait()
	t := time.NewTicker(s.CheckEvery)
	defer t.Stop()
	for {
		if err := s.runSchedules(ctx, time.Now()); err != nil && ctx.Err() == nil {
			slog.Error("running schedules", "error", err)
		}
		if err := s.removeLeftovers(ctx); err != nil && ctx.Err() == nil {
			slog.Error("removing what moved servers left", "error", err)
		}
		if err := s.deleteDueVolumes(ctx); err != nil && ctx.Err() == nil {
			slog.Error("deleting volumes", "error", err)
		}
		if err := s.deleteDueBackups(ctx); err != nil && ctx.Err() == nil {
			slog.Error("deleting backups", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// write runs f in a transaction. The end of a job locks rows in another order
// than a request, so PostgreSQL may stop one of them to end a deadlock. That
// one simply runs again.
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

// changed announces instances after a commit.
func (s *Service) changed(ids ...string) {
	for _, id := range ids {
		s.Hub.Changed("instance", id)
	}
}

func (s *Service) client(ctx context.Context, hostID string) (*agentapi.Client, error) {
	var online bool
	err := s.Pool.QueryRow(ctx, `SELECT status = 'online' FROM hosts WHERE id = $1`, hostID).Scan(&online)
	if err != nil {
		return nil, err
	}
	if !online {
		return nil, errOffline
	}
	return s.Agents.Client(ctx, hostID)
}

var errOffline = httpapi.Conflict("host_offline", "The host is not reachable")

func decode[T any](raw json.RawMessage) (T, error) {
	var v T
	err := json.Unmarshal(raw, &v)
	return v, err
}

func collect[T any](ctx context.Context, q db.Querier, sql string, args ...any) ([]T, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[T])
}

func one[T any](ctx context.Context, q db.Querier, what, sql string, args ...any) (T, error) {
	list, err := collect[T](ctx, q, sql, args...)
	if err == nil && len(list) == 0 {
		err = httpapi.NotFound(what)
	}
	if err != nil {
		var none T
		return none, err
	}
	return list[0], nil
}

func column[T any](ctx context.Context, q db.Querier, sql string, args ...any) ([]T, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[T])
}

func items[T any](list []T, err error) (any, error) {
	if list == nil {
		list = []T{}
	}
	return httpapi.List[T]{Items: list}, err
}
