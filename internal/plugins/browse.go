package plugins

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"craftmatrix/internal/lifecycle"
	"craftmatrix/internal/platform/httpapi"
	"craftmatrix/internal/plugins/categories"
)

// newsTimeout is how long the list of installed plugins waits for names and
// updates. What is slower is left out, and usually cached for the next time.
const newsTimeout = 8 * time.Second

// known returns the refs of what is installed or staged, and the files and
// names to recognize plugins from elsewhere.
type known struct {
	refs  map[string]bool
	words []string
}

func newKnown(items []item, others []string) known {
	k := known{refs: map[string]bool{}}
	for _, i := range items {
		if i.Enabled {
			k.refs[i.ref()] = true
			k.words = append(k.words, word(i.name()), word(i.FileName))
		}
	}
	for _, f := range others {
		if isJar(f) {
			k.words = append(k.words, word(f))
		}
	}
	return k
}

// has reports whether a needed project is there. It may also come from another
// source, an upload or an import, and then only its name can tell.
func (k known) has(source, projectID, name string) bool {
	if projectID != "" && k.refs[ref(source, projectID)] {
		return true
	}
	w := word(name)
	return len(w) >= 3 && w != word(projectID) && slices.ContainsFunc(k.words, func(x string) bool { return strings.HasPrefix(x, w) })
}

func (s *Service) searchPlugins(q *httpapi.Request) (any, error) {
	ctx := q.Context()
	x, err := getServer(ctx, s.Pool, q.ID())
	if err != nil {
		return nil, err
	}
	t, have, err := s.wanted(q, x)
	if err != nil {
		return nil, err
	}
	return s.searchFor(q, t, newKnown(have, nil))
}

// browseProjects searches without a server. What is chosen then has to fit the
// server that gets it, which listPluginVersions tells.
func (s *Service) browseProjects(q *httpapi.Request) (any, error) {
	t := target{Software: *q.Query("kind")}
	if v := q.Query("minecraft_version"); v != nil {
		t.Version = *v
	}
	if v := q.Query("software"); v != nil {
		if lifecycle.RunsMods(*v) != t.mods() || t.kind() != anyMod && t.kind() != anyPlugin || *v == "bedrock" {
			return nil, httpapi.Invalid("This software does not run what you are looking for")
		}
		t.Software = *v
	}
	switch {
	case t.Software == anyPlugin && t.Version != "":
		t.Software = "paper" // proxies have no version of the game
	case t.Software == "velocity":
		t.Version = ""
	}
	return s.searchFor(q, t, known{})
}

// listProjectCategories returns the filters for a kind of content.
func (s *Service) listProjectCategories(q *httpapi.Request) (any, error) {
	kind, items := *q.Query("kind"), []obj{}
	for _, c := range categories.Of(kind) {
		items = append(items, obj{"id": c.ID, "name": c.Name, "group": null(c.Group), "sources": c.Sources(), "curseforge_url": null(c.CurseForgeURL(kind)), "mcpedl_url": null(c.MCPEDLURL(kind))})
	}
	return httpapi.List[obj]{Items: items}, nil
}

// searchFor asks every source, or the one that the request names.
func (s *Service) searchFor(q *httpapi.Request, t target, installed known) (any, error) {
	ctx := q.Context()
	all, err := s.access(ctx, s.Pool)
	if err != nil {
		return nil, err
	}
	// The cursor holds the next offset of every source that has more.
	offsets := map[string]int{}
	from, err := httpapi.Cursor[map[string]int](q)
	if err != nil {
		return nil, err
	}
	only, what := q.Query("source"), query{}
	for name, to := range map[string]*string{"q": &what.Text, "sort": &what.Sort, "players": &what.Players} {
		if v := q.Query(name); v != nil {
			*to = strings.TrimSpace(*v)
		}
	}
	if err := what.setCategory(t.kind(), q.Query("category")); err != nil {
		return nil, err
	}
	if what.Text == "" && what.Sort != byUpdated {
		what.Sort = byDownloads // nothing to be relevant to
	}
	what.Sort = cmp.Or(what.Sort, byRelevance)
	for _, name := range sourceNames {
		if from != nil {
			if n, ok := (*from)[name]; ok && n >= 0 && n <= curseMaxIndex {
				offsets[name] = n
			}
		} else {
			offsets[name] = 0
		}
	}

	answers := map[string]*answer{}
	var wg sync.WaitGroup
	for name, offset := range offsets {
		src := s.source(name)
		if only != nil && *only != name || only == nil && !all[name].Enabled {
			continue
		}
		a := &answer{}
		answers[name] = a
		key, err := s.open(all[name])
		if a.err = err; err != nil || !src.supports(t) {
			continue
		}
		wg.Go(func() { a.list, a.more, a.err = src.search(ctx, t, key, what, offset) })
	}
	wg.Wait()

	items, unavailable, next := []obj{}, []obj{}, map[string]int{}
	for _, name := range sourceNames {
		a := answers[name]
		if a == nil {
			continue
		}
		if errors.Is(a.err, errNoPlayers) {
			unavailable = append(unavailable, obj{"source": name, "reason": "no_players"})
			continue
		}
		if errors.Is(a.err, errNoCategory) {
			unavailable = append(unavailable, obj{"source": name, "reason": "no_category"})
			continue
		}
		if a.err != nil {
			var e *httpapi.Error
			if only != nil || !errors.As(a.err, &e) {
				return nil, a.err
			}
			reason := "no_answer"
			switch e.Code {
			case "source_key_missing":
				reason = "key_missing"
			case "source_key_rejected":
				reason = "key_rejected"
			}
			unavailable = append(unavailable, obj{"source": name, "reason": reason})
		}
	}
	list, used := mix(answers, what.Sort)
	for _, h := range list {
		if h.ID == "" {
			continue
		}
		items = append(items, obj{"source": h.source, "project_id": h.ID, "name": h.Name, "summary": h.Summary, "url": h.URL,
			"downloads": h.Downloads, "updated_at": h.Updated.UTC(), "picture_url": null(h.Picture), "players": h.players(t.kind()), "installed": installed.refs[ref(h.source, h.ID)]})
	}
	for name, a := range answers {
		if a.err == nil && (a.more || used[name] < len(a.list)) {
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

// wanted returns what a search looks for, and the items of that kind that the
// server has or will have.
func (s *Service) wanted(q *httpapi.Request, x server) (target, []item, error) {
	if kind := q.Query("content"); kind != nil {
		t, err := x.packTarget(*kind)
		if err != nil {
			return t, nil, err
		}
		have, err := s.packItems(q.Context(), x, *kind)
		return t, have, err
	}
	r, err := load(q.Context(), s.Pool, *x.VolumeID)
	return x.target(), slices.Concat(r.Active, r.base()), err
}

// answer is one page of a source.
type answer struct {
	list []project
	more bool
	err  error
}

type hit struct {
	source string
	project
}

// mix joins the pages of all sources, and says how much of each it used.
//
// Each source has its own idea of relevance, so there they take turns. Any
// other order holds across the sources and pages: it stops where a source has
// more to say, and the rest waits for the next page.
func mix(answers map[string]*answer, sort string) (out []hit, used map[string]int) {
	used = map[string]int{}
	if sort == byRelevance {
		for n := range pageSize {
			for _, name := range sourceNames {
				if a := answers[name]; a != nil && n < len(a.list) {
					out = append(out, hit{name, a.list[n]})
					used[name]++
				}
			}
		}
		return out, used
	}
	before := func(a, b project) bool {
		if sort == byUpdated {
			return a.Updated.After(b.Updated)
		}
		return a.Downloads > b.Downloads
	}
	for {
		var best *hit
		for _, name := range sourceNames {
			a := answers[name]
			if a == nil {
				continue
			}
			if n := used[name]; n < len(a.list) {
				if best == nil || before(a.list[n], best.project) {
					best = &hit{name, a.list[n]}
				}
			} else if a.more {
				return out, used
			}
		}
		if best == nil {
			return out, used
		}
		out = append(out, *best)
		used[best.source]++
	}
}

func (s *Service) listPluginVersions(q *httpapi.Request) (any, error) {
	ctx, name := q.Context(), *q.Query("source")
	x, err := getServer(ctx, s.Pool, q.ID())
	if err != nil {
		return nil, err
	}
	all, err := s.access(ctx, s.Pool)
	if err != nil {
		return nil, err
	}
	key, err := s.open(all[name])
	if err != nil {
		return nil, err
	}
	t, installed, err := s.wanted(q, x)
	if err != nil {
		return nil, err
	}
	items, src := []obj{}, s.source(name)
	if !src.supports(t) {
		return httpapi.List[obj]{Items: items}, nil
	}
	releases, err := src.releases(ctx, t, key, *q.Query("project_id"))
	if err != nil {
		return nil, err
	}
	var others []string
	if x.Online && !t.pack() {
		others, _ = s.otherFiles(ctx, x) // only makes the answer more exact
	}
	have := newKnown(installed, others)
	for _, v := range releases {
		needs := []obj{}
		for _, n := range v.Needs {
			needs = append(needs, obj{"source": cmp.Or(n.Source, name), "project_id": null(n.ProjectID), "name": n.Name, "required": n.Required,
				"installed": have.has(cmp.Or(n.Source, name), n.ProjectID, n.Name)})
		}
		o := obj{"version_id": v.ID, "name": v.Name, "channel": v.Channel, "published_at": v.Published.UTC(), "size_bytes": nil,
			"manual_url": null(v.ManualURL), "dependencies": needs}
		if v.Size > 0 {
			o["size_bytes"] = v.Size
		}
		items = append(items, o)
	}
	return httpapi.List[obj]{Items: items}, nil
}

func null(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func (s *Service) listInstancePlugins(q *httpapi.Request) (any, error) {
	ctx := q.Context()
	x, err := getServer(ctx, s.Pool, q.ID())
	if err != nil {
		return nil, err
	}
	r, err := load(ctx, s.Pool, *x.VolumeID)
	if err != nil {
		return nil, err
	}
	all, err := s.access(ctx, s.Pool)
	if err != nil {
		return nil, err
	}
	var others []string // null while the host does not answer
	var wg sync.WaitGroup
	if x.Online {
		wg.Go(func() { others, _ = s.otherFiles(ctx, x) })
	}
	lists := [][]item{r.Active, r.Staged}
	limited, cancel := context.WithTimeout(ctx, newsTimeout)
	defer cancel()
	found, _ := s.news(limited, x.target(), all, lists)
	pack, err := s.modpackView(limited, *x.VolumeID, all["curseforge"])
	if err != nil {
		return nil, err
	}
	wg.Wait()

	kind := "plugin"
	if x.target().mods() {
		kind = "mod"
	}
	out := obj{"kind": kind, "modpack": pack, "items": views(r.Active, found[0]), "staged": nil, "other_files": others}
	if r.State != "applied" {
		out["staged"] = obj{"state": r.State, "error": r.Error, "items": views(r.Staged, found[1])}
	}
	return out, nil
}

// news asks the sources about all lists. A source that cannot be used leaves
// gaps. silent holds those that should have answered.
func (s *Service) news(ctx context.Context, t target, all map[string]access, lists [][]item) (found []map[string]news, silent map[string]bool) {
	silent = map[string]bool{}
	out := make([]map[string]news, len(lists))
	var mu sync.Mutex
	var wg sync.WaitGroup
	for n, list := range lists {
		out[n] = map[string]news{}
		for _, name := range updateSources {
			mine := slices.DeleteFunc(slices.Clone(list), func(i item) bool {
				// Nothing new is offered for a modpack, and Modrinth takes a request for each mod.
				return i.Source != name || i.FromModpack && name == "modrinth"
			})
			key, err := s.open(all[name])
			if err != nil || len(mine) == 0 || !s.source(name).supports(t) {
				continue
			}
			wg.Go(func() {
				found, err := s.source(name).news(ctx, t, key, mine)
				mu.Lock()
				defer mu.Unlock()
				var e *httpapi.Error
				if err != nil && !(errors.As(err, &e) && e.Code == "not_found") {
					silent[name] = true
				}
				for id, x := range found {
					out[n][ref(name, id)] = x
				}
			})
		}
	}
	wg.Wait()
	return out, silent
}

func views(list []item, found map[string]news) []obj {
	name := func(i item) string {
		if n := found[i.ref()].Name; n != "" {
			return n
		}
		return i.name()
	}
	out := []obj{}
	for _, i := range list {
		n := found[i.ref()]
		needed := []string{}
		for _, other := range list {
			if slices.Contains(other.Requires, i.ref()) {
				needed = append(needed, name(other))
			}
		}
		v := obj{"source": i.Source, "project_id": i.ProjectID, "name": name(i), "url": i.URL, "version_id": i.VersionID, "version_name": i.VersionName,
			"file_name": i.FileName, "enabled": i.Enabled, "locked": i.Locked, "required_by": needed, "update": n.Update, "from_modpack": i.FromModpack, "installed_at": i.InstalledAt}
		if i.FromModpack {
			v["update"] = nil
		}
		if i.URL == nil {
			v["url"] = null(n.URL)
		}
		if i.VersionName == nil {
			v["version_name"] = null(n.VersionName)
		}
		out = append(out, v)
	}
	return out
}
