package plugins

import (
	"context"
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"time"
)

// modrinth uses https://docs.modrinth.com/api/, version 2.
type modrinth struct {
	*web
	base string
}

// Modrinth allows 300 requests a minute for each address.
func newModrinth(agent string) *modrinth {
	return &modrinth{newWeb("Modrinth", agent, 4, 20, true, "cdn.modrinth.com").withPictures("cdn.modrinth.com"), "https://api.modrinth.com/v2"}
}

func (m *modrinth) site() *web { return m.web }
func (m *modrinth) supports(t target) bool {
	return t.Software == shader || !slices.Contains(lookOnly, t.Software)
}

// loaders are the platforms whose files run on a server. Paper also runs what
// was made for Bukkit and Spigot.
func (m *modrinth) loaders(t target) []string {
	switch t.Software {
	case dataPack:
		return []string{"datapack"}
	case resourcePack:
		return []string{"minecraft"}
	}
	switch t.Software {
	case "paper":
		return []string{"paper", "spigot", "bukkit"}
	case anyPlugin:
		return []string{"paper", "spigot", "bukkit", "velocity"}
	case anyMod:
		return []string{"fabric", "forge", "neoforge"}
	}
	if t.alsoForge() {
		return []string{"neoforge", "forge"}
	}
	return []string{t.Software}
}

func list(v ...string) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func (m *modrinth) page(projectID string) string { return "https://modrinth.com/project/" + projectID }

// narrow adds the wanted category to the facets of a search.
func (q query) narrow(facets [][]string) ([][]string, error) {
	slugs, err := q.slugs("modrinth")
	if err != nil || len(slugs) == 0 {
		return facets, err
	}
	any := []string{}
	for _, s := range slugs {
		any = append(any, "categories:"+s)
	}
	return append(facets, any), nil
}

func (m *modrinth) search(ctx context.Context, t target, _ string, f query, offset int) ([]project, bool, error) {
	var any []string
	for _, l := range m.loaders(t) {
		any = append(any, "categories:"+l)
	}
	switch t.Software {
	case resourcePack:
		any = []string{"project_type:resourcepack"}
	case shader:
		any = []string{"project_type:shader"}
	}
	facets := [][]string{any}
	if t.Version != "" {
		facets = append(facets, []string{"versions:" + t.Version})
	}
	if t.mods() {
		facets = append(facets, []string{"environment!=client_only"}, []string{"environment!=singleplayer_only"})
	}
	facets, err := f.narrow(append(facets, playersFacets(f.Players)...))
	if err != nil {
		return nil, false, err
	}
	b, _ := json.Marshal(facets)
	var in struct {
		Hits []struct {
			ID          string    `json:"project_id"`
			Title       string    `json:"title"`
			Description string    `json:"description"`
			Downloads   int64     `json:"downloads"`
			Updated     time.Time `json:"date_modified"`
			Icon        string    `json:"icon_url"`
			Tags        []string  `json:"categories"`
			Environment []string  `json:"environment"`
		} `json:"hits"`
		Total int `json:"total_hits"`
	}
	err = m.call(ctx, m.base+"/search?"+url.Values{"query": {f.Text}, "index": {f.Sort}, "facets": {string(b)}, "offset": {strconv.Itoa(offset)},
		"limit": {strconv.Itoa(pageSize)}}.Encode(), "", nil, &in)
	if err != nil {
		return nil, false, err
	}
	var out []project
	for _, h := range in.Hits {
		out = append(out, project{h.ID, h.Title, h.Description, m.page(h.ID), h.Downloads, h.Updated, m.picture(h.Icon), playersOf(t.kind(), h.Environment, h.Tags)})
		if !out[len(out)-1].matches(t.kind(), f.Players) {
			out[len(out)-1].ID = "" // still counts for the place of the next page
		}
	}
	return out, len(in.Hits) > 0 && offset+len(in.Hits) < in.Total, nil
}

type modrinthFile struct {
	Hashes struct {
		SHA512 string `json:"sha512"`
		SHA1   string `json:"sha1"`
	} `json:"hashes"`
	URL      string  `json:"url"`
	FileName string  `json:"filename"`
	Primary  bool    `json:"primary"`
	Size     int64   `json:"size"`
	Type     *string `json:"file_type"`
}

type modrinthVersion struct {
	ID           string    `json:"id"`
	ProjectID    string    `json:"project_id"`
	Number       string    `json:"version_number"`
	Type         string    `json:"version_type"`
	Published    time.Time `json:"date_published"`
	Loaders      []string  `json:"loaders"`
	GameVersions []string  `json:"game_versions"`
	Dependencies []struct {
		VersionID *string `json:"version_id"`
		ProjectID *string `json:"project_id"`
		FileName  *string `json:"file_name"`
		Type      string  `json:"dependency_type"`
	} `json:"dependencies"`
	Files []modrinthFile `json:"files"`
}

func (v modrinthVersion) fits(m *modrinth, t target) bool {
	return slices.ContainsFunc(m.loaders(t), func(l string) bool { return slices.Contains(v.Loaders, l) }) &&
		(t.Version == "" || slices.Contains(v.GameVersions, t.Version))
}

// convert leaves the names of dependencies to nameNeeds. It reports false if
// there is no file of the right type.
func (m *modrinth) convert(t target, v modrinthVersion, byVersion map[string]string) (release, bool) {
	r := release{ID: v.ID, Name: v.Number, Channel: v.Type, Published: v.Published}
	if r.Channel != "release" && r.Channel != "beta" {
		r.Channel = "alpha"
	}
	at := slices.IndexFunc(v.Files, func(f modrinthFile) bool { return f.Primary })
	at = max(at, 0) // none is marked, so the first one counts
	if at >= len(v.Files) || !t.accepts(v.Files[at].FileName) {
		return r, false
	}
	f := v.Files[at]
	r.FileName, r.URL, r.Size, r.SHA1 = f.FileName, f.URL, f.Size, f.Hashes.SHA1
	if r.Hash, r.HashKind = f.Hashes.SHA512, "sha512"; r.Hash == "" {
		r.Hash, r.HashKind = f.Hashes.SHA1, "sha1"
	}
	if !m.trustedText(f.URL) {
		r.ManualURL = m.page(v.ProjectID) + "/version/" + v.ID
	}
	for _, d := range v.Dependencies {
		n := need{Required: d.Type == "required"}
		if d.ProjectID != nil {
			n.ProjectID = *d.ProjectID
		} else if d.VersionID != nil {
			n.ProjectID = byVersion[*d.VersionID]
		}
		if n.Name = n.ProjectID; n.Name == "" && d.FileName != nil {
			n.Name = *d.FileName
		}
		switch {
		case n.Name == "":
		case d.Type == "incompatible" && n.ProjectID != "" && d.VersionID == nil:
			r.Conflicts = append(r.Conflicts, n.ProjectID)
		case d.Type == "required" || d.Type == "optional":
			r.Needs = append(r.Needs, n)
		}
	}
	return r, true
}

// convertAll also looks up what the dependencies are called.
func (m *modrinth) convertAll(ctx context.Context, t target, in []modrinthVersion) ([]release, error) {
	var ids []string
	for _, v := range in {
		for _, d := range v.Dependencies {
			if d.ProjectID == nil && d.VersionID != nil && modrinthID.MatchString(*d.VersionID) {
				ids = append(ids, *d.VersionID)
			}
		}
	}
	byVersion := map[string]string{}
	for part := range slices.Chunk(unique(ids), 100) {
		var found []modrinthVersion
		if err := m.call(ctx, m.base+"/versions?"+url.Values{"ids": {list(part...)}}.Encode(), "", nil, &found); err != nil {
			return nil, err
		}
		for _, v := range found {
			byVersion[v.ID] = v.ProjectID
		}
	}
	out := []release{}
	for _, v := range in {
		if r, ok := m.convert(t, v, byVersion); ok {
			out = append(out, r)
		}
	}
	return out, nameNeeds(ctx, m, "", out)
}

func unique(ids []string) []string {
	slices.Sort(ids)
	return slices.Compact(ids)
}

// nameNeeds fills in the names of required and optional projects.
func nameNeeds(ctx context.Context, s source, key string, list []release) error {
	var ids []string
	for _, r := range list {
		for _, n := range r.Needs {
			if n.ProjectID != "" {
				ids = append(ids, n.ProjectID)
			}
		}
	}
	if len(ids) == 0 {
		return nil
	}
	known, err := s.projects(ctx, key, unique(ids))
	if err != nil {
		return err
	}
	for _, r := range list {
		for i, n := range r.Needs {
			if p, ok := known[n.ProjectID]; ok {
				r.Needs[i].Name = p.Name
			}
		}
	}
	return nil
}

var modrinthID = regexp.MustCompile(`^[0-9A-Za-z]{8}$`)

func (m *modrinth) releases(ctx context.Context, t target, _, projectID string) ([]release, error) {
	if !modrinthID.MatchString(projectID) {
		return nil, m.notFound()
	}
	q := url.Values{"loaders": {list(m.loaders(t)...)}, "include_changelog": {"false"}}
	if t.Version != "" {
		q.Set("game_versions", list(t.Version))
	}
	var in []modrinthVersion
	if err := m.call(ctx, m.base+"/project/"+projectID+"/version?"+q.Encode(), "", nil, &in); err != nil {
		return nil, err
	}
	in = slices.DeleteFunc(in, func(v modrinthVersion) bool { return !v.fits(m, t) })
	out, err := m.convertAll(ctx, t, in)
	newestFirst(out)
	return out, err
}

func (m *modrinth) release(ctx context.Context, t target, _, projectID, versionID string) (p project, r release, fits bool, err error) {
	if !modrinthID.MatchString(projectID) || !modrinthID.MatchString(versionID) {
		return p, r, false, m.notFound()
	}
	var v modrinthVersion
	if err := m.call(ctx, m.base+"/version/"+versionID, "", nil, &v); err != nil {
		return p, r, false, err
	}
	if v.ProjectID != projectID {
		return p, r, false, m.notFound()
	}
	known, err := m.projects(ctx, "", []string{projectID})
	if err != nil {
		return p, r, false, err
	}
	all, err := m.convertAll(ctx, t, []modrinthVersion{v})
	if err != nil || len(all) == 0 {
		return known[projectID], r, false, err
	}
	return known[projectID], all[0], v.fits(m, t), nil
}

func (m *modrinth) projects(ctx context.Context, _ string, ids []string) (map[string]project, error) {
	out := map[string]project{}
	for part := range slices.Chunk(ids, 100) {
		var in []struct {
			ID        string    `json:"id"`
			Title     string    `json:"title"`
			Summary   string    `json:"description"`
			Downloads int64     `json:"downloads"`
			Updated   time.Time `json:"updated"`
			Icon      string    `json:"icon_url"`
		}
		if err := m.call(ctx, m.base+"/projects?"+url.Values{"ids": {list(part...)}}.Encode(), "", nil, &in); err != nil {
			return nil, err
		}
		for _, p := range in {
			out[p.ID] = project{p.ID, p.Title, p.Summary, m.page(p.ID), p.Downloads, p.Updated, m.picture(p.Icon), players{}}
		}
	}
	return out, nil
}

func (m *modrinth) news(ctx context.Context, t target, _ string, items []item) (map[string]news, error) {
	return newsFromReleases(ctx, m, t, items)
}

// releaseByID returns the file of a version, without its dependencies.
func (m *modrinth) releaseByID(ctx context.Context, id string) (release, error) {
	var v modrinthVersion
	if err := m.call(ctx, m.base+"/version/"+id, "", nil, &v); err != nil {
		return release{}, err
	}
	r, ok := m.convert(target{}, v, nil)
	if !ok {
		return r, m.notFound()
	}
	return r, nil
}
