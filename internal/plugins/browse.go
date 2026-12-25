package plugins

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"craftmatrix/internal/platform/httpapi"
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
	r, err := load(ctx, s.Pool, *x.VolumeID)
	if err != nil {
		return nil, err
	}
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
	only, text, t := q.Query("source"), strings.TrimSpace(*q.Query("q")), x.target()
	for _, name := range sourceNames {
		if from != nil {
			if n, ok := (*from)[name]; ok && n > 0 && n <= curseMaxIndex {
				offsets[name] = n
			}
		} else {
			offsets[name] = 0
		}
	}

	type answer struct {
		list []project
		more bool
		err  error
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
		wg.Go(func() { a.list, a.more, a.err = src.search(ctx, t, key, text, offset) })
	}
	wg.Wait()

	items, unavailable, next := []obj{}, []obj{}, map[string]int{}
	installed := newKnown(slices.Concat(r.Active, r.base()), nil)
	for _, name := range sourceNames {
		a := answers[name]
		if a == nil {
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
			continue
		}
		if a.more {
			next[name] = offsets[name] + len(a.list)
		}
	}
	// Each source sorts by its own idea of relevance, so they take turns.
	for n := range pageSize {
		for _, name := range sourceNames {
			if a := answers[name]; a != nil && n < len(a.list) {
				p := a.list[n]
				items = append(items, obj{"source": name, "project_id": p.ID, "name": p.Name, "summary": p.Summary, "url": p.URL,
					"downloads": p.Downloads, "installed": installed.refs[ref(name, p.ID)]})
			}
		}
	}
	out := obj{"items": items, "next_cursor": nil, "unavailable": unavailable}
	if len(next) > 0 {
		b, _ := json.Marshal(next)
		out["next_cursor"] = base64.RawURLEncoding.EncodeToString(b)
	}
	return out, nil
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
	items, src := []obj{}, s.source(name)
	if !src.supports(x.target()) {
		return httpapi.List[obj]{Items: items}, nil
	}
	r, err := load(ctx, s.Pool, *x.VolumeID)
	if err != nil {
		return nil, err
	}
	releases, err := src.releases(ctx, x.target(), key, *q.Query("project_id"))
	if err != nil {
		return nil, err
	}
	var others []string
	if x.Online {
		others, _ = s.otherFiles(ctx, x) // only makes the answer more exact
	}
	have := newKnown(r.base(), others)
	for _, v := range releases {
		needs := []obj{}
		for _, n := range v.Needs {
			needs = append(needs, obj{"source": name, "project_id": null(n.ProjectID), "name": n.Name, "required": n.Required,
				"installed": have.has(name, n.ProjectID, n.Name)})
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
	found := s.news(ctx, x.target(), all, lists)
	wg.Wait()

	kind := "plugin"
	if x.target().mods() {
		kind = "mod"
	}
	out := obj{"kind": kind, "items": views(r.Active, found[0]), "staged": nil, "other_files": others}
	if r.State != "applied" {
		out["staged"] = obj{"state": r.State, "error": r.Error, "items": views(r.Staged, found[1])}
	}
	return out, nil
}

// news asks the sources about both lists. A source that cannot be used leaves
// gaps, but no error.
func (s *Service) news(ctx context.Context, t target, all map[string]access, lists [][]item) []map[string]news {
	ctx, cancel := context.WithTimeout(ctx, newsTimeout)
	defer cancel()
	out := make([]map[string]news, len(lists))
	var mu sync.Mutex
	var wg sync.WaitGroup
	for n, list := range lists {
		out[n] = map[string]news{}
		for _, name := range sourceNames {
			mine := slices.DeleteFunc(slices.Clone(list), func(i item) bool { return i.Source != name })
			key, err := s.open(all[name])
			if err != nil || len(mine) == 0 || !s.source(name).supports(t) {
				continue
			}
			wg.Go(func() {
				found, _ := s.source(name).news(ctx, t, key, mine)
				mu.Lock()
				defer mu.Unlock()
				for id, x := range found {
					out[n][ref(name, id)] = x
				}
			})
		}
	}
	wg.Wait()
	return out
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
			"file_name": i.FileName, "enabled": i.Enabled, "locked": i.Locked, "required_by": needed, "update": n.Update, "installed_at": i.InstalledAt}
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
