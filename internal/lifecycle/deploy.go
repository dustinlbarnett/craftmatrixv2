package lifecycle

import (
	"context"
	"crypto/rand"
	"slices"
	"strings"

	"craftmatrix/internal/identity/audit"
	"craftmatrix/internal/jobs"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
)

// CreateBody has the fields that InstanceDeploy and ImportDeploy share.
type CreateBody struct {
	Name          string    `json:"name"`
	TemplateID    string    `json:"template_id"`
	Exposure      string    `json:"exposure"`
	HostPort      *int      `json:"host_port"`
	MemoryMB      *int      `json:"memory_mb"`
	CPULimit      *float64  `json:"cpu_limit"`
	Settings      *Settings `json:"settings"`
	EULAAccepted  bool      `json:"eula_accepted"`
	AcceptUpgrade bool      `json:"accept_world_upgrade"`
	Proxy         *struct {
		ProxyID string `json:"proxy_id"`
		Alias   string `json:"alias"`
		Landing bool   `json:"landing"`
	} `json:"proxy"`
}

// ImportedInstance is what M6 passes on from deployImport.
type ImportedInstance struct {
	CreateBody
	// Replaces is an outside entry of a proxy whose place the server takes.
	Replaces *struct {
		ProxyID   string `json:"proxy_id"`
		BackendID string `json:"backend_id"`
	} `json:"replaces_backend"`

	HostID   string
	UploadID string
	World    *string // the chosen folder
	DiskMB   int64   // needed on the host

	// For a proxy: what its velocity.toml lists, and its secret if it already
	// uses modern forwarding.
	ProxyFile *ProxyFile
	Secret    *string

	Newest *string `json:"-"` // the version for a template that leaves it open

	// Without a template: the version of the world, and the image from OwnImage.
	Version string `json:"-"`
	Image   string `json:"-"`
}

// ProxyFile is the ProxyFileInfo schema.
type ProxyFile struct {
	Backends []struct {
		Alias   string `json:"alias"`
		Address string `json:"address"`
		Port    int    `json:"port"`
	} `json:"backends"`
	Landing     []string     `json:"landing"`
	ForcedHosts []forcedHost `json:"forced_hosts"`
}

// Accepted is the InstanceAccepted schema.
type Accepted struct {
	Instance obj             `json:"instance"`
	Job      jobs.View       `json:"job"`
	Batch    *jobs.BatchView `json:"batch"`
}

// InstanceID is the new or removed instance.
func (a Accepted) InstanceID() string { return a.Instance["id"].(string) }

// AfterCommit announces the change.
func (s *Service) AfterCommit(a Accepted) {
	s.changed(a.InstanceID())
	if a.Batch != nil {
		for _, j := range a.Batch.Jobs {
			if j.InstanceID != nil {
				s.changed(*j.InstanceID)
			}
		}
	}
}

// fillBatch sets the batch, and as job the one of the given type.
func (s *Service) fillBatch(ctx context.Context, tx pgx.Tx, a *Accepted, batchID, jobType string) error {
	b, err := s.Runner.BatchView(ctx, tx, batchID)
	if err != nil {
		return err
	}
	a.Batch = &b
	for _, j := range b.Jobs {
		if j.Type == jobType {
			a.Job = j
		}
	}
	// The first job of a batch fails at once if its host has just gone
	// offline or somebody else was faster.
	if e := b.Jobs[0].Error; e != nil {
		return httpapi.Conflict(e.Code, e.Message)
	}
	return nil
}

func (s *Service) deployInstance(q *httpapi.Request) (any, error) {
	var in struct {
		CreateBody
		HostID    string   `json:"host_id"`
		Whitelist []string `json:"initial_whitelist"`
		Operators []string `json:"initial_operators"`
		VolumeID  *string  `json:"volume_id"`

		Addons   []AddonFile `json:"addons"`
		BetaAPIs bool        `json:"beta_apis"`
		NewProxy *newProxy   `json:"new_proxy"`
	}
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	switch {
	case in.NewProxy != nil && in.Proxy != nil:
		return nil, httpapi.Invalid("Give either a proxy to join or a new one")
	case in.BetaAPIs && len(in.Addons) == 0:
		return nil, httpapi.Invalid("Beta APIs are only for a server with add-ons")
	case len(in.Addons) > 0 && in.VolumeID != nil:
		return nil, httpapi.Invalid("The data of this server has a world already. Add the add-ons to the server later")
	case len(in.Addons) > 0:
		if s.Addons == nil {
			return nil, httpapi.Conflict("source_unavailable", "Add-ons cannot be kept here")
		}
		if err := s.Addons.CheckAddons(in.Addons); err != nil {
			return nil, err
		}
	}
	// Asked before the transaction, because it can take a while.
	newest, err := s.newestFor(q.Context(), in.TemplateID)
	if err != nil {
		return nil, err
	}
	c := creation{newest: newest, CreateBody: in.CreateBody, hostID: in.HostID, source: "new", volumeID: in.VolumeID,
		params: params{Whitelist: in.Whitelist, Operators: in.Operators, Addons: in.Addons, BetaAPIs: in.BetaAPIs}}
	var plugins AddPlugins
	if in.NewProxy != nil {
		if plugins, err = s.prepareProxy(q, c, *in.NewProxy); err != nil {
			return nil, err
		}
	}
	var out Accepted
	err = s.write(q.Context(), func(tx pgx.Tx) (err error) {
		if in.NewProxy != nil {
			out, err = s.createWithProxy(q, tx, c, *in.NewProxy, plugins)
		} else {
			out, err = s.create(q, tx, c)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	s.AfterCommit(out)
	return out, nil
}

// CreateImported is deployInstance for M6. It writes everything in the
// caller's transaction, which must be rolled back after an error, except for
// the audit event of deployImport. Call AfterCommit with the result once it is
// committed.
func (s *Service) CreateImported(q *httpapi.Request, tx pgx.Tx, in ImportedInstance) (Accepted, error) {
	var own *template
	if in.Image != "" {
		t, err := s.ownTemplate(q.Context(), tx, "Paper "+in.Version, "paper", in.Version, in.Image, worldMemoryMB)
		if err != nil {
			return Accepted{}, err
		}
		own = &t
	}
	c := creation{CreateBody: in.CreateBody, newest: in.Newest, template: own, hostID: in.HostID, source: "imported", diskMB: &in.DiskMB, file: in.ProxyFile, secret: in.Secret,
		params: params{UploadID: in.UploadID, World: in.World}}
	if in.Replaces != nil {
		if in.Proxy != nil {
			return Accepted{}, httpapi.Invalid("Give either a proxy to join or an entry to replace")
		}
		c.params.Join = &join{ProxyID: in.Replaces.ProxyID, BackendID: in.Replaces.BackendID}
	}
	return s.create(q, tx, c)
}

type creation struct {
	CreateBody
	template *template // instead of TemplateID
	newest   *string   // the version for a template that leaves it open
	hostID   string
	source   string // new or imported
	volumeID *string
	diskMB   *int64
	params   params
	file     *ProxyFile
	secret   *string
	proxy    *instance // to join, if this request makes it too
}

// created is an instance that no job has brought to its host yet.
type created struct {
	id    string
	job   jobs.NewJob
	proxy *instance // that it joins
	event audit.Event
}

func (s *Service) create(q *httpapi.Request, tx pgx.Tx, in creation) (out Accepted, err error) {
	ctx := q.Context()
	c, err := s.insert(q, tx, in)
	if err != nil {
		return out, err
	}
	// An imported proxy gets its server list from a second job.
	e, second, host := c.event, c.id, in.hostID
	if c.proxy != nil {
		second, host = c.proxy.ID, c.proxy.HostID
	}
	if c.proxy == nil && in.file == nil {
		j, err := s.Runner.Start(ctx, tx, c.job, jobs.ByUser(q))
		if err != nil {
			return out, err
		}
		e.JobID = j.ID
		if out.Job, err = s.Runner.JobView(ctx, tx, j.ID); err != nil {
			return out, err
		}
	} else {
		b, err := s.Runner.StartBatch(ctx, tx, jobs.NewBatch{Kind: jobs.DeployWithProxy, Label: in.Name, Jobs: []jobs.NewJob{
			c.job, {Type: "configure_proxy", HostID: host, InstanceID: second, Params: params{}},
		}}, jobs.ByUser(q))
		if err != nil {
			return out, err
		}
		e = e.With("batch_id", b.ID)
		if err := s.fillBatch(ctx, tx, &out, b.ID, c.job.Type); err != nil {
			return out, err
		}
	}
	if in.source != "imported" && in.template == nil { // M6 and M9 write that event
		if err := e.Write(ctx, tx); err != nil {
			return out, err
		}
	}
	out.Instance, err = s.instanceView(ctx, tx, c.id)
	return out, err
}

// insert checks a new instance and stores it.
func (s *Service) insert(q *httpapi.Request, tx pgx.Tx, in creation) (out created, err error) {
	ctx := q.Context()
	var t template
	if in.template != nil {
		t = *in.template
	} else if t, err = getTemplate(ctx, tx, in.TemplateID); err != nil {
		return out, err
	}
	if t.Software == "bedrock" {
		if err := t.checkBedrock(in); err != nil {
			return out, err
		}
	} else if len(in.params.Addons) > 0 {
		return out, httpapi.Conflict("unsupported_software", "Only Bedrock servers have add-ons")
	}
	for _, name := range slices.Concat(in.params.Whitelist, in.params.Operators) {
		if err := checkPlayer(t.Software, playerChange{Name: name}); err != nil {
			return out, err
		}
	}
	p := in.params
	if in.Proxy != nil {
		p.Join = &join{ProxyID: in.Proxy.ProxyID, Alias: in.Proxy.Alias, Landing: in.Proxy.Landing}
	}
	direct := in.Exposure == "direct"
	switch {
	case t.Kind == "server" && !in.EULAAccepted:
		return out, httpapi.Conflict("eula_not_accepted", "Accept the Minecraft EULA first")
	case t.Kind == "proxy" && !direct:
		return out, httpapi.Conflict("wrong_state", "A proxy needs direct access, because players connect to it")
	case t.Kind == "proxy" && p.Join != nil:
		return out, httpapi.Conflict("wrong_state", "A proxy cannot be behind another proxy")
	case direct && p.Join != nil:
		return out, httpapi.Conflict("wrong_state", "A server behind a proxy cannot have direct access too")
	case direct && in.HostPort == nil:
		return out, httpapi.Invalid("Direct access needs a port")
	case t.Kind == "server" && in.file != nil, t.Kind == "proxy" && in.source == "imported" && in.file == nil:
		return out, httpapi.Conflict("wrong_state", "The template does not fit the imported files")
	}
	if !direct {
		in.HostPort = nil
	}
	config := InstanceConfig{MemoryMB: t.MemoryMB, CPULimit: t.CPULimit, StopTimeout: t.StopTimeout, Settings: t.Settings}
	if in.MemoryMB != nil {
		config.MemoryMB = *in.MemoryMB
	}
	if in.CPULimit != nil {
		config.CPULimit = in.CPULimit
	}
	if in.Settings != nil {
		config.Settings = *in.Settings
	}
	if err := checkSettings(t.Kind, t.Software, config.Settings, nil); err != nil {
		return out, err
	}

	var proxy *instance
	if in.proxy != nil {
		if err := s.checkForwarding(ctx, tx, t); err != nil {
			return out, err
		}
		proxy = in.proxy
	} else if p.Join != nil {
		x, err := s.checkJoin(ctx, tx, p.Join, t)
		if err != nil {
			return out, err
		}
		proxy = &x
	}
	if err := s.lockHost(ctx, tx, in.hostID); err != nil {
		return out, err
	}
	if t.Software == "bedrock" {
		if err := s.requireAgent(ctx, tx, in.hostID, "run Bedrock servers"); err != nil {
			return out, err
		}
	} else if t.Software == "neoforge" {
		if err := s.requireAgent(ctx, tx, in.hostID, "run NeoForge servers"); err != nil {
			return out, err
		}
	} else if config.Settings.lanVisible() {
		if err := s.requireAgent(ctx, tx, in.hostID, "show a proxy in the local network"); err != nil {
			return out, err
		}
	}
	if err := s.requireRoom(ctx, tx, in.hostID, need{MemoryMB: config.MemoryMB, HostPort: in.HostPort, DiskMB: in.diskMB}); err != nil {
		return out, err
	}

	var id, volume string
	if in.volumeID != nil {
		volume, in.source = *in.volumeID, "existing_volume"
		if err := reuseVolume(ctx, tx, volume, in.hostID, t, in.AcceptUpgrade); err != nil {
			return out, err
		}
	} else {
		p.CreateVolume = true
		if err := tx.QueryRow(ctx, `INSERT INTO volumes (id, host_id, engine_name, label, template_id)
			SELECT id, $1, 'cm-' || id, $2, $3 FROM (SELECT gen_random_uuid() AS id) x RETURNING id`, in.hostID, in.Name, t.ID).Scan(&volume); err != nil {
			return out, err
		}
	}
	err = tx.QueryRow(ctx, `INSERT INTO instances (host_id, template_id, volume_id, name, kind, software, minecraft_version, image_reference, source, exposure, eula_accepted_at, eula_accepted_by)
		SELECT $1, $2, $3, $4, $5, $6, $7, reference, $8, $9, CASE WHEN $10 THEN now() END, CASE WHEN $10 THEN $11::uuid END FROM approved_images WHERE id = $12 RETURNING id`,
		in.hostID, t.ID, volume, in.Name, t.Kind, t.Software, t.Version, in.source, in.Exposure, in.EULAAccepted, q.User.ID, t.ImageID).Scan(&id)
	if db.IsUnique(err, "instances_name_key") {
		return out, httpapi.Conflict("name_taken", "Another server or proxy already has that name")
	}
	if err != nil {
		return out, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO settings_revisions (instance_id, number, state, memory_mb, cpu_limit, stop_timeout_seconds, settings, changed_by)
		VALUES ($1, 1, 'active', $2, $3, $4, $5, $6)`, id, config.MemoryMB, config.CPULimit, config.StopTimeout, config.Settings, q.User.ID); err != nil {
		return out, err
	}
	bind, port := "none", in.HostPort
	if direct {
		bind = "public"
	} else if proxy != nil && proxy.HostID != in.hostID {
		bind = "private"
		if port, err = s.backendAccess(ctx, tx, in.hostID, id); err != nil {
			return out, err
		}
	}
	inside, protocols := serverPort, []string{"tcp"}
	switch {
	case t.Kind == "proxy":
		inside = proxyPort
	case t.Software == "bedrock": // both have the same number
		inside, protocols = bedrockPort, []string{"tcp", "udp"}
	}
	if _, err := tx.Exec(ctx, `INSERT INTO instance_ports (instance_id, host_id, purpose, container_port, host_port, bind, protocol) SELECT $1, $2, 'game', $3, $4, $5, unnest($6::text[])`,
		id, in.hostID, inside, port, bind, protocols); err != nil {
		return out, portError(err, port)
	}
	if t.Kind == "proxy" {
		if err := s.createProxy(ctx, tx, id, in.file, in.secret); err != nil {
			return out, err
		}
	}
	if needsMod(t.Software) && s.Mods != nil && p.BackupID == "" { // a copy has what it needs
		if err := s.Mods.AddNew(ctx, tx, volume, t.Software, *t.Version, proxy != nil); err != nil {
			return out, err
		}
	}

	kind := "deploy"
	if in.source == "imported" {
		kind = "import"
	}
	return created{id: id, proxy: proxy, event: audit.By(q, audit.Accepted).On("instance", id, in.Name),
		job: jobs.NewJob{Type: kind, HostID: in.hostID, InstanceID: id, VolumeID: volume, Params: p}}, nil
}

// proxyPort is where Velocity listens inside its container.
const proxyPort = 25577

// checkJoin locks the proxy and makes sure that the new server can join it.
func (s *Service) checkJoin(ctx context.Context, tx pgx.Tx, n *join, t template) (instance, error) {
	proxy, err := lockInstance(ctx, tx, n.ProxyID)
	if err != nil {
		return proxy, err
	}
	if proxy.Kind != "proxy" {
		return proxy, httpapi.Conflict("wrong_state", proxy.Name+" is not a proxy")
	}
	if err := proxy.available(); err != nil {
		return proxy, err
	}
	if err := s.checkForwarding(ctx, tx, t); err != nil {
		return proxy, err
	}
	var found bool
	if n.BackendID != "" {
		err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM proxy_backends WHERE id = $1 AND proxy_id = $2 AND server_id IS NULL)`, n.BackendID, proxy.ID).Scan(&found)
		if err == nil && !found {
			err = httpapi.Conflict("wrong_state", "That is not an outside entry of this proxy")
		}
		return proxy, err
	}
	if reserved(n.Alias) {
		return proxy, httpapi.Conflict("name_taken", reservedAlias)
	}
	err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM proxy_backends WHERE proxy_id = $1 AND lower(alias) = lower($2))`, proxy.ID, n.Alias).Scan(&found)
	if err == nil && found {
		err = httpapi.Conflict("name_taken", "That name is already used on this proxy")
	}
	return proxy, err
}

// checkForwarding refuses a server that no proxy can hand its players to.
func (s *Service) checkForwarding(ctx context.Context, tx pgx.Tx, t template) error {
	if !supportsForwarding(t.Software, t.Version) {
		return httpapi.Conflict("unsupported_software", "This server type and version cannot run behind a proxy")
	}
	if !needsMod(t.Software) {
		return nil
	}
	ok, err := s.modAvailable(ctx, tx, t.Software, t.Version)
	if err == nil && !ok {
		err = errNoMod(t.Software)
	}
	return err
}

func (s *Service) modAvailable(ctx context.Context, q db.Querier, software string, version *string) (bool, error) {
	if s.Mods == nil || version == nil {
		return false, nil
	}
	return s.Mods.Available(ctx, q, software, *version)
}

// backendAccess picks the port on the private address of a host. The caller
// holds lockHost.
func (s *Service) backendAccess(ctx context.Context, tx pgx.Tx, hostID, instanceID string) (*int, error) {
	var private bool
	if err := tx.QueryRow(ctx, `SELECT private_address IS NOT NULL FROM hosts WHERE id = $1`, hostID).Scan(&private); err != nil {
		return nil, err
	}
	if !private {
		return nil, httpapi.Conflict("wrong_state", "The proxy is on another host, and this host has no private address yet")
	}
	port, err := backendPort(ctx, tx, hostID, instanceID)
	if err == nil && port == nil {
		err = httpapi.Conflict("port_unavailable", "All ports for servers behind a proxy are used on this host")
	}
	return port, err
}

// reuseVolume takes a retained volume for a new instance.
func reuseVolume(ctx context.Context, tx pgx.Tx, id, hostID string, t template, acceptUpgrade bool) error {
	v, err := one[struct {
		HostID, State      string
		Version            *string
		Software           *string
		DeletionInProgress bool
		LeftBy             *string
	}](ctx, tx, "volume", `SELECT v.host_id, v.state, v.minecraft_version, t.software, EXISTS (SELECT FROM jobs WHERE volume_id = v.id AND type = 'delete_volume' AND finished_at IS NULL), v.left_by::text
		FROM volumes v LEFT JOIN templates t ON t.id = v.template_id WHERE v.id = $1 FOR UPDATE OF v`, id)
	if err != nil {
		return err
	}
	if v.State != "retained" || v.DeletionInProgress {
		return httpapi.Conflict("wrong_state", "This data is in use, or marked for deletion")
	}
	if v.LeftBy != nil {
		return errLeftover
	}
	if v.HostID != hostID {
		return httpapi.Conflict("wrong_state", "This data is on another host")
	}
	if v.Software != nil && *v.Software != t.Software {
		return httpapi.Conflict("unsupported_software", "This data belongs to a "+*v.Software+" server. Changing the server type is not supported yet")
	}
	if v.Version != nil && t.Version != nil {
		switch c := CompareVersions(*v.Version, *t.Version); {
		case c > 0:
			return httpapi.Conflict("world_downgrade", "The world was saved by Minecraft "+*v.Version+", which is newer than the template")
		case c < 0 && !acceptUpgrade:
			return httpapi.Conflict("world_upgrade_not_confirmed", "The world is from Minecraft "+*v.Version+". Loading it on a newer version cannot be undone")
		}
	}
	_, err = tx.Exec(ctx, `UPDATE volumes SET state = 'attached', retained_at = NULL, template_id = $2 WHERE id = $1`, id, t.ID)
	return err
}

// createProxy stores the forwarding secret, and the servers of an imported
// proxy as outside entries.
func (s *Service) createProxy(ctx context.Context, tx pgx.Tx, id string, file *ProxyFile, secret *string) error {
	if secret == nil {
		secret = new(rand.Text())
	}
	applied, forced := 1, []forcedHost{}
	if file != nil {
		applied = 0
		known := map[string]bool{}
		for _, b := range file.Backends {
			known[strings.ToLower(b.Alias)] = true
		}
		forced = keepKnown(file.ForcedHosts, known)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO proxy_configs (proxy_id, forwarding_secret_enc, forced_hosts, applied_revision) VALUES ($1, $2, $3, $4)`,
		id, s.Box.Seal(secretPlace(id), []byte(*secret)), forced, applied); err != nil || file == nil {
		return err
	}
	for _, b := range file.Backends {
		var order *int
		if at := slices.IndexFunc(file.Landing, func(l string) bool { return strings.EqualFold(l, b.Alias) }); at >= 0 {
			order = new(at + 1)
		}
		var host *string
		if !loopback(b.Address) {
			var err error
			if host, err = hostWithAddress(ctx, tx, b.Address); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, `INSERT INTO proxy_backends (proxy_id, alias, default_order, outside_address, outside_port, host_id) VALUES ($1, $2, $3, $4, $5, $6)`,
			id, b.Alias, order, b.Address, b.Port, host)
		if db.IsUnique(err, "proxy_backends_alias_key") {
			return httpapi.Conflict("name_taken", "The proxy's settings list "+b.Alias+" twice")
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func hostWithAddress(ctx context.Context, q db.Querier, address string) (*string, error) {
	list, err := column[string](ctx, q, `SELECT id::text FROM hosts WHERE removed_at IS NULL AND (lower(agent_address) = lower($1) OR host(private_address) = $1) ORDER BY created_at LIMIT 1`, address)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	return &list[0], nil
}
