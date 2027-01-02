package imports

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"craftmatrix/internal/identity/audit"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
)

// Deployer creates instances. Module M3 implements it.
type Deployer interface {
	// CreateImported adds the instance and its jobs inside the transaction. It
	// returns the answer for the API and the id of the instance.
	CreateImported(ctx context.Context, tx pgx.Tx, q *httpapi.Request, in Imported) (answer any, instanceID string, err error)
	// OwnImage returns the image for a new server that runs the version of its
	// world, or fails if there is no such server.
	OwnImage(ctx context.Context, version string) (string, error)
	// Newest returns the version for a template that leaves it open, or nil.
	Newest(ctx context.Context, templateID string) (*string, error)
	// ReplaceWorld checks the server and starts the jobs inside the transaction.
	ReplaceWorld(ctx context.Context, tx pgx.Tx, q *httpapi.Request, in NewWorld) (answer any, err error)
	// AfterCommit announces what CreateImported or ReplaceWorld did.
	AfterCommit(answer any)
}

// Imported is what M3 needs to know about the files.
type Imported struct {
	UploadID string
	HostID   string
	// Request is the ImportDeploy body, which matches the contract.
	Request json.RawMessage
	// World is the inspected folder to use, nil if there is none.
	World *string
	// WorldVersion is the Minecraft version that last saved it, nil if unknown.
	WorldVersion *string
	// Newest is the version for a template that leaves it open.
	Newest *string
	// Image is set if the server runs exactly WorldVersion, without a template.
	Image string
	// DiskMB is the space that the unpacked files need.
	DiskMB int64
	// Proxy is the ProxyFileInfo of an imported proxy, nil for a server.
	Proxy *ProxyInfo
	// Secret is the proxy's own forwarding secret. It is empty if the proxy
	// needs a new one, which the Admin has then accepted. Never log it.
	Secret string
}

// ProxyInfo is ProxyFileInfo of the contract.
type ProxyInfo struct {
	Backends []struct {
		Alias   string `json:"alias"`
		Address string `json:"address"`
		Port    int    `json:"port"`
	} `json:"backends"`
	Landing     []string `json:"landing"`
	ForcedHosts []struct {
		Domain  string   `json:"domain"`
		Aliases []string `json:"aliases"`
	} `json:"forced_hosts"`
	ForwardingMode string `json:"forwarding_mode"`
}

func (w world) bedrock() bool { return w.Edition == "bedrock" }

// fits fails if the server is of the other edition of Minecraft.
func (w world) fits(software string) error {
	switch {
	case w.bedrock() && software != "bedrock":
		return httpapi.Conflict("unsupported_software", "This is a Bedrock world, so only a Bedrock server can open it")
	case !w.bedrock() && software == "bedrock":
		return httpapi.Conflict("unsupported_software", "This is a Java world, and a Bedrock server cannot open it")
	}
	return nil
}

type inspection struct {
	UnpackedBytes int64      `json:"unpacked_bytes"`
	Worlds        []world    `json:"worlds"`
	Proxy         *ProxyInfo `json:"proxy"`
}

type world struct {
	Path    string  `json:"path"`
	Edition string  `json:"edition"` // empty from an older agent, which only knows java
	Version *string `json:"minecraft_version"`
}

func (s *Service) deploy(q *httpapi.Request) (any, error) {
	var body json.RawMessage
	if err := q.Bind(&body); err != nil {
		return nil, err
	}
	var in struct {
		Name          string          `json:"name"`
		TemplateID    *string         `json:"template_id"`
		World         *string         `json:"world"`
		AcceptUpgrade bool            `json:"accept_world_upgrade"`
		AcceptForward bool            `json:"accept_forwarding_change"`
		Proxy         json.RawMessage `json:"proxy"`
		Replaces      json.RawMessage `json:"replaces_backend"`
	}
	if err := json.Unmarshal(body, &in); err != nil {
		return nil, httpapi.Invalid("The request body is not valid")
	}
	ctx := q.Context()
	r, err := get(ctx, s.Pool, q.ID(), "")
	if err != nil {
		return nil, err
	}
	if r.State != "ready" {
		return nil, notReady()
	}
	var found inspection
	if err := json.Unmarshal(r.Inspection, &found); err != nil {
		return nil, err
	}
	var kind, software string
	var version *string
	out := Imported{UploadID: r.ID, HostID: r.HostID, Request: body, DiskMB: found.UnpackedBytes>>20 + 1, Proxy: found.Proxy}
	if in.TemplateID == nil {
		if r.Content != "world" {
			return nil, httpapi.Invalid("Pick a template")
		}
		w, err := found.pick(r.Content, in.World)
		if err != nil {
			return nil, err
		}
		if w.bedrock() {
			return nil, httpapi.Invalid("Pick a template for a Bedrock server")
		}
		if _, known := parseVersion(w.Version); !known {
			return nil, httpapi.Conflict("unsupported_software", "The world does not say clearly which Minecraft version it is from. Pick a template")
		}
		if out.Image, err = s.Deployer.OwnImage(ctx, *w.Version); err != nil {
			return nil, err
		}
		kind, software, version = "server", "paper", w.Version
	} else if err := s.Pool.QueryRow(ctx, `SELECT kind, software, minecraft_version FROM templates WHERE id = $1 AND archived_at IS NULL`, *in.TemplateID).Scan(&kind, &software, &version); db.NotFound(err) {
		return nil, httpapi.NotFound("template")
	} else if err != nil {
		return nil, err
	} else if software == "bedrock" && version == nil {
		if out.Newest, err = s.Deployer.Newest(ctx, *in.TemplateID); err != nil {
			return nil, err
		}
		version = out.Newest
	}
	if (r.Content == "proxy") != (kind == "proxy") {
		return nil, httpapi.Conflict("wrong_state", "The template does not fit the imported files")
	}
	if len(in.Proxy) > 0 && len(in.Replaces) > 0 {
		return nil, httpapi.Invalid("Give proxy or replaces_backend, not both")
	}
	if kind == "proxy" {
		if len(in.Proxy) > 0 || len(in.Replaces) > 0 {
			return nil, httpapi.Invalid("A proxy cannot be behind another proxy")
		}
		if out.Secret, err = s.secret(ctx, r, found.Proxy, in.AcceptForward); err != nil {
			return nil, err
		}
	} else if in.World != nil || len(found.Worlds) > 0 {
		w, err := found.pick(r.Content, in.World)
		if err == nil {
			err = w.fits(software)
		}
		if err == nil {
			err = w.loads(version, in.AcceptUpgrade, "the template. Pick a newer template")
		}
		if err != nil {
			return nil, err
		}
		out.World, out.WorldVersion = &w.Path, w.Version
	} else if software == "bedrock" {
		return nil, httpapi.Conflict("unsupported_software", "A Bedrock server can only be made from a world")
	}

	var answer any
	err = pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		// Someone else may have deployed or canceled it in the meantime.
		now, err := get(ctx, tx, r.ID, "FOR UPDATE")
		if err != nil {
			return err
		}
		if now.State != "ready" {
			return notReady()
		}
		var instance string
		if answer, instance, err = s.Deployer.CreateImported(ctx, tx, q, out); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE imports SET state = 'consumed', instance_id = $2 WHERE id = $1`, r.ID, instance); err != nil {
			return err
		}
		return audit.By(q, audit.Accepted).On("instance", instance, in.Name).With("import", r.Filename).Write(ctx, tx)
	})
	if err != nil {
		return nil, err
	}
	s.Deployer.AfterCommit(answer)
	s.changed(r.ID)
	return answer, nil
}

func notReady() error {
	return httpapi.Conflict("wrong_state", "The import is not ready to be deployed")
}

// pick chooses the world.
func (found *inspection) pick(content string, want *string) (world, error) {
	if want != nil {
		if i := slices.IndexFunc(found.Worlds, func(w world) bool { return w.Path == *want }); i >= 0 {
			return found.Worlds[i], nil
		}
		return world{}, httpapi.Invalid("There is no such world in the files")
	}
	if content == "world" && len(found.Worlds) > 1 {
		return world{}, httpapi.Invalid("The archive has more than one world. Pick one")
	}
	return found.Worlds[0], nil
}

// loads fails if a server with this version must not load the world. what is
// the thing that has the version.
func (w world) loads(target *string, accepted bool, what string) error {
	has, known := parseVersion(w.Version)
	runs, ok := parseVersion(target)
	if w.bedrock() {
		has, runs = bedrockRelease(has), bedrockRelease(runs)
	}
	switch c := slices.Compare(has, runs); {
	case known && ok && c == 0:
		return nil
	case known && ok && c > 0:
		return httpapi.Conflict("world_downgrade", "The world was saved by Minecraft "+*w.Version+", which is newer than "+what)
	case accepted:
		return nil
	case known:
		return httpapi.Conflict("world_upgrade_not_confirmed", "Loading the world on a newer Minecraft version cannot be undone")
	}
	return httpapi.Conflict("world_upgrade_not_confirmed", "The world does not say clearly which Minecraft version it is from. Loading it on another version cannot be undone")
}

// bedrockRelease leaves only what matters for a world. Of 1.26.71.1 that is
// 1.26.7: the last digit of the third number is a correction, which devices get
// at different times, and the game itself notes in a world that any 1.26.70 or
// newer can open it. The server does not check that, so this has to be right.
func bedrockRelease(v []int) []int {
	if len(v) < 3 {
		return v
	}
	if r := v[2] / 10; r > 0 {
		return []int{v[0], v[1], r}
	}
	return v[:2] // 1.26.0, without its zero as in parseVersion
}

var versionRE = regexp.MustCompile(`^\d{1,4}(\.\d{1,4}){1,3}$`)

// parseVersion reads a release such as 1.21.4 or 26.1. A snapshot has no clear
// place between the releases, so it counts as unknown.
func parseVersion(v *string) ([]int, bool) {
	if v == nil || !versionRE.MatchString(*v) {
		return nil, false
	}
	var out []int
	for p := range strings.SplitSeq(*v, ".") {
		n, _ := strconv.Atoi(p)
		out = append(out, n)
	}
	for len(out) > 0 && out[len(out)-1] == 0 { // 1.21.0 is 1.21
		out = out[:len(out)-1]
	}
	return out, true
}

// secret returns the forwarding secret that the proxy keeps, or "" if it needs a new one.
func (s *Service) secret(ctx context.Context, r *row, p *ProxyInfo, accepted bool) (string, error) {
	if p == nil {
		return "", errors.New("the inspection of a proxy has no server list")
	}
	if p.ForwardingMode == "modern" {
		var out struct {
			Secret string `json:"secret"`
		}
		err := s.call(ctx, r.HostID, "GET", "/uploads/"+r.ID+"/forwarding-secret", nil, &out)
		if err == nil && out.Secret != "" {
			return out.Secret, nil
		}
		if err != nil && !hasCode(err, "not_found") {
			return "", err
		}
	}
	if !accepted {
		return "", httpapi.Conflict("forwarding_change_not_confirmed", "The proxy gets a new forwarding secret. Switch the servers behind it to modern forwarding first")
	}
	return "", nil
}
