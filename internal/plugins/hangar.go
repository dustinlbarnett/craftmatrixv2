package plugins

import (
	"context"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// hangar uses https://hangar.papermc.io/api-docs, version 1. A project is
// known by its number, because its name can change. A version is known by its
// name, which cannot.
type hangar struct {
	*web
	base string
}

// Hangar limits requests without saying how many are allowed.
func newHangar(agent string) *hangar {
	return &hangar{newWeb("Hangar", agent, 2, 10, true, "hangar.papermc.io", "hangarcdn.papermc.io").withPictures("hangarcdn.papermc.io"), "https://hangar.papermc.io/api/v1"}
}

func (h *hangar) site() *web             { return h.web }
func (h *hangar) supports(t target) bool { return !t.mods() && !t.pack() }

func (h *hangar) platform(t target) string { return strings.ToUpper(t.Software) }

type hangarProject struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Namespace struct {
		Owner string `json:"owner"`
		Slug  string `json:"slug"`
	} `json:"namespace"`
	Description string    `json:"description"`
	Updated     time.Time `json:"lastUpdated"`
	Avatar      string    `json:"avatarUrl"`
	Stats       struct {
		Downloads int64 `json:"downloads"`
	} `json:"stats"`
}

func (h *hangar) convertProject(p hangarProject) project {
	return project{strconv.FormatInt(p.ID, 10), p.Name, p.Description,
		"https://hangar.papermc.io/" + url.PathEscape(p.Namespace.Owner) + "/" + url.PathEscape(p.Namespace.Slug), p.Stats.Downloads, p.Updated, h.picture(p.Avatar)}
}

// Performance has no counterpart on Hangar.
var hangarCategories = map[string]string{
	"admin": "admin_tools", "chat": "chat", "economy": "economy", "gameplay": "gameplay", "minigames": "games",
	"protection": "protection", "world": "world_management", "library": "dev_tools",
}

func (h *hangar) search(ctx context.Context, t target, _ string, f query, offset int) ([]project, bool, error) {
	q := url.Values{"query": {f.Text}, "limit": {strconv.Itoa(pageSize)}, "offset": {strconv.Itoa(offset)}}
	if t.Software != anyPlugin {
		q.Set("platform", h.platform(t))
	}
	if t.Version != "" {
		q.Set("version", t.Version)
	}
	if f.Category != "" {
		c := hangarCategories[f.Category]
		if c == "" {
			return nil, false, errNoCategory
		}
		q.Set("category", c)
	}
	if f.Sort != byRelevance {
		q.Set("sort", "-"+f.Sort)
		q.Set("prioritizeExactMatch", "false") // it would come first in any order
	}
	var in struct {
		Pagination struct {
			Count int `json:"count"`
		} `json:"pagination"`
		Result []hangarProject `json:"result"`
	}
	if err := h.call(ctx, h.base+"/projects?"+q.Encode(), "", nil, &in); err != nil {
		return nil, false, err
	}
	var out []project
	for _, p := range in.Result {
		out = append(out, h.convertProject(p))
	}
	return out, len(out) > 0 && offset+len(out) < in.Pagination.Count, nil
}

type hangarVersion struct {
	Name       string    `json:"name"`
	CreatedAt  time.Time `json:"createdAt"`
	Visibility string    `json:"visibility"`
	Channel    struct {
		Name  string   `json:"name"`
		Flags []string `json:"flags"`
	} `json:"channel"`
	Downloads map[string]struct {
		File *struct {
			Name   string `json:"name"`
			Size   int64  `json:"sizeBytes"`
			SHA256 string `json:"sha256Hash"`
		} `json:"fileInfo"`
		External *string `json:"externalUrl"`
		URL      *string `json:"downloadUrl"`
	} `json:"downloads"`
	Platforms map[string][]string `json:"platformDependencies"`
	Needs     map[string][]struct {
		Name      string  `json:"name"`
		ProjectID *int64  `json:"projectId"`
		Required  bool    `json:"required"`
		External  *string `json:"externalUrl"`
	} `json:"pluginDependencies"`
}

// channel guesses from what authors call their channels.
func (v hangarVersion) channel() string {
	name := strings.ToLower(v.Channel.Name)
	switch {
	case strings.Contains(name, "alpha"):
		return "alpha"
	case slices.Contains(v.Channel.Flags, "UNSTABLE"), strings.Contains(name, "beta"), strings.Contains(name, "snapshot"),
		strings.Contains(name, "dev"), strings.Contains(name, "experimental"):
		return "beta"
	}
	return "release"
}

// convert reports false if the version has no .jar file for the platform.
func (h *hangar) convert(v hangarVersion, projectID, page, platform string) (release, bool) {
	r := release{ID: v.Name, Name: v.Name, Channel: v.channel(), Published: v.CreatedAt}
	d, ok := v.Downloads[platform]
	switch {
	case !ok:
		return r, false
	case d.File != nil:
		if !isJar(d.File.Name) {
			return r, false
		}
		r.FileName, r.Size, r.Hash, r.HashKind = d.File.Name, d.File.Size, d.File.SHA256, "sha256"
		r.URL = h.base + "/projects/" + projectID + "/versions/" + url.PathEscape(v.Name) + "/" + platform + "/download"
		if d.URL != nil && h.trustedText(*d.URL) {
			r.URL = *d.URL
		}
	case d.External != nil:
		r.ManualURL = link(*d.External, page)
	default:
		return r, false
	}
	for _, n := range v.Needs[platform] {
		x := need{Name: n.Name, Required: n.Required}
		if n.ProjectID != nil && *n.ProjectID > 0 && (n.External == nil || *n.External == "") {
			x.ProjectID = strconv.FormatInt(*n.ProjectID, 10)
		}
		r.Needs = append(r.Needs, x)
	}
	return r, true
}

var number = regexp.MustCompile(`^[1-9][0-9]{0,17}$`)

func (h *hangar) project(ctx context.Context, id string) (project, error) {
	if !number.MatchString(id) {
		return project{}, h.notFound()
	}
	var p hangarProject
	if err := h.call(ctx, h.base+"/projects/"+id, "", nil, &p); err != nil {
		return project{}, err
	}
	return h.convertProject(p), nil
}

func (h *hangar) releases(ctx context.Context, t target, _, projectID string) ([]release, error) {
	p, err := h.project(ctx, projectID)
	if err != nil {
		return nil, err
	}
	platform := h.platform(t)
	out, stable := []release{}, false
	// A page has 25 versions at most. Some projects publish that many builds
	// between two releases, so look further back until there is a release.
	for page := 0; page < 4 && !stable; page++ {
		q := url.Values{"platform": {platform}, "limit": {"25"}, "offset": {strconv.Itoa(25 * page)}}
		if t.Version != "" {
			q.Set("platformVersion", t.Version)
		}
		var in struct {
			Result []hangarVersion `json:"result"`
		}
		if err := h.call(ctx, h.base+"/projects/"+projectID+"/versions?"+q.Encode(), "", nil, &in); err != nil {
			return nil, err
		}
		for _, v := range in.Result {
			if v.fits(t, platform) {
				if r, ok := h.convert(v, projectID, p.URL, platform); ok {
					out = append(out, r)
					stable = stable || r.Channel == "release"
				}
			}
		}
		if len(in.Result) < 25 {
			break
		}
	}
	newestFirst(out)
	return out, nil
}

func (v hangarVersion) fits(t target, platform string) bool {
	on, ok := v.Platforms[platform]
	return ok && (v.Visibility == "" || v.Visibility == "public") && (t.Version == "" || slices.Contains(on, t.Version))
}

func (h *hangar) release(ctx context.Context, t target, _, projectID, versionID string) (p project, r release, fits bool, err error) {
	if p, err = h.project(ctx, projectID); err != nil {
		return p, r, false, err
	}
	if versionID == "" || versionID == "." || versionID == ".." {
		return p, r, false, h.notFound()
	}
	var v hangarVersion
	if err := h.call(ctx, h.base+"/projects/"+projectID+"/versions/"+url.PathEscape(versionID), "", nil, &v); err != nil {
		return p, r, false, err
	}
	platform := h.platform(t)
	r, ok := h.convert(v, projectID, p.URL, platform)
	return p, r, ok && v.fits(t, platform), nil
}

func (h *hangar) projects(ctx context.Context, _ string, ids []string) (map[string]project, error) {
	out := map[string]project{}
	for _, id := range ids {
		p, err := h.project(ctx, id)
		if err != nil {
			return out, err
		}
		out[id] = p
	}
	return out, nil
}

func (h *hangar) news(ctx context.Context, t target, _ string, items []item) (map[string]news, error) {
	return newsFromReleases(ctx, h, t, items)
}

// newsFromReleases asks for each project, a few at a time. The answers are
// cached, and names are taken from our own records.
func newsFromReleases(ctx context.Context, s source, t target, items []item) (map[string]news, error) {
	var mu sync.Mutex
	var wg sync.WaitGroup
	var first error
	out, slots := map[string]news{}, make(chan struct{}, 4)
	for _, i := range items {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			all, err := s.releases(ctx, t, "", i.ProjectID)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				first = err
				return
			}
			out[i.ProjectID] = news{Update: newer(all, i.VersionID)}
		})
	}
	wg.Wait()
	return out, first
}
