package plugins

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"craftmatrix/internal/identity/audit"
	"craftmatrix/internal/jobs"
	"craftmatrix/internal/lifecycle"
	"craftmatrix/internal/platform/httpapi"
	"craftmatrix/internal/worldmap"
	"craftmatrix/lobby"

	"github.com/jackc/pgx/v5"
)

// changeBody is the PluginChanges schema.
type changeBody struct {
	Changes []lifecycle.PluginChange `json:"changes"`
	Restart bool                     `json:"restart"`
	Warning *int                     `json:"warning_seconds"`
}

// fetch is a file that the host needs for a change.
type fetch struct {
	at      int // in the new list
	source  source
	key     string
	release release
	upload  string // path of an uploaded file instead
}

func (s *Service) changePlugins(q *httpapi.Request) (any, error) {
	var in changeBody
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	ctx := q.Context()
	x, err := getServer(ctx, s.Pool, q.ID())
	if err != nil {
		return nil, err
	}
	if err := x.available(); err != nil {
		return nil, err
	}
	r, err := load(ctx, s.Pool, *x.VolumeID)
	if err != nil {
		return nil, err
	}
	return s.apply(q, x, r, in, false)
}

// apply starts the job for a change to the list r. Only updateMap may install
// the map, because it asks for the EULA.
func (s *Service) apply(q *httpapi.Request, x server, r record, in changeBody, mapToo bool) (any, error) {
	ctx := q.Context()
	if !mapToo && slices.ContainsFunc(in.Changes, func(c lifecycle.PluginChange) bool {
		return c.Action == "install" && c.Source == lobby.Source && c.ProjectID == worldmap.Project
	}) {
		return nil, httpapi.Conflict("wrong_state", "Turn the map on under Map instead")
	}
	next, fetches, names, err := s.plan(ctx, x, r.base(), in.Changes, q.User.ID)
	if err != nil {
		return nil, err
	}
	if err := s.checkNeeds(ctx, x, r.base(), next, names); err != nil {
		return nil, err
	}

	if err := s.deliver(ctx, x, next, fetches); err != nil {
		return nil, err
	}
	return s.start(q, r, func(now server, r record) (jobs.NewJob, error) {
		j := r.job(now, next)
		c := j.Params.(change)
		c.Restart, c.Warning = in.Restart, 30
		if in.Warning != nil {
			c.Warning = *in.Warning
		}
		j.Params = c
		return j, nil
	}, obj{"changes": in.Changes, "restart": in.Restart})
}

// deliver sends new files to the host, and fills in their hashes. The server is
// not touched. The agent drops files that no job used within a day.
func (s *Service) deliver(ctx context.Context, x server, next []item, fetches []fetch) error {
	one := func(f fetch) error {
		path := f.upload
		if path == "" {
			got, err := s.fetch(ctx, f)
			if err != nil {
				return err
			}
			defer got.drop()
			path, next[f.at].SHA256, next[f.at].Size = got.path, got.sha256, got.size
		}
		return s.send(ctx, x.HostID, next[f.at].SHA256, path)
	}
	for _, f := range fetches {
		if err := one(f); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) fetch(ctx context.Context, f fetch) (received, error) {
	if f.release.content != nil {
		return s.files.receive(bytes.NewReader(f.release.content), nil, maxFile)
	}
	return s.files.download(ctx, f.source.site(), f.key, f.release, maxFile)
}

func errChanged() error {
	return httpapi.Conflict("conflict", "The plugins were changed in the meantime. Look at the list again")
}

// start starts a sync_plugins job if nothing has changed since seen was read.
func (s *Service) start(q *httpapi.Request, seen record, build func(x server, r record) (jobs.NewJob, error), details obj) (any, error) {
	ctx := q.Context()
	var out jobs.View
	err := s.write(ctx, func(tx pgx.Tx) error {
		x, err := lockServer(ctx, tx, q.ID())
		if err != nil {
			return err
		}
		if err := x.available(); err != nil {
			return err
		}
		r, err := load(ctx, tx, *x.VolumeID)
		if err != nil {
			return err
		}
		if !equal(r, seen) {
			return errChanged()
		}
		n, err := build(x, r)
		if err != nil {
			return err
		}
		j, err := s.Runner.Start(ctx, tx, n, jobs.ByUser(q))
		if err != nil {
			return err
		}
		e := audit.By(q, audit.Accepted).On("instance", x.ID, x.Name)
		e.JobID, e.Details = j.ID, details
		if err := e.Write(ctx, tx); err != nil {
			return err
		}
		out, err = s.Runner.JobView(ctx, tx, j.ID)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.Hub.Changed("instance", q.ID())
	return out, nil
}

func equal(a, b record) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// plan applies the changes to a copy of the list. It only reads. names holds
// what the needed projects are called.
func (s *Service) plan(ctx context.Context, x server, base []item, changes []lifecycle.PluginChange, user string) (next []item, fetches []fetch, names map[string]string, err error) {
	all, err := s.access(ctx, s.Pool)
	if err != nil {
		return nil, nil, nil, err
	}
	names = map[string]string{}
	next = slices.Clone(base)
	var removed []string
	seen, conflicts := map[string]bool{}, map[string][]string{}
	for _, c := range changes {
		id := ref(c.Source, c.ProjectID)
		if seen[id] {
			return nil, nil, nil, httpapi.Invalid("The same plugin is changed twice")
		}
		seen[id] = true
		at := find(next, c.Source, c.ProjectID)
		if c.Action == "install" && at >= 0 {
			return nil, nil, nil, httpapi.Conflict("wrong_state", next[at].name()+" is already installed")
		}
		if c.Action != "install" && at < 0 {
			return nil, nil, nil, httpapi.Conflict("wrong_state", "This plugin is not installed")
		}
		if (c.Action == "remove" || c.Action == "disable") && next[at].Locked {
			return nil, nil, nil, httpapi.Conflict("plugin_locked", next[at].name()+" "+whyLocked(x.Software))
		}
		switch c.Action {
		case "remove":
			removed = append(removed, id)
			continue
		case "enable", "disable":
			next[at].Enabled = c.Action == "enable"
			continue
		}
		if c.VersionID == "" {
			return nil, nil, nil, httpapi.Invalid("Choose a version")
		}
		var i item
		var f fetch
		if c.Source == "manual" {
			i, f, err = s.uploaded(c.ProjectID, c.VersionID)
		} else {
			i, f, err = s.published(ctx, x, all[c.Source], c.ProjectID, c.VersionID, names)
		}
		if err != nil {
			return nil, nil, nil, err
		}
		for _, p := range f.release.Conflicts {
			conflicts[ref(c.Source, p)] = append(conflicts[ref(c.Source, p)], i.name())
		}
		i.InstalledBy, i.InstalledAt = &user, time.Now().UTC().Truncate(time.Microsecond)
		if at < 0 {
			next = append(next, i)
			at = len(next) - 1
		} else {
			i.Enabled, i.Locked = next[at].Enabled, next[at].Locked
			next[at] = i
		}
		f.at = at
		fetches = append(fetches, f)
	}

	// Removed last, so that the places in fetches stay right until here.
	for _, id := range removed {
		at := slices.IndexFunc(next, func(i item) bool { return i.ref() == id })
		next = slices.Delete(next, at, at+1)
		for n := range fetches {
			if fetches[n].at > at {
				fetches[n].at--
			}
		}
	}
	for n, i := range next {
		if by := conflicts[i.ref()]; i.Enabled && len(by) > 0 {
			return nil, nil, nil, httpapi.Conflict("plugin_incompatible", by[0]+" does not work together with "+i.name())
		}
		for _, other := range next[:n] {
			if !strings.EqualFold(other.FileName, i.FileName) {
				continue
			}
			if i.Source == "manual" || other.Source == "manual" {
				return nil, nil, nil, httpapi.Conflict("conflict", "There is already a plugin with the file name "+i.FileName)
			}
			next[n].FileName = jarName(i.FileName, i.Source+"-"+i.ProjectID+"-")
		}
	}
	return next, fetches, names, nil
}

func whyLocked(software string) string {
	if software == "velocity" {
		return "is needed while Bedrock players can join"
	}
	return "is needed while the server is behind a proxy"
}

var sha256Text = regexp.MustCompile(`^[0-9a-f]{64}$`)
var fileNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,120}\.jar$`)

func (s *Service) uploaded(name, sha string) (item, fetch, error) {
	if !fileNamePattern.MatchString(name) || !sha256Text.MatchString(sha) {
		return item{}, fetch{}, httpapi.NotFound("uploaded file")
	}
	path := s.files.upload(sha, name)
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return item{}, fetch{}, httpapi.Fail(404, "not_found", "Upload the file first. Uploads are kept for 24 hours")
	}
	if err != nil {
		return item{}, fetch{}, err
	}
	return item{Source: "manual", ProjectID: name, VersionID: sha, FileName: name, Size: info.Size(), SHA256: sha, Enabled: true, Requires: []string{}},
		fetch{upload: path}, nil
}

func (s *Service) published(ctx context.Context, x server, a access, projectID, versionID string, names map[string]string) (item, fetch, error) {
	return s.publishedFor(ctx, x, x.target(), a, projectID, versionID, names)
}

// publishedFor looks up a version for a target on this server.
func (s *Service) publishedFor(ctx context.Context, x server, t target, a access, projectID, versionID string, names map[string]string) (item, fetch, error) {
	var none item
	key, err := s.open(a)
	if err != nil {
		return none, fetch{}, err
	}
	src := s.source(a.Name)
	unfit := httpapi.Conflict("plugin_incompatible", "This version does not run on "+x.Name+" ("+strings.TrimSpace(x.Software+" "+t.Version)+")")
	if !src.supports(t) {
		return none, fetch{}, unfit
	}
	p, r, fits, err := src.release(ctx, t, key, projectID, versionID)
	if err != nil {
		return none, fetch{}, err
	}
	if !fits {
		return none, fetch{}, unfit
	}
	if r.ManualURL != "" {
		e := httpapi.Conflict("plugin_manual_download", p.Name+" can only be downloaded from its own page. Upload the file here afterwards")
		e.Details = obj{"url": r.ManualURL}
		return none, fetch{}, e
	}
	for _, n := range r.Needs {
		if n.ProjectID != "" {
			names[n.ref(a.Name)] = n.Name
		}
	}
	return s.item(t, a.Name, p, r, ""), fetch{source: src, key: key, release: r}, nil
}

// item is the record of a release. CurseForge's terms do not allow to keep
// more than what identifies the file.
func (s *Service) item(t target, source string, p project, r release, prefix string) item {
	i := item{Source: source, ProjectID: p.ID, VersionID: r.ID, FileName: cleanName(r.FileName, prefix, "plugin", t.ending()), Size: r.Size, Enabled: true, Requires: []string{}}
	if source != "curseforge" {
		i.ProjectName, i.VersionName, i.URL = null(p.Name), null(r.Name), null(p.URL)
	}
	for _, n := range r.Needs {
		if n.Required && n.ProjectID != "" {
			i.Requires = append(i.Requires, n.ref(source))
		}
	}
	return i
}

// checkNeeds refuses a change after which an enabled plugin lacks another one.
// What was missing before is no reason to refuse.
func (s *Service) checkNeeds(ctx context.Context, x server, before, after []item, names map[string]string) error {
	type gap struct{ by, needs string }
	gaps := func(list []item) (out []gap) {
		have := newKnown(list, nil)
		for _, i := range list {
			for _, n := range i.Requires {
				if i.Enabled && !have.refs[n] {
					out = append(out, gap{i.ref(), n})
				}
			}
		}
		return out
	}
	old := gaps(before)
	missing := slices.DeleteFunc(gaps(after), func(g gap) bool { return slices.Contains(old, g) })
	if len(missing) == 0 {
		return nil
	}
	others, err := s.otherFiles(ctx, x)
	if err != nil {
		return hostError(err)
	}
	have := newKnown(after, others)
	list, texts := []obj{}, []string{}
	for _, g := range missing {
		source, id, _ := strings.Cut(g.needs, ":")
		name := names[g.needs]
		if at := find(before, source, id); name == "" && at >= 0 {
			name = before[at].name()
		}
		if name == "" {
			name = id
		}
		if have.has(source, id, name) {
			continue
		}
		at := slices.IndexFunc(after, func(i item) bool { return i.ref() == g.by })
		list = append(list, obj{"source": source, "project_id": id, "name": name})
		texts = append(texts, after[at].name()+" needs "+name)
	}
	if len(list) == 0 {
		return nil
	}
	e := httpapi.Conflict("missing_dependency", strings.Join(texts, ". "))
	e.Details = obj{"missing": list}
	return e
}

// discardPluginChanges sends the active list as a new change. The host then
// drops the staged one.
func (s *Service) discardPluginChanges(q *httpapi.Request) (any, error) {
	x, err := getServer(q.Context(), s.Pool, q.ID())
	if err != nil {
		return nil, err
	}
	r, err := load(q.Context(), s.Pool, *x.VolumeID)
	if err != nil {
		return nil, err
	}
	return s.start(q, r, func(x server, r record) (jobs.NewJob, error) {
		if r.State == "applied" {
			return jobs.NewJob{}, httpapi.Conflict("wrong_state", "There is no staged change")
		}
		for _, i := range r.Staged {
			at := find(r.Active, i.Source, i.ProjectID)
			if r.State == "staged" && i.Locked && (at < 0 || !r.Active[at].Enabled) {
				return jobs.NewJob{}, httpapi.Conflict("plugin_locked", i.name()+" "+whyLocked(x.Software))
			}
		}
		return r.job(x, r.Active), nil
	}, nil)
}
