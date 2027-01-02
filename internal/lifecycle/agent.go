package lifecycle

import (
	"context"
	"net/netip"
	"strings"

	"craftmatrix/internal/jobs"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
)

// params is what M3 stores with its jobs. It never holds a secret. Each type
// of job uses some of the fields.
type params struct {
	WarningSeconds int     `json:"warning_seconds"`
	Message        *string `json:"message,omitempty"`

	// configure_instance
	Start      bool    `json:"start,omitempty"`       // also starts a stopped instance
	UseWaiting bool    `json:"use_waiting,omitempty"` // applies the waiting settings. start and restart always do
	Previous   *access `json:"previous,omitempty"`    // put back if the job fails

	// configure_proxy leaves this server out, and Done then drops its entry.
	Without string `json:"without,omitempty"`

	// deploy and import
	CreateVolume bool     `json:"create_volume,omitempty"`
	Whitelist    []string `json:"initial_whitelist,omitempty"`
	Operators    []string `json:"initial_operators,omitempty"`
	UploadID     string   `json:"upload_id,omitempty"`
	// For a Bedrock server
	Addons   []AddonFile `json:"addons,omitempty"`
	BetaAPIs bool        `json:"beta_apis,omitempty"`
	World    *string     `json:"world,omitempty"`
	Join     *join       `json:"join,omitempty"`

	// manage_players. Shared is set if it is for the lists of all servers.
	Changes []playerChange `json:"changes,omitempty"`
	Shared  bool           `json:"shared,omitempty"`

	// backup, restore_backup and upload_backup. Also deploy, for a server that
	// gets its files from a backup: a copy, or with Move one that moves here.
	BackupID string  `json:"backup_id,omitempty"`
	Move     *moveTo `json:"move,omitempty"`
	// remove takes away the container of this instance, which runs elsewhere now.
	Leftover string `json:"leftover,omitempty"`

	// restore_files: what to take from the backup, and how much that is.
	Files     []take `json:"files,omitempty"`
	FileBytes int64  `json:"files_bytes,omitempty"`
	Player    string `json:"player,omitempty"`
	Restart   bool   `json:"restart,omitempty"`

	// A change_version batch
	Version      string `json:"version,omitempty"` // configure_instance
	Image        string `json:"image,omitempty"`
	WorldVersion string `json:"world_version,omitempty"` // of the restored files, or of a new world
	AfterRestore bool   `json:"after_restore,omitempty"` // a start that undoes the batch
	// For a new version of the modpack. The first job of the batch has GetPack,
	// and configure_instance the rest.
	GetPack bool        `json:"get_pack,omitempty"`
	Pack    *packChange `json:"pack,omitempty"`

	// These are set when the request is built, so that Done knows what was
	// sent even if somebody saved a newer change since.
	Revision      int `json:"revision,omitempty"`       // of the waiting settings
	ProxyRevision int `json:"proxy_revision,omitempty"` // of the proxy's server list
}

// join adds a new server to a proxy once it runs. It either gets a new entry,
// or takes the place of the outside entry BackendID.
type join struct {
	ProxyID   string `json:"proxy_id"`
	Alias     string `json:"alias,omitempty"`
	Landing   bool   `json:"landing,omitempty"`
	BackendID string `json:"backend_id,omitempty"`
}

func (s *Service) registerJobs() {
	for name, request := range map[string]func(context.Context, db.Querier, jobs.Job, params) (any, error){
		"deploy":             s.requestCreate,
		"import":             s.requestCreate,
		"start":              s.requestStart,
		"restart":            s.requestStart,
		"configure_instance": s.requestStart,
		"stop":               requestSimple,
		"kill":               requestSimple,
		"remove":             requestSimple,
		"configure_proxy":    s.requestProxy,
		"manage_players":     requestPlayers,
		"delete_volume":      requestDeleteVolume,
		"backup":             requestBackup,
		"restore_backup":     s.requestRestore,
		"restore_files":      s.requestFiles,
		"upload_backup":      s.requestUpload,
		"replace_world":      requestWorld,
	} {
		var prepare func(context.Context, jobs.Job, func(string)) error
		switch name {
		case "deploy":
			prepare = s.prepareDeploy
		case "restore_backup", "restore_files":
			prepare = s.prepareRestore
		case "stop", "backup":
			prepare = s.preparePack
		}
		s.Runner.Register(name, jobs.Action{
			Prepare: prepare,
			Request: func(ctx context.Context, q db.Querier, j jobs.Job) (any, error) {
				p, err := decode[params](j.Params)
				if err != nil {
					return nil, err
				}
				return request(ctx, q, j, p)
			},
			Done: s.done,
		})
	}
	s.Runner.RegisterRollback(s.rollback)
}

func requestSimple(_ context.Context, _ db.Querier, j jobs.Job, p params) (any, error) {
	body := obj{"action": j.Type, "instance_id": j.InstanceID}
	if p.Leftover != "" {
		body["instance_id"] = p.Leftover
	}
	if j.Type != "kill" {
		body["warning_seconds"] = p.WarningSeconds
		if p.Message != nil {
			body["message"] = p.Message
		}
	}
	return body, nil
}

func requestPlayers(_ context.Context, _ db.Querier, j jobs.Job, p params) (any, error) {
	return obj{"action": j.Type, "instance_id": j.InstanceID, "changes": p.Changes}, nil
}

func requestDeleteVolume(ctx context.Context, q db.Querier, j jobs.Job, _ params) (any, error) {
	var name string
	err := q.QueryRow(ctx, `SELECT engine_name FROM volumes WHERE id = $1`, j.VolumeID).Scan(&name)
	return obj{"action": j.Type, "volume_name": name}, err
}

// requestStart sends changes that wait for a restart along with it. The agent
// has other actions for that, but the job keeps its own type.
//
// One job is one action. If a proxy has both waiting settings and a waiting
// server list, the settings go first and the list waits for the next restart.
func (s *Service) requestStart(ctx context.Context, q db.Querier, j jobs.Job, p params) (any, error) {
	if p.AfterRestore {
		// Older software must not open a world that is still upgraded.
		if failed, err := restoreFailed(ctx, q, j.BatchID); err != nil {
			return nil, err
		} else if failed {
			return nil, httpapi.Conflict("wrong_state", "The backup could not be put back, so the server stays stopped. Restore it on the Backups tab")
		}
	}
	if p.Revision == 0 && p.ProxyRevision == 0 && !p.AfterRestore && (p.UseWaiting || j.Type != "configure_instance") {
		// Each number is stored before it is used.
		err := q.QueryRow(ctx, `UPDATE jobs SET params = params || jsonb_strip_nulls(jsonb_build_object('revision',
				(SELECT number FROM settings_revisions WHERE instance_id = $2 AND state = 'pending'), 'proxy_revision',
				CASE WHEN type = 'restart' AND NOT EXISTS (SELECT FROM settings_revisions WHERE instance_id = $2 AND state = 'pending')
				THEN (SELECT revision FROM proxy_configs WHERE proxy_id = $2 AND applied_revision < revision) END))
			WHERE id = $1 RETURNING coalesce((params ->> 'revision')::integer, 0), coalesce((params ->> 'proxy_revision')::integer, 0)`,
			j.ID, j.InstanceID).Scan(&p.Revision, &p.ProxyRevision)
		if err != nil {
			return nil, err
		}
	}
	switch {
	case p.Revision > 0 || j.Type == "configure_instance":
		spec, err := s.spec(ctx, q, *j.InstanceID, p.Revision, nil)
		if p.Version != "" && err == nil {
			spec.Version, spec.Image = &p.Version, p.Image
		}
		body := obj{"action": "configure_instance", "instance_id": j.InstanceID, "spec": spec,
			"start": p.Start || j.Type != "configure_instance", "warning_seconds": p.WarningSeconds}
		if p.Pack != nil && err == nil {
			err = p.Pack.request(spec, body)
		}
		return body, err
	case p.ProxyRevision > 0:
		return s.proxyRequest(ctx, q, *j.InstanceID, p.ProxyRevision, "")
	case j.Type == "start":
		return obj{"action": "start", "instance_id": j.InstanceID}, nil
	}
	return requestSimple(ctx, q, j, p)
}

func (s *Service) requestProxy(ctx context.Context, q db.Querier, j jobs.Job, p params) (any, error) {
	if p.ProxyRevision == 0 {
		err := q.QueryRow(ctx, `UPDATE jobs SET params = params || jsonb_build_object('proxy_revision',
			(SELECT revision + CASE WHEN $3 THEN 1 ELSE 0 END FROM proxy_configs WHERE proxy_id = $2)) WHERE id = $1 RETURNING (params ->> 'proxy_revision')::integer`,
			j.ID, j.InstanceID, p.Without != "").Scan(&p.ProxyRevision)
		if err != nil {
			return nil, err
		}
	}
	return s.proxyRequest(ctx, q, *j.InstanceID, p.ProxyRevision, p.Without)
}

// prepareDeploy sends the files that a new server starts with to its host.
func (s *Service) prepareDeploy(ctx context.Context, j jobs.Job, note func(string)) error {
	p, err := decode[params](j.Params)
	if err != nil {
		return err
	}
	if p.BackupID != "" {
		return s.bringBackup(ctx, p.BackupID, j.HostID, note)
	}
	if len(p.Addons) > 0 {
		return s.Addons.SendAddons(ctx, j.HostID, p.Addons)
	}
	if s.Modpacks == nil {
		return nil
	}
	return s.Modpacks.Prepare(ctx, j, note)
}

func (s *Service) requestCreate(ctx context.Context, q db.Querier, j jobs.Job, p params) (any, error) {
	var proxy *string
	if p.Join != nil {
		proxy = &p.Join.ProxyID
	}
	spec, err := s.specAt(ctx, q, *j.InstanceID, 0, proxy, p.Move)
	if err != nil {
		return nil, err
	}
	body := obj{"action": j.Type, "instance_id": j.InstanceID, "spec": spec, "eula_accepted": true}
	if p.BackupID != "" {
		return s.fromBackup(ctx, q, body, *j.VolumeID, p)
	}
	if p.Join != nil && needsMod(spec.Software) && s.Mods == nil {
		return nil, errNoMod(spec.Software)
	}
	if (needsMod(spec.Software) || spec.Kind == "proxy") && s.Mods != nil {
		files, err := s.Mods.NewFiles(ctx, q, j.HostID, *j.VolumeID)
		if err != nil {
			return nil, err
		}
		if len(files) > 0 {
			body["plugins"] = files
		}
	}
	if j.Type == "import" {
		body["upload_id"], body["world"] = p.UploadID, p.World
		return body, nil
	}
	body["volume"] = obj{"create": p.CreateVolume}
	if s.Modpacks != nil {
		files, err := s.Modpacks.Files(ctx, q, *j.VolumeID)
		if err != nil {
			return nil, err
		}
		if files != "" && p.CreateVolume {
			body["pack_files"] = files
		}
	}
	if len(p.Addons) > 0 {
		body["addons"], body["beta_apis"] = p.Addons, p.BetaAPIs
	}
	if len(p.Whitelist) > 0 {
		body["initial_whitelist"] = p.Whitelist
	}
	if len(p.Operators) > 0 {
		body["initial_operators"] = p.Operators
	}
	return body, nil
}

func errNoMod(software string) error {
	return httpapi.Conflict("missing_dependency", "A "+software+" server needs a forwarding mod behind a proxy, and none is available for its version")
}

// instanceSpec is the InstanceSpec schema of the agent.
type instanceSpec struct {
	Name             string      `json:"name"`
	Kind             string      `json:"kind"`
	Software         string      `json:"software"`
	Version          *string     `json:"minecraft_version"`
	Image            string      `json:"image"`
	MemoryMB         int         `json:"memory_mb"`
	CPULimit         *float64    `json:"cpu_limit"`
	StopTimeout      int         `json:"stop_timeout_seconds"`
	Settings         Settings    `json:"settings"`
	VolumeName       string      `json:"volume_name"`
	Network          networkSpec `json:"network"`
	ForwardingSecret *string     `json:"forwarding_secret"`
	LoaderVersion    *string     `json:"loader_version,omitempty"` // older agents do not know it
}

type networkSpec struct {
	Bind         string  `json:"bind"`
	HostPort     *int    `json:"host_port"`
	ProxyNetwork *string `json:"proxy_network"`
	// Older agents do not know it.
	Bedrock *bedrockNetwork `json:"bedrock,omitempty"`
}

// proxyNetwork is the container network that a proxy shares with its servers
// on the same host.
func proxyNetwork(proxyID string) string { return "cm-net-" + proxyID }

// spec builds the complete wanted state of an instance from the database.
// revision 0 means the settings in use. proxyID is only given for a server
// that is not yet listed behind that proxy.
func (s *Service) spec(ctx context.Context, q db.Querier, id string, revision int, proxyID *string) (*instanceSpec, error) {
	return s.specAt(ctx, q, id, revision, proxyID, nil)
}

// specAt is spec for a server that is about to run on another host, if to is set.
func (s *Service) specAt(ctx context.Context, q db.Querier, id string, revision int, proxyID *string, to *moveTo) (*instanceSpec, error) {
	var x instanceSpec
	var hostID string
	var proxy, proxyHost *string
	err := q.QueryRow(ctx, `SELECT i.name, i.kind, i.software, i.minecraft_version, i.image_reference, r.memory_mb, r.cpu_limit::float8, r.stop_timeout_seconds,
			r.settings, v.engine_name, p.bind, p.host_port, i.host_id, x.id, x.host_id, (SELECT nullif(loader_version, '') FROM volume_modpacks WHERE volume_id = v.id)
		FROM instances i
		JOIN volumes v ON v.id = i.volume_id
		JOIN instance_ports p ON p.instance_id = i.id AND p.purpose = 'game' AND p.protocol = 'tcp'
		JOIN settings_revisions r ON r.instance_id = i.id AND CASE WHEN $2 = 0 THEN r.state = 'active' ELSE r.number = $2 END
		LEFT JOIN instances x ON x.id = CASE WHEN i.kind = 'proxy' THEN i.id ELSE coalesce($3::uuid, (SELECT proxy_id FROM proxy_backends WHERE server_id = i.id)) END
		WHERE i.id = $1`, id, revision, proxyID).
		Scan(&x.Name, &x.Kind, &x.Software, &x.Version, &x.Image, &x.MemoryMB, &x.CPULimit, &x.StopTimeout, &x.Settings, &x.VolumeName,
			&x.Network.Bind, &x.Network.HostPort, &hostID, &proxy, &proxyHost, &x.LoaderVersion)
	if err != nil {
		return nil, err
	}
	if to != nil {
		hostID, x.VolumeName, x.Network.Bind, x.Network.HostPort = to.HostID, to.Volume, to.Bind, to.HostPort
	}
	if !x.Settings.lanVisible() {
		x.Settings.LANVisible = nil // older agents do not know it
	}
	if x.Software == "bedrock" && x.Settings.PlayerAddress == nil {
		x.Settings.PlayerAddress, err = playerAddress(ctx, q, hostID)
		return &x, err
	}
	if proxy == nil {
		return &x, nil
	}
	if x.Kind == "proxy" {
		if x.Network.Bedrock, err = bedrockFor(ctx, q, id); err != nil {
			return nil, err
		}
	}
	if *proxyHost == hostID {
		x.Network.ProxyNetwork = new(proxyNetwork(*proxy))
	}
	secret, err := s.secret(ctx, q, *proxy)
	x.ForwardingSecret = &secret
	return &x, err
}

func secretPlace(proxyID string) string { return "proxy_configs.forwarding_secret_enc/" + proxyID }

func (s *Service) secret(ctx context.Context, q db.Querier, proxyID string) (string, error) {
	var sealed []byte
	if err := q.QueryRow(ctx, `SELECT forwarding_secret_enc FROM proxy_configs WHERE proxy_id = $1`, proxyID).Scan(&sealed); err != nil {
		return "", err
	}
	plain, err := s.Box.Unseal(secretPlace(proxyID), sealed)
	return string(plain), err
}

// serverPort is where every Java server listens inside its container, and
// bedrockPort where Bedrock servers do.
const (
	serverPort  = 25565
	bedrockPort = 19132
)

// proxyRequest is the complete server list of a proxy.
func (s *Service) proxyRequest(ctx context.Context, q db.Querier, id string, revision int, without string) (any, error) {
	secret, err := s.secret(ctx, q, id)
	if err != nil {
		return nil, err
	}
	var forced []forcedHost
	if err := q.QueryRow(ctx, `SELECT forced_hosts FROM proxy_configs WHERE proxy_id = $1`, id).Scan(&forced); err != nil {
		return nil, err
	}
	type entry struct {
		Alias       string
		Order       *int
		ServerID    *string
		SameHost    bool
		Private     *netip.Addr
		Port        *int
		Outside     *string
		OutsidePort *int
	}
	// The host is that of the server, or the one an outside address is on.
	rows, err := collect[entry](ctx, q, `SELECT b.alias, b.default_order, b.server_id, coalesce(i.host_id = x.host_id, false), h.private_address,
			p.host_port, b.outside_address, b.outside_port
		FROM proxy_backends b
		JOIN instances x ON x.id = b.proxy_id
		LEFT JOIN instances i ON i.id = b.server_id
		LEFT JOIN instance_ports p ON p.instance_id = i.id AND p.purpose = 'game' AND p.protocol = 'tcp'
		LEFT JOIN hosts h ON h.id = coalesce(i.host_id, b.host_id)
		WHERE b.proxy_id = $1 AND ($2::uuid IS NULL OR b.server_id IS DISTINCT FROM $2)
		ORDER BY b.default_order NULLS LAST, lower(b.alias)`, id, nullID(without))
	if err != nil {
		return nil, err
	}
	list, left := []obj{}, map[string]bool{}
	for _, e := range rows {
		left[strings.ToLower(e.Alias)] = true
		b := obj{"alias": e.Alias, "default_order": e.Order}
		switch {
		case e.ServerID == nil:
			b["outside"], b["address"], b["port"] = true, *e.Outside, *e.OutsidePort
			if loopback(*e.Outside) && e.Private != nil {
				b["address"] = e.Private.String()
			}
		case e.SameHost:
			b["address"], b["port"] = "cm-"+*e.ServerID, serverPort
		case e.Private == nil || e.Port == nil:
			return nil, httpapi.Conflict("wrong_state", "The host of "+e.Alias+" has no private address for the proxy to use")
		default:
			b["address"], b["port"] = e.Private.String(), *e.Port
		}
		list = append(list, b)
	}
	return obj{"action": "configure_proxy", "instance_id": id, "revision": revision, "forwarding_secret": secret,
		"backends": list, "forced_hosts": keepKnown(forced, left)}, nil
}

// forcedHost is the ForcedHost schema.
type forcedHost struct {
	Domain  string   `json:"domain"`
	Aliases []string `json:"aliases"`
}

// keepKnown drops names that are not in the list, and domains without names.
func keepKnown(list []forcedHost, known map[string]bool) []forcedHost {
	out := []forcedHost{}
	for _, f := range list {
		kept := []string{}
		for _, a := range f.Aliases {
			if known[strings.ToLower(a)] {
				kept = append(kept, a)
			}
		}
		if len(kept) > 0 {
			out = append(out, forcedHost{f.Domain, kept})
		}
	}
	return out
}

func loopback(address string) bool {
	if strings.EqualFold(address, "localhost") {
		return true
	}
	a, err := netip.ParseAddr(strings.Trim(address, "[]"))
	return err == nil && (a.IsLoopback() || a.IsUnspecified())
}

// done stores the effects of every job that M3 starts.
func (s *Service) done(ctx context.Context, tx pgx.Tx, j jobs.Job, o jobs.Outcome) error {
	p, err := decode[params](j.Params)
	if err != nil {
		return err
	}
	exec := func(sql string, args ...any) {
		if err == nil {
			_, err = tx.Exec(ctx, sql, args...)
		}
	}
	worked := o.State == jobs.Succeeded
	switch j.Type {
	case "deploy", "import":
		exec(comparePlayers, j.InstanceID) // a reused volume has been elsewhere
		if err == nil && p.Move != nil {
			err = s.doneMove(ctx, tx, j, p, o)
		} else if err == nil {
			err = s.doneCreate(ctx, tx, j, p, o)
		}
		if p.BackupID != "" {
			exec(`UPDATE backups SET state = 'deleting' WHERE id = $1`, p.BackupID)
		}
	case "start", "restart", "configure_instance":
		if p.Revision > 0 {
			err = doneSettings(ctx, tx, *j.InstanceID, p.Revision, o)
		}
		if p.Version != "" && err == nil {
			err = doneVersion(ctx, tx, j, p, worked)
		}
		if p.Pack != nil && worked && err == nil {
			err = s.Modpacks.Updated(ctx, tx, *j.InstanceID, p.Pack.Data, p.Pack.Files)
		}
		// After a rollback, the server runs with what it had before.
		if worked && (p.Start || j.Type != "configure_instance") || o.Code == "config_rolled_back" {
			exec(`UPDATE instances SET desired_state = 'running', updated_at = now() WHERE id = $1`, j.InstanceID)
		}
		if !worked && p.Previous != nil && err == nil {
			err = p.Previous.store(ctx, tx)
		}
		if worked && p.ProxyRevision > 0 {
			exec(proxyApplied, j.InstanceID, p.ProxyRevision)
		}
		exec(comparePlayers, j.InstanceID)
	case "manage_players":
		err = s.donePlayers(ctx, tx, j, p, o)
	case "stop", "kill":
		if worked {
			exec(`UPDATE instances SET desired_state = 'stopped', updated_at = now() WHERE id = $1`, j.InstanceID)
		}
	case "configure_proxy":
		if !worked {
			break
		}
		if p.Without != "" {
			err = dropBackend(ctx, tx, *j.InstanceID, p.Without)
			exec(`UPDATE proxy_configs SET revision = greatest(revision, $2) WHERE proxy_id = $1`, j.InstanceID, p.ProxyRevision)
		}
		exec(proxyApplied, j.InstanceID, p.ProxyRevision)
	case "remove":
		// A host that does not know the container has nothing left to remove.
		if worked || o.Code == "not_found" || o.Code == "container_missing" {
			if p.Leftover != "" {
				exec(`UPDATE volumes SET left_by = NULL WHERE id = $1`, j.VolumeID)
				break
			}
			exec(`UPDATE volumes SET state = 'retained', retained_at = now() WHERE id = (SELECT volume_id FROM instances WHERE id = $1)`, j.InstanceID)
			if err == nil {
				err = forget(ctx, tx, *j.InstanceID)
			}
		}
	case "backup":
		err = s.doneBackup(ctx, tx, j, p, o)
	case "restore_backup":
		err = s.doneRestore(ctx, tx, j, p, o)
		if worked {
			exec(playersRestored, j.VolumeID, p.BackupID)
			exec(dropModpack, j.VolumeID)
			exec(restoreModpack, j.VolumeID, p.BackupID)
		}
		if worked && p.WorldVersion != "" {
			exec(`UPDATE volumes SET minecraft_version = $2 WHERE id = $1`, j.VolumeID, p.WorldVersion)
		}
	case "replace_world":
		if worked {
			exec(worldReplaced, j.VolumeID, j.InstanceID, p.WorldVersion)
		}
		exec(comparePlayers, j.InstanceID)
	case "restore_files":
		if p.Restart {
			exec(comparePlayers, j.InstanceID)
		}
	case "upload_backup":
		err = s.doneUpload(ctx, tx, p, o)
	case "delete_volume":
		if worked || o.Code == "volume_missing" {
			exec(`UPDATE volumes SET state = 'deleted', deleted_at = now() WHERE id = $1 AND state <> 'deleted'`, j.VolumeID)
		}
	}
	if err != nil {
		return err
	}
	if j.Type == "replace_world" && s.ImportDone != nil {
		if err := s.ImportDone(ctx, tx, p.UploadID, worked); err != nil {
			return err
		}
	}
	if s.Started != nil {
		switch j.Type {
		case "deploy", "import":
			if p.BackupID != "" {
				return nil // the list is that of the files, and nothing of it waited
			}
			return s.Started(ctx, tx, j, o)
		case "restore_files":
			if p.Restart && (worked || o.State == jobs.Failed) {
				return s.Started(ctx, tx, j, o)
			}
		case "start", "restart", "configure_instance", "configure_proxy", "replace_world":
			if worked || o.State == jobs.Failed {
				return s.Started(ctx, tx, j, o)
			}
		}
	}
	return nil
}

const proxyApplied = `UPDATE proxy_configs SET applied_revision = greatest(applied_revision, least($2::integer, revision)), updated_at = now() WHERE proxy_id = $1`

// doneSettings ends the revision that a job applied.
func doneSettings(ctx context.Context, tx pgx.Tx, id string, number int, o jobs.Outcome) error {
	if o.State != jobs.Succeeded {
		if o.Code != "config_rolled_back" {
			return nil // not tried, or not known. The change keeps waiting
		}
		_, err := tx.Exec(ctx, `UPDATE settings_revisions SET state = 'failed', error_message = coalesce(nullif($3, ''), 'The server did not start with these settings')
			WHERE instance_id = $1 AND number = $2 AND state = 'pending'`, id, number, o.Message)
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE settings_revisions SET state = 'replaced' WHERE instance_id = $1 AND state = 'active' AND number <> $2`, id, number); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE settings_revisions SET state = 'active' WHERE instance_id = $1 AND number = $2`, id, number)
	return err
}

// worldLoaded records which version last opened the world of a volume.
const worldLoaded = `UPDATE volumes v SET minecraft_version = coalesce(i.minecraft_version, v.minecraft_version) FROM instances i WHERE v.id = $1 AND i.id = $2`

func (s *Service) doneCreate(ctx context.Context, tx pgx.Tx, j jobs.Job, p params, o jobs.Outcome) error {
	worked := o.State == jobs.Succeeded
	switch {
	case worked:
		if _, err := tx.Exec(ctx, `UPDATE instances SET image_digest = $2::jsonb ->> 'image_digest', desired_state = 'running', updated_at = now() WHERE id = $1`, j.InstanceID, o.Result); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, worldLoaded, j.VolumeID, j.InstanceID); err != nil {
			return err
		}
		if p.Join != nil {
			if err := p.Join.store(ctx, tx, *j.InstanceID); err != nil {
				return err
			}
		}
		if p.BackupID != "" {
			if err := s.copied(ctx, tx, j, p); err != nil {
				return err
			}
		}
	case o.Code == "agent_restarted":
		// Nobody cleaned up, so the server stays in the list. An Admin can
		// look at what the host reports, and remove it.
		if _, err := tx.Exec(ctx, `UPDATE instances SET observed_state = 'missing', updated_at = now() WHERE id = $1 AND observed_state = 'creating'`, j.InstanceID); err != nil {
			return err
		}
	default:
		// The agent has removed the container, and the volume if it was new.
		// A world that was started may have been upgraded, also on a failure.
		if o.Code == "start_failed" || o.Code == "health_check_failed" {
			if _, err := tx.Exec(ctx, worldLoaded, j.VolumeID, j.InstanceID); err != nil {
				return err
			}
		}
		sql := `UPDATE volumes SET state = 'retained', retained_at = now() WHERE id = $1`
		if p.CreateVolume {
			sql = `UPDATE volumes SET state = 'deleted', deleted_at = now() WHERE id = $1`
		}
		if _, err := tx.Exec(ctx, sql, j.VolumeID); err != nil {
			return err
		}
		if err := forget(ctx, tx, *j.InstanceID); err != nil {
			return err
		}
	}
	if j.Type == "import" && s.ImportDone != nil {
		return s.ImportDone(ctx, tx, p.UploadID, worked)
	}
	return nil
}

// store adds the server to the proxy's list. The job that sends the list
// follows in the same batch.
func (n *join) store(ctx context.Context, tx pgx.Tx, serverID string) error {
	var err error
	if n.BackendID != "" {
		_, err = tx.Exec(ctx, `UPDATE proxy_backends SET server_id = $2, outside_address = NULL, outside_port = NULL, host_id = NULL, online = NULL, seen_version = NULL
			WHERE id = $1`, n.BackendID, serverID)
	} else {
		_, err = tx.Exec(ctx, `INSERT INTO proxy_backends (proxy_id, alias, server_id, default_order)
			SELECT $1, $2, $3, CASE WHEN $4 THEN (SELECT coalesce(max(default_order), 0) + 1 FROM proxy_backends WHERE proxy_id = $1) END`,
			n.ProxyID, n.Alias, serverID, n.Landing)
	}
	if err == nil {
		_, err = tx.Exec(ctx, `UPDATE proxy_configs SET revision = revision + 1, updated_at = now() WHERE proxy_id = $1`, n.ProxyID)
	}
	return err
}

// dropBackend removes a server from a proxy's list, and its name from the
// domains.
func dropBackend(ctx context.Context, tx pgx.Tx, proxyID, serverID string) error {
	if _, err := tx.Exec(ctx, `DELETE FROM proxy_backends WHERE proxy_id = $1 AND server_id = $2`, proxyID, serverID); err != nil {
		return err
	}
	names, err := column[string](ctx, tx, `SELECT lower(alias) FROM proxy_backends WHERE proxy_id = $1`, proxyID)
	if err != nil {
		return err
	}
	known := map[string]bool{}
	for _, n := range names {
		known[n] = true
	}
	var forced []forcedHost
	if err := tx.QueryRow(ctx, `SELECT forced_hosts FROM proxy_configs WHERE proxy_id = $1`, proxyID).Scan(&forced); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE proxy_configs SET forced_hosts = $2 WHERE proxy_id = $1`, proxyID, keepKnown(forced, known))
	return err
}

// forget marks an instance as removed. Its record stays for the history of
// jobs, logs and performance, but it no longer takes a name, port or volume.
func forget(ctx context.Context, tx pgx.Tx, id string) error {
	for _, sql := range []string{
		`DELETE FROM instance_ports WHERE instance_id = $1`,
		`DELETE FROM proxy_backends WHERE server_id = $1`,
		`DELETE FROM proxy_configs WHERE proxy_id = $1`,
		`DELETE FROM group_members WHERE instance_id = $1`,
		`DELETE FROM schedules WHERE instance_id = $1`,
		`UPDATE instances SET observed_state = 'removed', desired_state = 'stopped', removed_at = now(), updated_at = now(), observed_at = now(),
			volume_id = NULL, players_online = NULL, players_max = NULL WHERE id = $1`,
	} {
		if _, err := tx.Exec(ctx, sql, id); err != nil {
			return err
		}
	}
	return nil
}
