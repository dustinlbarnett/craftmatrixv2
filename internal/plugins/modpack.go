package plugins

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"craftmatrix/internal/identity/audit"
	"craftmatrix/internal/lifecycle"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
)

func (s *Service) searchModpacks(q *httpapi.Request) (any, error) {
	ctx := q.Context()
	all, err := s.access(ctx, s.Pool)
	if err != nil {
		return nil, err
	}
	from, err := httpapi.Cursor[map[string]int](q)
	if err != nil {
		return nil, err
	}
	text := func(name string) string {
		if v := q.Query(name); v != nil {
			return strings.TrimSpace(*v)
		}
		return ""
	}
	only, version, what := text("source"), text("minecraft_version"), query{Text: text("q"), Sort: text("sort"), Players: text("players")}
	if what.Text == "" && what.Sort != byUpdated {
		what.Sort = byDownloads // nothing to be relevant to
	}
	what.Sort = cmp.Or(what.Sort, byRelevance)

	servers := text("kind") == "server"
	kind := cmp.Or(text("kind"), "modpack")
	if err := what.setCategory(kind, q.Query("category")); err != nil {
		return nil, err
	}
	sources := []string{"modrinth", "curseforge"}
	if servers {
		sources = sources[:1]
	}
	answers, offsets := map[string]*answer{}, map[string]int{}
	var wg sync.WaitGroup
	for _, name := range sources {
		if only != "" && only != name || only == "" && !all[name].Enabled {
			continue
		}
		offset := 0
		if from != nil {
			n, more := (*from)[name]
			if !more || n < 0 || n > curseMaxIndex {
				continue
			}
			offset = n
		}
		a := &answer{}
		answers[name], offsets[name] = a, offset
		key, err := s.open(all[name])
		if a.err = err; err != nil {
			continue
		}
		wg.Go(func() {
			if servers {
				a.list, a.more, a.err = s.modrinth.searchServers(ctx, version, what, offset)
				return
			}
			a.list, a.more, a.err = s.packSource(name).searchPacks(ctx, key, version, what, offset)
		})
	}
	wg.Wait()

	items, unavailable, next := []obj{}, []obj{}, map[string]int{}
	list, used := mix(answers, what.Sort)
	for _, h := range list {
		if h.ID != "" {
			items = append(items, obj{"source": h.source, "project_id": h.ID, "name": h.Name, "summary": h.Summary, "url": h.URL,
				"downloads": h.Downloads, "updated_at": h.Updated.UTC(), "picture_url": null(h.Picture), "players": h.players(kind)})
		}
	}
	for _, name := range sourceNames {
		a := answers[name]
		switch {
		case a == nil:
		case errors.Is(a.err, errNoPlayers):
			unavailable = append(unavailable, obj{"source": name, "reason": "no_players"})
		case errors.Is(a.err, errNoCategory):
			unavailable = append(unavailable, obj{"source": name, "reason": "no_category"})
		case a.err != nil:
			var e *httpapi.Error
			if only != "" || !errors.As(a.err, &e) {
				return nil, a.err
			}
			reason := map[string]string{"source_key_missing": "key_missing", "source_key_rejected": "key_rejected"}[e.Code]
			unavailable = append(unavailable, obj{"source": name, "reason": cmp.Or(reason, "no_answer")})
		case a.more || used[name] < len(a.list):
			next[name] = offsets[name] + used[name]
		}
	}
	out := obj{"items": items, "next_cursor": nil, "unavailable": unavailable}
	if len(next) > 0 {
		b, _ := json.Marshal(next)
		out["next_cursor"] = base64.RawURLEncoding.EncodeToString(b)
	}
	return out, nil
}

func (s *Service) listModpackVersions(q *httpapi.Request) (any, error) {
	ctx, name := q.Context(), *q.Query("source")
	all, err := s.access(ctx, s.Pool)
	if err != nil {
		return nil, err
	}
	key, err := s.open(all[name])
	if err != nil {
		return nil, err
	}
	list, err := s.packSource(name).packReleases(ctx, key, *q.Query("project_id"))
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(list, func(a, b packRelease) int { return b.Published.Compare(a.Published) })
	items := []obj{}
	for _, r := range list {
		items = append(items, r.view(r.problem()))
	}
	return httpapi.List[obj]{Items: items}, nil
}

func (r packRelease) view(problem *string) obj {
	return obj{"version_id": r.ID, "name": r.Name, "channel": r.Channel, "published_at": r.Published.UTC(), "size_bytes": r.Size,
		"minecraft_version": null(r.Minecraft), "loader": null(r.Loader), "problem": problem}
}

// view is the ModpackMod schema.
func (m packMod) view(install bool) obj {
	o := obj{"source": m.Source, "project_id": m.ProjectID, "name": m.label(), "url": m.URL, "file_name": m.FileName, "size_bytes": m.Size,
		"install": install, "reason": nil, "manual_url": null(m.from.ManualURL)}
	if m.URL == nil {
		o["url"] = null(m.page)
	}
	if m.clientOnly {
		o["reason"] = "client_only"
	}
	return o
}

func (s *Service) getModpackContents(q *httpapi.Request) (any, error) {
	ctx, source := q.Context(), *q.Query("source")
	text := func(name string) string {
		if v := q.Query(name); v != nil {
			return *v
		}
		return ""
	}
	p, err := s.readPack(ctx, source, text("project_id"), text("version_id"), packTarget{text("software"), text("minecraft_version"), text("loader_version")})
	if err != nil {
		return nil, err
	}
	defer p.drop()
	image, approved, err := s.Servers.ImageFor(ctx, s.Pool, p.Software, p.Minecraft)
	if err != nil {
		return nil, err
	}
	mods := []obj{}
	for _, m := range p.mods {
		mods = append(mods, m.view(m.install))
	}
	return obj{"source": source, "project_id": p.project.ID, "version_id": p.release.ID, "name": p.project.Name, "version_name": p.release.Name, "url": null(p.project.URL),
		"software": p.Software, "minecraft_version": p.Minecraft, "loader_version": p.Loader, "image": image, "new_image": !approved,
		"memory_mb": p.memoryMB(), "disk_mb": p.diskMB(), "mods": mods}, nil
}

type modRef struct {
	Source    string `json:"source"`
	ProjectID string `json:"project_id"`
}

func (m modRef) ref() string { return ref(m.Source, m.ProjectID) }

// choices is what was asked for with a pack. The job reads the pack again, and
// installs exactly this.
type choices struct {
	Mods    []string          `json:"mods"`              // refs of what the server gets
	Uploads map[string]string `json:"uploads,omitempty"` // SHA-256 of the file for a mod, by its ref
	Target  packTarget        `json:"target,omitzero"`   // of a server pack
	// LeftOut are refs of mods that would run here, but that nobody wanted. An
	// update of the pack leaves them out again.
	LeftOut []string `json:"left_out,omitempty"`
}

// packPicks is the part of a request that changes which mods a server gets.
type packPicks struct {
	LeaveOut []modRef `json:"leave_out"`
	Add      []modRef `json:"add"`
	Uploads  []struct {
		Mod      modRef `json:"mod"`
		FileName string `json:"file_name"`
		SHA256   string `json:"sha256"`
	} `json:"uploads"`
}

// choose applies the picks to what the pack suggests, and checks the uploads.
func (s *Service) choose(p *pack, in packPicks) (choices, error) {
	var none choices
	install := map[string]bool{}
	for _, m := range p.mods {
		install[m.ref()] = m.install
	}
	for _, list := range [][]modRef{in.LeaveOut, in.Add} {
		for _, m := range list {
			if _, ok := install[m.ref()]; !ok {
				return none, httpapi.Invalid("The pack has no mod " + m.ProjectID)
			}
		}
	}
	for _, m := range in.LeaveOut {
		install[m.ref()] = false
	}
	for _, m := range in.Add {
		install[m.ref()] = true
	}
	c := choices{Mods: []string{}, Uploads: map[string]string{}}
	if p.server {
		c.Target = p.packTarget
	}
	files := map[string]string{}
	for _, u := range in.Uploads {
		files[u.Mod.ref()] = s.files.upload(u.SHA256, u.FileName)
		c.Uploads[u.Mod.ref()] = u.SHA256
	}
	var missing []obj
	for _, m := range p.mods {
		if !install[m.ref()] {
			delete(c.Uploads, m.ref())
			if !m.clientOnly {
				c.LeftOut = append(c.LeftOut, m.ref())
			}
			continue
		}
		c.Mods = append(c.Mods, m.ref())
		if m.from.ManualURL == "" {
			delete(c.Uploads, m.ref())
			continue
		}
		path := files[m.ref()]
		if path == "" {
			missing = append(missing, obj{"source": m.Source, "project_id": m.ProjectID, "name": m.label(), "url": m.from.ManualURL})
			continue
		}
		if err := s.keepUpload(m, path, c.Uploads[m.ref()]); err != nil {
			return none, err
		}
	}
	if len(missing) > 0 {
		e := httpapi.Conflict("plugin_manual_download", missing[0]["name"].(string)+" can only be downloaded from its own page. Upload the file, or leave the mod out")
		e.Details = obj{"url": missing[0]["url"], "mods": missing}
		return none, e
	}
	return c, nil
}

func (s *Service) deployModpack(q *httpapi.Request) (any, error) {
	var in struct {
		lifecycle.ModpackInstance
		packPicks
		Source    string `json:"source"`
		ProjectID string `json:"project_id"`
		VersionID string `json:"version_id"`
		Software  string `json:"software"`
		Minecraft string `json:"minecraft_version"`
		Loader    string `json:"loader_version"`
	}
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	if !in.EULAAccepted { // before the pack is downloaded
		return nil, httpapi.Conflict("eula_not_accepted", "Accept the Minecraft EULA first")
	}
	ctx := q.Context()
	p, err := s.readPack(ctx, in.Source, in.ProjectID, in.VersionID, packTarget{in.Software, in.Minecraft, in.Loader})
	if err != nil {
		return nil, err
	}
	defer p.drop()

	c, err := s.choose(p, in.packPicks)
	if err != nil {
		return nil, err
	}
	in.Pack, in.ModpackInstance.Software, in.Version, in.DiskMB = p.project.Name, p.Software, p.Minecraft, p.diskMB()
	if in.Source == "curseforge" {
		in.Pack = "CurseForge modpack " + in.ProjectID // see item
	}
	if in.Image, _, err = s.Servers.ImageFor(ctx, s.Pool, p.Software, p.Minecraft); err != nil {
		return nil, err
	}
	if in.MemoryMB == nil {
		in.MemoryMB = new(p.memoryMB())
	}
	if in.Settings == nil {
		in.Settings = &lifecycle.Settings{}
	}
	for name, value := range p.properties {
		if _, ok := in.Settings.Properties[name]; !ok {
			if in.Settings.Properties == nil {
				in.Settings.Properties = map[string]string{}
			}
			in.Settings.Properties[name] = value
		}
	}
	var out lifecycle.Accepted
	err = s.write(ctx, func(tx pgx.Tx) (err error) {
		if out, err = s.Servers.CreateModpack(q, tx, in.ModpackInstance); err != nil {
			return err
		}
		var name, version, page *string
		if in.Source != "curseforge" {
			name, version, page = null(p.project.Name), null(p.release.Name), null(p.project.URL)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO volume_modpacks (volume_id, source, project_id, version_id, project_name, version_name, project_url, loader_version, choices, installed_by)
			SELECT volume_id, $2, $3, $4, $5, $6, $7, $8, $9, $10 FROM instances WHERE id = $1`,
			out.InstanceID(), in.Source, in.ProjectID, in.VersionID, name, version, page, p.Loader, c, q.User.ID); err != nil {
			return err
		}
		e := audit.By(q, audit.Accepted).On("instance", out.InstanceID(), in.Name)
		e.JobID = out.Job.ID
		e.Details = obj{"modpack": in.Pack, "source": in.Source, "project_id": in.ProjectID, "version_id": in.VersionID, "image": in.Image}
		if out.Batch != nil {
			e.JobID, e.Details["batch_id"] = "", out.Batch.ID
		}
		return e.Write(ctx, tx)
	})
	if err != nil {
		return nil, err
	}
	s.Servers.AfterCommit(out)
	return out, nil
}

// keepUpload checks that an uploaded file is the one that the pack names, and
// keeps it for another day.
func (s *Service) keepUpload(m packMod, path, sha string) error {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return httpapi.Fail(404, "not_found", "Upload the file for "+m.label()+" again. Uploads are kept for 24 hours")
	}
	if err != nil {
		return err
	}
	defer f.Close()
	if m.from.Hash != "" {
		h := hashes[m.from.HashKind]()
		if _, err := io.Copy(h, f); err != nil {
			return err
		}
		if !sameHash(h, m.from.Hash) {
			return mismatch(m.label(), "the uploaded file is not the one that the pack names. It has to be "+m.from.FileName)
		}
	}
	kept := s.files.mod(sha)
	if err := os.Link(path, kept); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	now := time.Now()
	return os.Chtimes(kept, now, now)
}

// installed is a row of volume_modpacks.
type installed struct {
	Source, ProjectID, VersionID string
	Name, Version, URL           *string
	Loader                       string
	At                           time.Time
	Choices                      choices
	Files                        *string
	By                           *string
}

func loadPack(ctx context.Context, q db.Querier, volumeID string) (*installed, error) {
	var x installed
	err := q.QueryRow(ctx, `SELECT source, project_id, version_id, project_name, version_name, project_url, loader_version, choices, files_sha256, installed_by, installed_at
		FROM volume_modpacks WHERE volume_id = $1`, volumeID).
		Scan(&x.Source, &x.ProjectID, &x.VersionID, &x.Name, &x.Version, &x.URL, &x.Loader, &x.Choices, &x.Files, &x.By, &x.At)
	if db.NotFound(err) {
		return nil, nil
	}
	return &x, err
}

// modpackView is the pack that a server was made from, or null.
func (s *Service) modpackView(ctx context.Context, volumeID string, curse access) (any, error) {
	x, err := loadPack(ctx, s.Pool, volumeID)
	if err != nil || x == nil {
		return nil, err
	}
	if key, err := s.open(curse); x.Source == "curseforge" && err == nil {
		// Only the names are missing, so a failure is no problem.
		if p, r, err := s.curseforge.packRelease(ctx, key, x.ProjectID, x.VersionID); err == nil {
			x.Name, x.Version, x.URL = &p.Name, &r.Name, &p.URL
		}
	}
	return obj{"source": x.Source, "project_id": x.ProjectID, "version_id": x.VersionID, "name": x.Name, "version_name": x.Version, "url": x.URL,
		"loader_version": x.Loader}, nil
}

func countText(done, all int, what string) string {
	return strconv.Itoa(done) + " of " + strconv.Itoa(all) + " " + what
}
