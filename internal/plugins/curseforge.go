package plugins

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"craftmatrix/internal/platform/httpapi"
	"craftmatrix/internal/plugins/categories"
)

// curseforge uses https://docs.curseforge.com/rest-api/. Its terms forbid
// saving or caching answers, so every one is fetched again, and only ids and
// file details of installed plugins are stored.
type curseforge struct {
	*web
	base string
}

// CurseForge has a quota that it does not publish. Files come from
// edge.forgecdn.net and mediafilez.forgecdn.net, which also want the key.
func newCurseForge(agent string) *curseforge {
	return &curseforge{newWeb("CurseForge", agent, 2, 10, false, "forgecdn.net", "api.curseforge.com").withPictures("media.forgecdn.net"), "https://api.curseforge.com/v1"}
}

const (
	curseMinecraft = 432
	cursePlugins   = 5 // class of Bukkit plugins
	curseMods      = 6
	curseResources = 12
	curseDataPacks = 6945
	curseMaxIndex  = 10_000
)

var curseLoaders = map[string]int{"forge": 1, "fabric": 4, "neoforge": 6}

func (c *curseforge) site() *web             { return c.web }
func (c *curseforge) supports(t target) bool { return t.Software != "velocity" }

// curseClasses are the ids of the classes that were seen. The others are looked
// up by what CurseForge calls them.
var curseClasses = map[string]int{anyPlugin: cursePlugins, anyMod: curseMods, resourcePack: curseResources, dataPack: curseDataPacks,
	"modpack": cursePacks, "world": curseWorlds, "addon": curseAddons}

// cleanKey undoes what people do to a key for a shell or a Compose file: quotes
// around it, and dollar signs that are doubled or have a backslash. No key has
// any of these itself.
func cleanKey(key string) string {
	key = strings.Trim(strings.TrimSpace(key), "\"'` ")
	return strings.NewReplacer("$$", "$", `\$`, "$").Replace(key)
}

// keyLength is that of a bcrypt hash, which every known key is.
const keyLength = 60

// keyAdvice says what is probably wrong with a key that CurseForge refuses. It
// does not repeat any of it.
func keyAdvice(key string) string {
	switch {
	case !strings.HasPrefix(key, "$2"):
		return "Its keys usually start with $2a$10$, and this one does not. Copy all of it again. A token from the site for authors is only for uploads and does not work here"
	case len(key) != keyLength:
		return fmt.Sprintf("Its keys usually have %d characters, and this one has %d. A double-click selects only a part, so copy all of it again", keyLength, len(key))
	}
	return "It looks complete, so it may have been replaced or turned off. Check with CurseForge that it is still the current one"
}

// checkKey tries a key that is not saved yet, with a search. CurseForge can
// accept a key for its list of games and still refuse every search with it, so
// the list of games only tells the two apart.
func (c *curseforge) checkKey(ctx context.Context, key string) error {
	_, _, err := c.find(ctx, key, anyPlugin, query{Sort: byDownloads}, 0, url.Values{"pageSize": {"1"}})
	var e *httpapi.Error
	if !errors.As(err, &e) || e.Code != "source_key_rejected" {
		return err
	}
	var any struct{}
	if c.call(ctx, c.base+"/games", key, nil, &any) == nil {
		return httpapi.Conflict(e.Code, "CurseForge knows this API key, but refuses to search with it. You copied it correctly. Keys made in its console for game studios may not search, so apply to CurseForge for a key with the link above")
	}
	return httpapi.Conflict(e.Code, "CurseForge does not accept this API key. "+keyAdvice(key))
}

type curseLatest struct {
	GameVersion string `json:"gameVersion"`
	FileID      int64  `json:"fileId"`
	FileName    string `json:"filename"`
	Type        int    `json:"releaseType"`
	Loader      *int   `json:"modLoader"`
}

type curseMod struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	Summary   string    `json:"summary"`
	Class     *int      `json:"classId"`
	Downloads int64     `json:"downloadCount"`
	Updated   time.Time `json:"dateModified"`
	Logo      struct {
		Thumbnail string `json:"thumbnailUrl"`
	} `json:"logo"`
	Links struct {
		Website string `json:"websiteUrl"`
	} `json:"links"`
	Latest     []curseLatest `json:"latestFilesIndexes"`
	Categories []struct {
		Slug string `json:"slug"`
	} `json:"categories"`
}

func (c *curseforge) convertMod(m curseMod) project {
	id := strconv.FormatInt(m.ID, 10)
	return project{id, m.Name, m.Summary, link(m.Links.Website, "https://www.curseforge.com/projects/"+id), m.Downloads, m.Updated, c.picture(m.Logo.Thumbnail), c.players(m)}
}

// players returns what is certain. The API only says which files are for
// servers, but not if players need a mod too.
func (c *curseforge) players(m curseMod) (p players) {
	for _, l := range loaderTag {
		if slices.ContainsFunc(m.Latest, func(f curseLatest) bool { return f.Loader != nil && *f.Loader == curseLoaders[l[0]] }) {
			p.Loaders = append(p.Loaders, l[1])
		}
	}
	for _, x := range m.Categories {
		switch x.Slug {
		case "modded-world": // of worlds
			p.Needs = needRequired
		case "mod-support": // of resource packs and data packs
			p.Needs = needOptional
		}
	}
	return p
}

type curseFile struct {
	ID        int64     `json:"id"`
	ModID     int64     `json:"modId"`
	Available bool      `json:"isAvailable"`
	Name      string    `json:"displayName"`
	FileName  string    `json:"fileName"`
	Type      int       `json:"releaseType"`
	Date      time.Time `json:"fileDate"`
	Size      int64     `json:"fileLength"`
	URL       *string   `json:"downloadUrl"`
	Hashes    []struct {
		Value string `json:"value"`
		Algo  int    `json:"algo"`
	} `json:"hashes"`
	GameVersions []string `json:"gameVersions"` // also names loaders and sides
	Needs        []struct {
		ModID    int64 `json:"modId"`
		Relation int   `json:"relationType"`
	} `json:"dependencies"`
}

func (f curseFile) fits(t target) bool {
	has := func(name string) bool {
		return slices.ContainsFunc(f.GameVersions, func(v string) bool { return strings.EqualFold(v, name) })
	}
	if !f.Available || !has(t.Version) || !t.pack() && has("Client") && !has("Server") {
		return false
	}
	// Old files name no loader. They are for Forge, which was the only one.
	return !t.mods() || has(t.Software) || t.alsoForge() && has("Forge") || t.Software == "forge" && !has("Fabric") && !has("NeoForge") && !has("Quilt")
}

func (c *curseforge) convert(t target, f curseFile, page string) (release, bool) {
	r := release{ID: strconv.FormatInt(f.ID, 10), Name: cmp.Or(f.Name, f.FileName), Published: f.Date, FileName: f.FileName, Size: f.Size}
	if !t.accepts(f.FileName) {
		return r, false
	}
	switch f.Type {
	case 1:
		r.Channel = "release"
	case 2:
		r.Channel = "beta"
	default:
		r.Channel = "alpha"
	}
	for _, h := range f.Hashes {
		if h.Algo == 1 {
			r.Hash, r.HashKind = h.Value, "sha1"
		} else if h.Algo == 2 && r.Hash == "" {
			r.Hash, r.HashKind = h.Value, "md5"
		}
	}
	// Authors can forbid other tools to download, and then there is no address.
	if f.URL != nil && c.trustedText(*f.URL) {
		r.URL = *f.URL
	} else {
		r.ManualURL = page + "/files/" + r.ID
	}
	for _, d := range f.Needs {
		id := strconv.FormatInt(d.ModID, 10)
		switch d.Relation {
		case 2, 3:
			r.Needs = append(r.Needs, need{ProjectID: id, Name: id, Required: d.Relation == 3})
		case 5:
			r.Conflicts = append(r.Conflicts, id)
		}
	}
	return r, true
}

// The default order ignores the text, so popularity stands in for relevance.
var curseSort = map[string]string{byRelevance: "2", byUpdated: "3", byDownloads: "6"}

// categoryIDs finds categories by what they are called in addresses. Only the
// API knows their ids, and its answers may not be kept. only narrows them down.
func (c *curseforge) categoryIDs(ctx context.Context, key, game string, slugs []string, only url.Values) ([]int64, error) {
	var in struct {
		Data []struct {
			ID   int64  `json:"id"`
			Slug string `json:"slug"`
		} `json:"data"`
	}
	only.Set("gameId", game)
	if err := c.call(ctx, c.base+"/categories?"+only.Encode(), key, nil, &in); err != nil {
		return nil, err
	}
	var ids []int64
	for _, x := range in.Data {
		if slices.Contains(slugs, x.Slug) {
			ids = append(ids, x.ID)
		}
	}
	if len(ids) == 0 {
		return nil, errNoCategory
	}
	return ids, nil
}

func (c *curseforge) search(ctx context.Context, t target, key string, f query, offset int) ([]project, bool, error) {
	more := url.Values{}
	if t.Version != "" {
		more.Set("gameVersion", t.Version)
	}
	c.loader(more, t)
	list, another, err := c.find(ctx, key, t.kind(), f, offset, more)
	var out []project
	for _, m := range list {
		out = append(out, c.convertMod(m))
	}
	return out, another, err
}

// find returns one page of a kind of content, and whether another follows.
func (c *curseforge) find(ctx context.Context, key, kind string, f query, offset int, more url.Values) ([]curseMod, bool, error) {
	if offset+pageSize > curseMaxIndex {
		return nil, false, nil
	}
	if f.Players == needNothing && usual(kind) != needNothing {
		return nil, false, errNoPlayers
	}
	slugs, err := f.slugs("curseforge")
	if err != nil {
		return nil, false, err
	}
	about, ok := categories.ClassOf(kind)
	if !ok {
		return nil, false, c.notFound()
	}
	game := strconv.Itoa(curseMinecraft)
	if about.Bedrock {
		game = curseBedrock
	}
	class := curseClasses[kind]
	if class == 0 {
		ids, err := c.categoryIDs(ctx, key, game, []string{about.Slug}, url.Values{"classesOnly": {"true"}})
		if err != nil {
			return nil, false, err
		}
		class = int(ids[0])
	}
	q := url.Values{"gameId": {game}, "classId": {strconv.Itoa(class)},
		"sortField": {curseSort[f.Sort]}, "sortOrder": {"desc"}, "index": {strconv.Itoa(offset)}, "pageSize": {strconv.Itoa(pageSize)}}
	if len(slugs) > 0 {
		ids, err := c.categoryIDs(ctx, key, game, slugs, url.Values{"classId": {strconv.Itoa(class)}})
		if err != nil {
			return nil, false, err
		}
		b, _ := json.Marshal(ids)
		q.Set("categoryIds", string(b))
	}
	if f.Text != "" {
		q.Set("searchFilter", f.Text)
	}
	maps.Copy(q, more)
	var in struct {
		Data       []curseMod `json:"data"`
		Pagination struct {
			Total int `json:"totalCount"`
		} `json:"pagination"`
	}
	if err := c.call(ctx, c.base+"/mods/search?"+q.Encode(), key, nil, &in); err != nil {
		return nil, false, err
	}
	next := offset + len(in.Data)
	return in.Data, len(in.Data) > 0 && next < in.Pagination.Total && next+pageSize <= curseMaxIndex, nil
}

func (c *curseforge) loader(q url.Values, t target) {
	if t.alsoForge() {
		q.Set("modLoaderTypes", "[1,6]")
	} else if n := curseLoaders[t.Software]; n > 0 {
		q.Set("modLoaderType", strconv.Itoa(n))
	} else if t.Software == anyMod {
		q.Set("modLoaderTypes", "[1,4,6]")
	}
}

func (c *curseforge) mods(ctx context.Context, key string, ids []string) (map[string]curseMod, error) {
	numbers := []int64{}
	for _, id := range ids {
		if number.MatchString(id) {
			n, _ := strconv.ParseInt(id, 10, 64)
			numbers = append(numbers, n)
		}
	}
	out := map[string]curseMod{}
	if len(numbers) == 0 {
		return out, nil
	}
	var in struct {
		Data []curseMod `json:"data"`
	}
	if err := c.call(ctx, c.base+"/mods", key, obj{"modIds": numbers, "filterPcOnly": false}, &in); err != nil {
		return nil, err
	}
	for _, m := range in.Data {
		out[strconv.FormatInt(m.ID, 10)] = m
	}
	return out, nil
}

func (c *curseforge) projects(ctx context.Context, key string, ids []string) (map[string]project, error) {
	found, err := c.mods(ctx, key, ids)
	out := map[string]project{}
	for id, m := range found {
		out[id] = c.convertMod(m)
	}
	return out, err
}

// describe turns files into releases. One request finds the project and the
// names of all dependencies.
func (c *curseforge) describe(ctx context.Context, t target, key, projectID string, files []curseFile) (project, []release, error) {
	ids := []string{projectID}
	for _, f := range files {
		for _, d := range f.Needs {
			ids = append(ids, strconv.FormatInt(d.ModID, 10))
		}
	}
	known, err := c.mods(ctx, key, unique(ids))
	if err != nil {
		return project{}, nil, err
	}
	m, ok := known[projectID]
	if !ok {
		return project{}, nil, c.notFound()
	}
	p, out := c.convertMod(m), []release{}
	if m.Class != nil && *m.Class != curseClasses[t.kind()] {
		return p, out, nil // a modpack, or a mod for a Paper server
	}
	for _, f := range files {
		r, ok := c.convert(t, f, p.URL)
		if !ok {
			continue
		}
		for i, n := range r.Needs {
			if d, ok := known[n.ProjectID]; ok {
				r.Needs[i].Name = d.Name
			}
		}
		out = append(out, r)
	}
	return p, out, nil
}

func (c *curseforge) releases(ctx context.Context, t target, key, projectID string) ([]release, error) {
	if !number.MatchString(projectID) {
		return nil, c.notFound()
	}
	q := url.Values{"gameVersion": {t.Version}, "pageSize": {"50"}}
	c.loader(q, t)
	var in struct {
		Data []curseFile `json:"data"`
	}
	if err := c.call(ctx, c.base+"/mods/"+projectID+"/files?"+q.Encode(), key, nil, &in); err != nil {
		return nil, err
	}
	_, out, err := c.describe(ctx, t, key, projectID, slices.DeleteFunc(in.Data, func(f curseFile) bool { return !f.fits(t) }))
	newestFirst(out)
	return out, err
}

func (c *curseforge) release(ctx context.Context, t target, key, projectID, versionID string) (p project, r release, fits bool, err error) {
	if !number.MatchString(projectID) || !number.MatchString(versionID) {
		return p, r, false, c.notFound()
	}
	var in struct {
		Data curseFile `json:"data"`
	}
	if err := c.call(ctx, c.base+"/mods/"+projectID+"/files/"+versionID, key, nil, &in); err != nil {
		return p, r, false, err
	}
	p, list, err := c.describe(ctx, t, key, projectID, []curseFile{in.Data})
	if err != nil || len(list) == 0 {
		return p, r, false, err
	}
	return p, list[0], in.Data.fits(t), nil
}

// news needs two requests for any number of plugins.
func (c *curseforge) news(ctx context.Context, t target, key string, items []item) (map[string]news, error) {
	out := map[string]news{}
	var ids []string
	files := []int64{}
	for _, i := range items {
		ids = append(ids, i.ProjectID)
		if n, err := strconv.ParseInt(i.VersionID, 10, 64); err == nil {
			files = append(files, n)
		}
	}
	mods, err := c.mods(ctx, key, ids)
	if err != nil {
		return out, err
	}
	var in struct {
		Data []curseFile `json:"data"`
	}
	err = c.call(ctx, c.base+"/mods/files", key, obj{"fileIds": files}, &in)
	names := map[string]string{}
	for _, f := range in.Data {
		names[strconv.FormatInt(f.ID, 10)] = cmp.Or(f.Name, f.FileName)
	}
	for _, i := range items {
		m, ok := mods[i.ProjectID]
		if !ok {
			continue
		}
		p := c.convertMod(m)
		n := news{Name: p.Name, URL: p.URL, VersionName: names[i.VersionID]}
		newest, _ := strconv.ParseInt(i.VersionID, 10, 64) // file ids only go up
		for _, l := range m.Latest {
			fits := !t.mods() || l.Loader != nil && *l.Loader == curseLoaders[t.Software]
			if fits && l.GameVersion == t.Version && l.Type == 1 && l.FileID > newest {
				newest = l.FileID
				n.Update = &update{strconv.FormatInt(l.FileID, 10), l.FileName}
			}
		}
		out[i.ProjectID] = n
	}
	return out, err
}
