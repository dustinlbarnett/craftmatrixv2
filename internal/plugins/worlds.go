package plugins

import (
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"craftmatrix/internal/platform/httpapi"
)

// Worlds, such as adventure maps, exist only on CurseForge. This module finds
// and downloads them. What happens to the file then is up to module M6.
const (
	curseWorlds = 17
	maxWorld    = 4 << 30
)

// ofClass returns a project if it is of this class.
func (c *curseforge) ofClass(ctx context.Context, key string, class int, id string) (project, error) {
	known, err := c.mods(ctx, key, []string{id})
	if err != nil {
		return project{}, err
	}
	m, ok := known[id]
	if !ok || m.Class != nil && *m.Class != class {
		return project{}, c.notFound()
	}
	return c.convertMod(m), nil
}

// worldRelease is one file of a world or an add-on.
type worldRelease struct {
	release
	Minecraft []string // newest first
}

func (c *curseforge) convertWorld(f curseFile, page string) worldRelease {
	r := worldRelease{release: c.convertPack(f, page).release, Minecraft: []string{}}
	for _, v := range f.GameVersions {
		if gameVersion.MatchString(v) {
			r.Minecraft = append(r.Minecraft, v)
		}
	}
	slices.SortFunc(r.Minecraft, func(a, b string) int { return compareVersions(b, a) })
	return r
}

// problem says why the file cannot be used here.
func (r worldRelease) problem() *string {
	switch {
	case archiveName(r.FileName) == "":
		return new("not_an_archive")
	case r.Size > maxWorld:
		return new("too_large")
	}
	return nil
}

// archiveName returns the name for a host, which goes by the end of it, or ""
// if this is not an archive that a host can read.
func archiveName(name string) string {
	for _, end := range []string{".zip", ".tar.gz"} {
		if n := len(name) - len(end); n > 0 && strings.EqualFold(name[n:], end) {
			return name[:n] + end
		}
	}
	return ""
}

// filesOf lists the files of a world or an add-on, newest first.
func (c *curseforge) filesOf(ctx context.Context, key string, class int, projectID string) ([]worldRelease, error) {
	p, err := c.ofClass(ctx, key, class, projectID)
	if err != nil {
		return nil, err
	}
	var in struct {
		Data []curseFile `json:"data"`
	}
	if err := c.call(ctx, c.base+"/mods/"+projectID+"/files?pageSize=50", key, nil, &in); err != nil {
		return nil, err
	}
	var out []worldRelease
	for _, f := range in.Data {
		if f.Available {
			out = append(out, c.convertWorld(f, p.URL))
		}
	}
	slices.SortStableFunc(out, func(a, b worldRelease) int { return b.Published.Compare(a.Published) })
	return out, nil
}

func (c *curseforge) fileOf(ctx context.Context, key string, class int, projectID, versionID string) (worldRelease, error) {
	var none worldRelease
	if !number.MatchString(projectID) || !number.MatchString(versionID) {
		return none, c.notFound()
	}
	p, err := c.ofClass(ctx, key, class, projectID)
	if err != nil {
		return none, err
	}
	var in struct {
		Data curseFile `json:"data"`
	}
	if err := c.call(ctx, c.base+"/mods/"+projectID+"/files/"+versionID, key, nil, &in); err != nil {
		return none, err
	}
	if !in.Data.Available || strconv.FormatInt(in.Data.ModID, 10) != projectID {
		return none, c.notFound()
	}
	return c.convertWorld(in.Data, p.URL), nil
}

func (s *Service) curseKey(ctx context.Context) (string, error) {
	all, err := s.access(ctx, s.Pool)
	if err != nil {
		return "", err
	}
	return s.open(all["curseforge"])
}

func (s *Service) searchWorlds(q *httpapi.Request) (any, error) {
	only := url.Values{}
	if v := q.Query("minecraft_version"); v != nil {
		only.Set("gameVersion", strings.TrimSpace(*v))
	}
	return s.searchKind(q, "world", only)
}

// searchKind answers a search for projects that only CurseForge has.
func (s *Service) searchKind(q *httpapi.Request, kind string, only url.Values) (any, error) {
	ctx := q.Context()
	key, err := s.curseKey(ctx)
	if err != nil {
		return nil, err
	}
	from, err := httpapi.Cursor[int](q)
	if err != nil {
		return nil, err
	}
	offset := 0
	if from != nil {
		offset = min(max(*from, 0), curseMaxIndex)
	}
	text := func(name string) string {
		if v := q.Query(name); v != nil {
			return strings.TrimSpace(*v)
		}
		return ""
	}
	what := query{Text: text("q"), Sort: text("sort")}
	if what.Text == "" && what.Sort != byUpdated {
		what.Sort = byDownloads // nothing to be relevant to
	}
	what.Sort = cmp.Or(what.Sort, byRelevance)
	if err := what.setCategory(kind, q.Query("category")); err != nil {
		return nil, err
	}
	list, more, err := s.curseforge.find(ctx, key, kind, what, offset, only)
	if errors.Is(err, errNoCategory) {
		return obj{"items": []obj{}, "next_cursor": nil}, nil // CurseForge has dropped it
	}
	if err != nil {
		return nil, err
	}
	items := []obj{}
	for _, m := range list {
		p := s.curseforge.convertMod(m)
		items = append(items, obj{"project_id": p.ID, "name": p.Name, "summary": p.Summary, "url": p.URL,
			"downloads": p.Downloads, "updated_at": p.Updated.UTC(), "picture_url": null(p.Picture), "players": p.players(kind)})
	}
	var next *string
	if more {
		next = new(base64.RawURLEncoding.EncodeToString([]byte(strconv.Itoa(offset + len(list)))))
	}
	return obj{"items": items, "next_cursor": next}, nil
}

func (s *Service) listWorldVersions(q *httpapi.Request) (any, error) {
	ctx := q.Context()
	key, err := s.curseKey(ctx)
	if err != nil {
		return nil, err
	}
	list, err := s.curseforge.filesOf(ctx, key, curseWorlds, *q.Query("project_id"))
	if err != nil {
		return nil, err
	}
	return viewFiles(list, worldRelease.problem), nil
}

func viewFiles(list []worldRelease, problem func(worldRelease) *string) httpapi.List[obj] {
	items := []obj{}
	for _, r := range list {
		items = append(items, obj{"version_id": r.ID, "name": r.Name, "file_name": r.FileName, "channel": r.Channel, "published_at": r.Published.UTC(),
			"size_bytes": r.Size, "minecraft_versions": r.Minecraft, "manual_url": null(r.ManualURL), "problem": problem(r)})
	}
	return httpapi.List[obj]{Items: items}
}

// FindWorld looks up a file for M6, and fails if it cannot be downloaded.
func (s *Service) FindWorld(ctx context.Context, projectID, versionID string) (fileName string, size int64, err error) {
	r, _, err := s.findWorld(ctx, projectID, versionID)
	return archiveName(r.FileName), r.Size, err
}

func (s *Service) findWorld(ctx context.Context, projectID, versionID string) (r worldRelease, key string, err error) {
	if key, err = s.curseKey(ctx); err != nil {
		return r, "", err
	}
	if r, err = s.curseforge.fileOf(ctx, key, curseWorlds, projectID, versionID); err != nil {
		return r, "", err
	}
	switch why := r.problem(); {
	case why != nil && *why == "too_large":
		err = tooLarge(maxWorld)
	case why != nil:
		err = httpapi.Conflict("archive_invalid", "This file is neither a .zip nor a .tar.gz")
	case r.ManualURL != "":
		err = httpapi.Conflict("plugin_manual_download", "The author of this world only allows downloads on CurseForge. Download it there, and then import the file")
	}
	return r, key, err
}

// FetchWorld downloads the file for M6, which deletes it.
func (s *Service) FetchWorld(ctx context.Context, projectID, versionID string) (path string, err error) {
	err = patiently(ctx, func() error {
		r, key, err := s.findWorld(ctx, projectID, versionID)
		if err != nil {
			return err
		}
		got, err := s.files.download(ctx, s.packFiles["curseforge"], key, r.release, maxWorld)
		path = got.path
		return err
	})
	if err != nil {
		return "", err
	}
	return path, nil
}
