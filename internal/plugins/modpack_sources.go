package plugins

import (
	"cmp"
	"context"
	"encoding/json"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"craftmatrix/internal/platform/httpapi"
)

// modpackSource is a site with modpacks. Its errors may be shown to people.
type modpackSource interface {
	site() *web
	// searchPacks works like search. version may be empty.
	searchPacks(ctx context.Context, key, version string, f query, offset int) (list []project, more bool, err error)
	// packReleases returns the versions of a pack, newest first.
	packReleases(ctx context.Context, key, projectID string) ([]packRelease, error)
	packRelease(ctx context.Context, key, projectID, versionID string) (project, packRelease, error)
	// describePack fills in what the site knows about the mods of a pack.
	describePack(ctx context.Context, key string, p *pack) error
}

func (s *Service) packSource(name string) modpackSource {
	if name == "curseforge" {
		return s.curseforge
	}
	return s.modrinth
}

// packRelease is one version of a modpack. Its file is the pack.
type packRelease struct {
	release
	Loader    string // as people know it, or empty if the source does not say
	Minecraft string // the newest one if there are several
}

// loaderNames are those that a pack can be made for. The first three run here.
var loaderNames = []string{"Fabric", "Forge", "NeoForge", "Quilt"}

// describeTarget finds the loader and version among the tags of a release.
func (r *packRelease) describeTarget(tags []string) {
	for _, l := range slices.Backward(loaderNames) {
		if slices.ContainsFunc(tags, func(t string) bool { return strings.EqualFold(t, l) }) {
			r.Loader = l
		}
	}
	for _, t := range tags {
		if gameVersion.MatchString(t) && (r.Minecraft == "" || compareVersions(t, r.Minecraft) > 0) {
			r.Minecraft = t
		}
	}
}

// problem says why a release cannot run here.
func (r packRelease) problem() *string {
	switch {
	case r.Loader != "" && !runs(r.Loader):
		return new("loader")
	case r.Loader != "" && r.Minecraft != "" && tooOld(strings.ToLower(r.Loader), r.Minecraft):
		return new("too_old")
	}
	return nil
}

func runs(loader string) bool { return slices.Contains(loaderNames[:3], loader) }

// newPackFiles makes the clients for the files of modpacks. The authors of
// packs on Modrinth may only link to these other sites.
func newPackFiles(agent string) map[string]*web {
	return map[string]*web{
		"modrinth":   newWeb("Modrinth", agent, 20, 40, false, "cdn.modrinth.com", "github.com", "githubusercontent.com", "gitlab.com"),
		"curseforge": newWeb("CurseForge", agent, 8, 16, false, "forgecdn.net", "api.curseforge.com"),
	}
}

// ---------------------------------------------------------------- Modrinth

// loaderFacet finds what is made for a loader that runs here.
var loaderFacet = []string{"categories:fabric", "categories:forge", "categories:neoforge"}

func (m *modrinth) searchPacks(ctx context.Context, _, version string, f query, offset int) ([]project, bool, error) {
	facets := [][]string{{"project_type:modpack"}, loaderFacet, {"environment!=client_only"}, {"environment!=singleplayer_only"}}
	if version != "" {
		facets = append(facets, []string{"versions:" + version})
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
	var out []project
	for _, h := range in.Hits {
		out = append(out, project{h.ID, h.Title, h.Description, m.packPage(h.ID), h.Downloads, h.Updated, m.picture(h.Icon), playersOf("modpack", h.Environment, h.Tags)})
		if !out[len(out)-1].matches("modpack", f.Players) {
			out[len(out)-1].ID = "" // still counts for the place of the next page
		}
	}
	return out, len(in.Hits) > 0 && offset+len(in.Hits) < in.Total, err
}

// searchServers finds the servers that people list on Modrinth. Each names the
// modpack that players need, which is what a new server is made from. A result
// without an id has none, and only keeps the place. Only version 3 of the API
// says which pack it is, and Modrinth may still change that version.
func (m *modrinth) searchServers(ctx context.Context, version string, f query, offset int) ([]project, bool, error) {
	facets := [][]string{{"project_types:minecraft_java_server"}, loaderFacet}
	if version != "" {
		facets = append(facets, []string{"game_versions:" + version})
	}
	facets, err := f.narrow(facets)
	if err != nil {
		return nil, false, err
	}
	b, _ := json.Marshal(facets)
	var in struct {
		Hits []struct {
			ID        string    `json:"project_id"`
			Name      string    `json:"name"`
			Summary   string    `json:"summary"`
			Downloads int64     `json:"downloads"`
			Updated   time.Time `json:"date_modified"`
			Icon      string    `json:"icon_url"`
			Tags      []string  `json:"categories"`
			Server    struct {
				Content struct {
					Kind      string `json:"kind"`
					ProjectID string `json:"project_id"`
				} `json:"content"`
			} `json:"minecraft_java_server"`
		} `json:"hits"`
		Total int `json:"total_hits"`
	}
	err = m.call(ctx, strings.TrimSuffix(m.base, "/v2")+"/v3/search?"+url.Values{"query": {f.Text}, "index": {f.Sort}, "facets": {string(b)}, "offset": {strconv.Itoa(offset)},
		"limit": {strconv.Itoa(pageSize)}}.Encode(), "", nil, &in)
	var out []project
	for _, h := range in.Hits {
		p := project{Name: h.Name, Summary: h.Summary, URL: m.page(h.ID), Downloads: h.Downloads, Updated: h.Updated, Picture: m.picture(h.Icon), Players: playersOf("modpack", []string{"client_and_server"}, h.Tags)}
		if h.Server.Content.Kind == "modpack" {
			p.ID = h.Server.Content.ProjectID
		}
		out = append(out, p)
	}
	return out, len(in.Hits) > 0 && offset+len(in.Hits) < in.Total, err
}

func (m *modrinth) packPage(id string) string { return "https://modrinth.com/modpack/" + id }

// convertPack reports false if the version is not a pack.
func (m *modrinth) convertPack(v modrinthVersion) (packRelease, bool) {
	r := packRelease{release: release{ID: v.ID, Name: v.Number, Channel: v.Type, Published: v.Published}}
	if r.Channel != "release" && r.Channel != "beta" {
		r.Channel = "alpha"
	}
	r.describeTarget(slices.Concat(v.Loaders, v.GameVersions))
	// Others can be there too, such as a copy for servers.
	files := slices.DeleteFunc(slices.Clone(v.Files), func(f modrinthFile) bool { return !strings.HasSuffix(strings.ToLower(f.FileName), ".mrpack") })
	if len(files) == 0 {
		return r, false
	}
	f := files[max(slices.IndexFunc(files, func(f modrinthFile) bool { return f.Primary }), 0)]
	r.FileName, r.URL, r.Size, r.Hash, r.HashKind = f.FileName, f.URL, f.Size, f.Hashes.SHA512, "sha512"
	return r, true
}

func (m *modrinth) packReleases(ctx context.Context, _, projectID string) ([]packRelease, error) {
	if !modrinthID.MatchString(projectID) {
		return nil, m.notFound()
	}
	var in []modrinthVersion
	if err := m.call(ctx, m.base+"/project/"+projectID+"/version?include_changelog=false", "", nil, &in); err != nil {
		return nil, err
	}
	var out []packRelease
	for _, v := range in {
		if r, ok := m.convertPack(v); ok {
			out = append(out, r)
		}
	}
	return out, nil
}

func (m *modrinth) packRelease(ctx context.Context, _, projectID, versionID string) (project, packRelease, error) {
	var none packRelease
	if !modrinthID.MatchString(projectID) || !modrinthID.MatchString(versionID) {
		return project{}, none, m.notFound()
	}
	var v modrinthVersion
	if err := m.call(ctx, m.base+"/version/"+versionID, "", nil, &v); err != nil {
		return project{}, none, err
	}
	r, ok := m.convertPack(v)
	if !ok || v.ProjectID != projectID {
		return project{}, none, m.notFound()
	}
	known, err := m.projects(ctx, "", []string{projectID})
	p := known[projectID]
	p.URL = m.packPage(projectID)
	return p, r, err
}

// modSides is what Modrinth knows about a mod.
type modSides struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Server string `json:"server_side"`
}

func (m *modrinth) sides(ctx context.Context, ids []string) (map[string]modSides, error) {
	out := map[string]modSides{}
	for part := range slices.Chunk(unique(ids), 100) {
		var in []modSides
		if err := m.call(ctx, m.base+"/projects?"+url.Values{"ids": {list(part...)}}.Encode(), "", nil, &in); err != nil {
			return nil, err
		}
		for _, x := range in {
			out[x.ID] = x
		}
	}
	return out, nil
}

func (m *modrinth) describePack(ctx context.Context, _ string, p *pack) error {
	var versions, projects []string
	for _, f := range p.mods {
		if f.Source == "modrinth" {
			versions, projects = append(versions, f.VersionID), append(projects, f.ProjectID)
		}
	}
	about := map[string]modrinthVersion{}
	for part := range slices.Chunk(unique(versions), 100) {
		var in []modrinthVersion
		if err := m.call(ctx, m.base+"/versions?"+url.Values{"ids": {list(part...)}, "include_changelog": {"false"}}.Encode(), "", nil, &in); err != nil {
			return err
		}
		for _, v := range in {
			about[v.ID] = v
		}
	}
	known, err := m.sides(ctx, projects)
	if err != nil {
		return err
	}
	for i := range p.mods {
		f := &p.mods[i]
		if f.Source != "modrinth" {
			continue
		}
		f.ProjectName, f.URL = null(known[f.ProjectID].Title), null(m.page(f.ProjectID))
		f.clientOnly = f.clientOnly || known[f.ProjectID].Server == "unsupported"
		v := about[f.VersionID]
		f.VersionName = null(v.Number)
		for _, d := range v.Dependencies {
			if d.Type == "required" && d.ProjectID != nil {
				f.Requires = append(f.Requires, ref("modrinth", *d.ProjectID))
			}
		}
	}
	return m.recognize(ctx, p)
}

// recognize marks mods that did not come from Modrinth as client-only if the
// same file is there and says so.
func (m *modrinth) recognize(ctx context.Context, p *pack) error {
	var sums []string
	for _, f := range p.mods {
		if f.Source != "modrinth" && f.sha1 != "" {
			sums = append(sums, f.sha1)
		}
	}
	if len(sums) == 0 {
		return nil
	}
	found := map[string]modrinthVersion{}
	for part := range slices.Chunk(unique(sums), 200) {
		in := map[string]modrinthVersion{}
		if err := m.call(ctx, m.base+"/version_files", "", obj{"hashes": part, "algorithm": "sha1"}, &in); err != nil {
			return err
		}
		for sha, v := range in {
			found[sha] = v
		}
	}
	var ids []string
	for _, v := range found {
		ids = append(ids, v.ProjectID)
	}
	known, err := m.sides(ctx, ids)
	if err != nil {
		return err
	}
	for i := range p.mods {
		f := &p.mods[i]
		if v, ok := found[f.sha1]; ok && f.Source != "modrinth" && known[v.ProjectID].Server == "unsupported" {
			f.clientOnly = true
		}
	}
	return nil
}

// ---------------------------------------------------------------- CurseForge

const cursePacks = 4471

func (c *curseforge) searchPacks(ctx context.Context, key, version string, f query, offset int) ([]project, bool, error) {
	q := url.Values{}
	if version != "" {
		// The site filters by loader only together with a version.
		q.Set("gameVersion", version)
		q.Set("modLoaderTypes", "[1,4,6]")
	}
	list, more, err := c.find(ctx, key, "modpack", f, offset, q)
	var out []project
	for _, m := range list {
		out = append(out, c.convertMod(m))
		if len(m.Latest) == 0 {
			continue
		}
		other := true // made for other loaders only
		for _, l := range m.Latest {
			other = other && l.Loader != nil && *l.Loader > 1 && *l.Loader != curseLoaders["fabric"] && *l.Loader != curseLoaders["neoforge"]
		}
		if other {
			out[len(out)-1].ID = "" // still counts for the place of the next page
		}
	}
	return out, more, err
}

func (c *curseforge) convertPack(f curseFile, page string) packRelease {
	r := packRelease{release: release{ID: strconv.FormatInt(f.ID, 10), Name: cmp.Or(f.Name, f.FileName), Published: f.Date, FileName: f.FileName, Size: f.Size,
		Channel: map[int]string{1: "release", 2: "beta"}[f.Type]}}
	r.Channel = cmp.Or(r.Channel, "alpha")
	r.describeTarget(f.GameVersions)
	c.fill(&r.release, f, page)
	return r
}

// fill sets where a file comes from.
func (c *curseforge) fill(r *release, f curseFile, page string) {
	for _, h := range f.Hashes {
		if h.Algo == 1 {
			r.Hash, r.HashKind = strings.ToLower(h.Value), "sha1"
		} else if h.Algo == 2 && r.Hash == "" {
			r.Hash, r.HashKind = strings.ToLower(h.Value), "md5"
		}
	}
	if f.URL != nil && c.trustedText(*f.URL) {
		r.URL = *f.URL
	} else {
		r.ManualURL = page + "/files/" + strconv.FormatInt(f.ID, 10)
	}
}

// packProject returns a project if it is a modpack.
func (c *curseforge) packProject(ctx context.Context, key, id string) (project, error) {
	known, err := c.mods(ctx, key, []string{id})
	if err != nil {
		return project{}, err
	}
	m, ok := known[id]
	if !ok || m.Class != nil && *m.Class != cursePacks {
		return project{}, c.notFound()
	}
	return c.convertMod(m), nil
}

func (c *curseforge) packReleases(ctx context.Context, key, projectID string) ([]packRelease, error) {
	p, err := c.packProject(ctx, key, projectID)
	if err != nil {
		return nil, err
	}
	var in struct {
		Data []curseFile `json:"data"`
	}
	if err := c.call(ctx, c.base+"/mods/"+projectID+"/files?pageSize=50", key, nil, &in); err != nil {
		return nil, err
	}
	var out []packRelease
	for _, f := range in.Data {
		if f.Available && strings.HasSuffix(strings.ToLower(f.FileName), ".zip") {
			out = append(out, c.convertPack(f, p.URL))
		}
	}
	return out, nil
}

func (c *curseforge) packRelease(ctx context.Context, key, projectID, versionID string) (project, packRelease, error) {
	var none packRelease
	if !number.MatchString(projectID) || !number.MatchString(versionID) {
		return project{}, none, c.notFound()
	}
	p, err := c.packProject(ctx, key, projectID)
	if err != nil {
		return p, none, err
	}
	var in struct {
		Data curseFile `json:"data"`
	}
	if err := c.call(ctx, c.base+"/mods/"+projectID+"/files/"+versionID, key, nil, &in); err != nil {
		return p, none, err
	}
	return p, c.convertPack(in.Data, p.URL), nil
}

func (c *curseforge) describePack(ctx context.Context, key string, p *pack) error {
	var projects []string
	files, about := []int64{}, map[string]curseFile{}
	for _, f := range p.mods {
		if f.Source == "curseforge" {
			id, _ := strconv.ParseInt(f.VersionID, 10, 64)
			files, projects = append(files, id), append(projects, f.ProjectID)
		}
	}
	known := map[string]curseMod{}
	for part := range slices.Chunk(files, 200) {
		var in struct {
			Data []curseFile `json:"data"`
		}
		if err := c.call(ctx, c.base+"/mods/files", key, obj{"fileIds": part}, &in); err != nil {
			return err
		}
		for _, f := range in.Data {
			about[strconv.FormatInt(f.ID, 10)] = f
		}
	}
	for part := range slices.Chunk(projects, 200) {
		found, err := c.mods(ctx, key, part)
		if err != nil {
			return err
		}
		for id, m := range found {
			known[id] = m
		}
	}
	mods := p.mods[:0]
	for _, f := range p.mods {
		if f.Source != "curseforge" {
			mods = append(mods, f)
			continue
		}
		m, found := known[f.ProjectID]
		if found && m.Class != nil && *m.Class != curseMods {
			continue // resource packs, shaders and worlds
		}
		page := "https://www.curseforge.com/projects/" + f.ProjectID
		if found {
			about := c.convertMod(m)
			page = about.URL
			f.name, f.page = about.Name, about.URL
		}
		file, found := about[f.VersionID]
		if !found || !isJar(file.FileName) && file.FileName != "" {
			if found {
				continue // a data pack that is listed with the mods
			}
			// Its author has taken it back, but somebody may still have it.
			f.name, f.from.ManualURL = cmp.Or(f.name, "Project "+f.ProjectID), page+"/files/"+f.VersionID
			f.FileName = f.ProjectID + "-" + f.VersionID + ".jar"
			mods = append(mods, f)
			continue
		}
		f.FileName, f.Size, f.from.FileName, f.from.Size = jarName(file.FileName, ""), file.Size, file.FileName, file.Size
		c.fill(&f.from, file, page)
		if !file.Available {
			f.from.ManualURL = page + "/files/" + f.VersionID
		}
		if f.from.HashKind == "sha1" {
			f.sha1 = f.from.Hash
		}
		tag := func(name string) bool { return slices.Contains(file.GameVersions, name) }
		f.clientOnly = tag("Client") && !tag("Server")
		for _, d := range file.Needs {
			if d.Relation == 3 {
				f.Requires = append(f.Requires, ref("curseforge", strconv.FormatInt(d.ModID, 10)))
			}
		}
		mods = append(mods, f)
	}
	p.mods = mods
	return nil
}

func unsupportedPack(why string) error { return httpapi.Conflict("unsupported_software", why) }
