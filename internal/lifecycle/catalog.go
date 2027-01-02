package lifecycle

import (
	"context"
	"regexp"
	"strings"

	"craftmatrix/internal/bedrock"
	"craftmatrix/internal/identity/audit"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
)

type image struct {
	ID        string `json:"id"`
	Reference string `json:"reference"`
	Kind      string `json:"kind"`
}

// imagePattern needs a registry, so that Docker and Podman pull the same image.
var imagePattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?(:[0-9]+)?(/[a-z0-9]+([._-]+[a-z0-9]+)*)+(:[A-Za-z0-9_][A-Za-z0-9._-]{0,127})?(@sha256:[0-9a-f]{64})?$`)

func (s *Service) listImages(q *httpapi.Request) (any, error) {
	return items(collect[image](q.Context(), s.Pool, `SELECT id, reference, kind FROM approved_images ORDER BY reference`))
}

func (s *Service) approveImage(q *httpapi.Request) (any, error) {
	var in image
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	registry, _, _ := strings.Cut(in.Reference, "/")
	if !imagePattern.MatchString(in.Reference) || !strings.ContainsAny(registry, ".:") && registry != "localhost" {
		return nil, httpapi.Invalid("Write the full image name, such as docker.io/itzg/minecraft-server:java25")
	}
	ctx := q.Context()
	err := s.write(ctx, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `INSERT INTO approved_images (reference, kind) VALUES ($1, $2) RETURNING id`, in.Reference, in.Kind).Scan(&in.ID)
		if db.IsUnique(err, "approved_images_reference_key") {
			return httpapi.Conflict("name_taken", "This image is already approved")
		}
		if err != nil {
			return err
		}
		return audit.By(q, audit.Succeeded).On("image", in.ID, in.Reference).Write(ctx, tx)
	})
	return in, err
}

func (s *Service) deleteImage(q *httpapi.Request) (any, error) {
	ctx := q.Context()
	return nil, s.write(ctx, func(tx pgx.Tx) error {
		img, err := one[image](ctx, tx, "image", `SELECT id, reference, kind FROM approved_images WHERE id = $1 FOR UPDATE`, q.ID())
		if err != nil {
			return err
		}
		// Archived templates keep a reference for the history of their
		// instances, so their image stays too.
		var name string
		var archived bool
		err = tx.QueryRow(ctx, `SELECT name, archived_at IS NOT NULL FROM templates WHERE image_id = $1 ORDER BY archived_at NULLS FIRST LIMIT 1`, img.ID).Scan(&name, &archived)
		if err == nil {
			if archived {
				name += " (archived)"
			}
			return httpapi.Conflict("in_use", "The template "+name+" uses this image")
		}
		if !db.NotFound(err) {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM approved_images WHERE id = $1`, img.ID); err != nil {
			return err
		}
		return audit.By(q, audit.Succeeded).On("image", img.ID, img.Reference).Write(ctx, tx)
	})
}

type template struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Kind          string   `json:"kind"`
	Software      string   `json:"software"`
	Version       *string  `json:"minecraft_version"`
	ImageID       string   `json:"image_id"`
	MemoryMB      int      `json:"memory_mb"`
	CPULimit      *float64 `json:"cpu_limit"`
	StopTimeout   int      `json:"stop_timeout_seconds"`
	Settings      Settings `json:"settings"`
	ForwardingMod *string  `json:"forwarding_mod"`
}

const selectTemplates = `SELECT id, name, kind, software, minecraft_version, image_id, memory_mb, cpu_limit::float8, stop_timeout_seconds, settings, forwarding_mod
	FROM templates WHERE archived_at IS NULL`

func getTemplate(ctx context.Context, q db.Querier, id string) (template, error) {
	return one[template](ctx, q, "template", selectTemplates+` AND id = $1`, id)
}

func (s *Service) listTemplates(q *httpapi.Request) (any, error) {
	return items(collect[template](q.Context(), s.Pool, selectTemplates+` ORDER BY lower(name)`))
}

var versionPattern = regexp.MustCompile(`^[0-9]+(\.[0-9]+){1,3}$`)

func bindTemplate(ctx context.Context, q *httpapi.Request, tx pgx.Tx) (template, error) {
	in := template{StopTimeout: 120}
	if err := q.Bind(&in); err != nil {
		return in, err
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return in, httpapi.Invalid("The template needs a name")
	}
	if (in.Kind == "proxy") != (in.Software == "velocity") {
		return in, httpapi.Invalid("Velocity is a proxy, and the other types are servers")
	}
	switch {
	case in.Kind == "proxy":
		in.Version = nil // Velocity supports many versions at once
	case in.Software == "bedrock":
		if in.Version != nil && !bedrock.IsVersion(*in.Version) {
			return in, httpapi.Invalid("Write the complete Bedrock version, such as 1.26.71.1, or leave it out to always deploy the newest")
		}
	default:
		if in.Version == nil {
			return in, httpapi.Invalid("A server template needs a Minecraft version")
		}
		if !versionPattern.MatchString(*in.Version) {
			return in, httpapi.Invalid("The Minecraft version must be a release, such as 26.3 or 1.21.11")
		}
		if !supportsForwarding(in.Software, in.Version) {
			return in, httpapi.Conflict("unsupported_software", "The oldest supported Minecraft version for this server type is "+oldest[in.Software])
		}
	}
	if err := checkSettings(in.Kind, in.Software, in.Settings, nil); err != nil {
		return in, err
	}
	img, err := one[image](ctx, tx, "image", `SELECT id, reference, kind FROM approved_images WHERE id = $1 FOR SHARE`, in.ImageID)
	if err != nil {
		return in, err
	}
	if img.Kind != in.Kind {
		return in, httpapi.Invalid("This image is approved for the other kind of template")
	}
	if in.Software == "bedrock" && javaTag.MatchString(img.Reference) || in.Kind == "server" && in.Software != "bedrock" && strings.Contains(img.Reference, "minecraft-bedrock-server") {
		return in, httpapi.Invalid("Bedrock and Java servers need different images. The one for Bedrock is " + bedrockImage)
	}
	return in, nil
}

func templateError(err error) error {
	if db.IsUnique(err, "templates_name_key") {
		return httpapi.Conflict("name_taken", "Another template already has that name")
	}
	return err
}

func (s *Service) createTemplate(q *httpapi.Request) (any, error) {
	ctx := q.Context()
	return s.saveTemplate(q, func(tx pgx.Tx, in template) (id string, err error) {
		err = tx.QueryRow(ctx, `INSERT INTO templates (name, kind, software, minecraft_version, image_id, memory_mb, cpu_limit, stop_timeout_seconds, settings)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9) RETURNING id`,
			in.Name, in.Kind, in.Software, in.Version, in.ImageID, in.MemoryMB, in.CPULimit, in.StopTimeout, in.Settings).Scan(&id)
		return id, err
	})
}

func (s *Service) replaceTemplate(q *httpapi.Request) (any, error) {
	ctx := q.Context()
	return s.saveTemplate(q, func(tx pgx.Tx, in template) (string, error) {
		old, err := getTemplate(ctx, tx, q.ID())
		if err != nil {
			return "", err
		}
		// Instances and retained data refer to their template by its software.
		if old.Kind != in.Kind || old.Software != in.Software {
			return "", httpapi.Invalid("The server type cannot change. Create another template")
		}
		_, err = tx.Exec(ctx, `UPDATE templates SET name = $2, minecraft_version = $3, image_id = $4, memory_mb = $5, cpu_limit = $6,
			stop_timeout_seconds = $7, settings = $8, updated_at = now() WHERE id = $1`,
			old.ID, in.Name, in.Version, in.ImageID, in.MemoryMB, in.CPULimit, in.StopTimeout, in.Settings)
		return old.ID, err
	})
}

func (s *Service) saveTemplate(q *httpapi.Request, store func(tx pgx.Tx, in template) (string, error)) (any, error) {
	ctx := q.Context()
	var out template
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		in, err := bindTemplate(ctx, q, tx)
		if err == nil {
			err = s.checkFinished(ctx, in)
		}
		if err != nil {
			return err
		}
		id, err := store(tx, in)
		if err != nil {
			return templateError(err)
		}
		if out, err = getTemplate(ctx, tx, id); err != nil {
			return err
		}
		return audit.By(q, audit.Succeeded).On("template", id, out.Name).Write(ctx, tx)
	})
	return out, err
}

// checkFinished refuses a version that NeoForge only has test builds for. There
// are many of them, and a server would not start, because the image only installs
// finished builds. If nobody knows, the server finds out.
func (s *Service) checkFinished(ctx context.Context, t template) error {
	if t.Software != "neoforge" || s.Versions == nil {
		return nil
	}
	if ok, err := s.Versions.Has(ctx, t.Software, *t.Version); err != nil || ok {
		return nil
	}
	return httpapi.Conflict("unsupported_software", "NeoForge has no finished build for Minecraft "+*t.Version)
}

func (s *Service) archiveTemplate(q *httpapi.Request) (any, error) {
	ctx := q.Context()
	return nil, s.write(ctx, func(tx pgx.Tx) error {
		var name string
		err := tx.QueryRow(ctx, `UPDATE templates SET archived_at = now(), updated_at = now() WHERE id = $1 AND archived_at IS NULL RETURNING name`, q.ID()).Scan(&name)
		if db.NotFound(err) {
			return httpapi.NotFound("template")
		}
		if err != nil {
			return err
		}
		return audit.By(q, audit.Succeeded).On("template", q.ID(), name).Write(ctx, tx)
	})
}

// addFirstTemplates gives a new installation something to deploy. It does
// nothing once there ever was an image.
func (s *Service) addFirstTemplates(ctx context.Context) error {
	return s.write(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `LOCK TABLE approved_images IN SHARE ROW EXCLUSIVE MODE`); err != nil {
			return err
		}
		var used bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM approved_images) OR EXISTS (SELECT FROM audit_events WHERE action = 'addFirstTemplates')`).Scan(&used); err != nil || used {
			return err
		}
		for _, x := range []struct {
			image, kind, name, software string
			version                     *string
			memory                      int
		}{
			{"docker.io/itzg/minecraft-server:java25", "server", "Paper 26.3", "paper", new("26.3"), 4096},
			{bedrockImage, "server", "Bedrock", "bedrock", nil, bedrockMemoryMB},
			{"docker.io/itzg/mc-proxy:java25", "proxy", "Velocity", "velocity", nil, 512},
		} {
			if _, err := tx.Exec(ctx, `WITH i AS (INSERT INTO approved_images (reference, kind) VALUES ($1, $2) RETURNING id)
				INSERT INTO templates (name, kind, software, minecraft_version, image_id, memory_mb) SELECT $3, $2, $4, $5, id, $6 FROM i`,
				x.image, x.kind, x.name, x.software, x.version, x.memory); err != nil {
				return err
			}
		}
		return audit.System("addFirstTemplates", audit.Succeeded).Write(ctx, tx)
	})
}
