package plugins

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"craftmatrix/internal/jobs"
	"craftmatrix/internal/lifecycle"
	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
)

// fitTimeout is for all plugins of a server together.
const fitTimeout = 40 * time.Second

// fitsOn reports whether an installed version of a plugin runs on t.
func (s *Service) fitsOn(ctx context.Context, t target, key string, i item) (bool, error) {
	_, _, fits, err := s.source(i.Source).release(ctx, t, key, i.ProjectID, i.VersionID)
	var e *httpapi.Error
	if errors.As(err, &e) && e.Code == "not_found" {
		return false, nil // its author has taken it back
	}
	return fits, err
}

// CheckVersion looks at the list that the server would start with.
func (s *Service) CheckVersion(ctx context.Context, instanceID, version string) ([]lifecycle.PluginFit, error) {
	x, err := getServer(ctx, s.Pool, instanceID)
	if err != nil {
		return nil, err
	}
	r, err := load(ctx, s.Pool, *x.VolumeID)
	if err != nil {
		return nil, err
	}
	return s.fit(ctx, target{x.Software, version}, r.base())
}

// fit says for each installed plugin if it runs on t.
func (s *Service) fit(ctx context.Context, t target, list []item) ([]lifecycle.PluginFit, error) {
	all, err := s.access(ctx, s.Pool)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, fitTimeout)
	defer cancel()
	lists, _ := s.news(ctx, t, all, [][]item{list})
	found := lists[0]
	out := make([]lifecycle.PluginFit, len(list))
	var wg sync.WaitGroup
	slots := make(chan struct{}, 6)
	for n, i := range list {
		about, answered := found[i.ref()]
		f := &out[n]
		*f = lifecycle.PluginFit{Source: i.Source, ProjectID: i.ProjectID, Name: i.name(), Enabled: i.Enabled, Locked: i.Locked, Fit: "unknown"}
		if about.Name != "" {
			f.Name = about.Name
		}
		if i.Source == "manual" {
			continue
		}
		key, err := s.open(all[i.Source])
		if err != nil {
			continue
		}
		if !s.source(i.Source).supports(t) {
			f.Fit = "missing"
			continue
		}
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			fits, err := s.fitsOn(ctx, t, key, i)
			switch {
			case err != nil:
			case fits:
				f.Fit = "fits"
			case about.Update != nil:
				f.Fit, f.Update = "update", &lifecycle.PluginUpdate{VersionID: about.Update.VersionID, VersionName: about.Update.VersionName}
			case answered:
				f.Fit = "missing"
			}
		})
	}
	wg.Wait()
	return out, nil
}

// PrepareVersion plans the changes for the new version, and sends their files.
func (s *Service) PrepareVersion(ctx context.Context, instanceID, version string, changes []lifecycle.PluginChange, userID string) (lifecycle.PluginJob, error) {
	x, err := getServer(ctx, s.Pool, instanceID)
	if err != nil {
		return nil, err
	}
	x.Version = &version
	r, err := load(ctx, s.Pool, *x.VolumeID)
	if err != nil {
		return nil, err
	}
	next, fetches, names, err := s.plan(ctx, x, r.base(), changes, userID)
	if err != nil {
		return nil, err
	}
	if err := s.checkNeeds(ctx, x, r.base(), next, names); err != nil {
		return nil, err
	}
	if err := s.checkLocked(ctx, x, next, fetches); err != nil {
		return nil, err
	}
	if err := s.deliver(ctx, x, next, fetches); err != nil {
		return nil, err
	}
	return func(ctx context.Context, tx pgx.Tx) (*jobs.NewJob, error) {
		now, err := load(ctx, tx, *x.VolumeID)
		if err != nil {
			return nil, err
		}
		if !equal(now, r) {
			return nil, errChanged()
		}
		if len(changes) == 0 {
			return nil, nil
		}
		j := now.job(x, next)
		return &j, nil
	}, nil
}

// checkLocked refuses a list whose forwarding mod does not run on the version of
// x. Without that mod, nobody could join the server.
func (s *Service) checkLocked(ctx context.Context, x server, next []item, fetches []fetch) error {
	for n, i := range next {
		if !i.Locked || !i.Enabled || slices.ContainsFunc(fetches, func(f fetch) bool { return f.at == n }) {
			continue
		}
		all, err := s.access(ctx, s.Pool)
		if err != nil {
			return err
		}
		key, err := s.open(all[i.Source])
		if err != nil {
			return err
		}
		fits, err := s.fitsOn(ctx, x.target(), key, i)
		if err != nil {
			return err
		}
		if !fits {
			return httpapi.Conflict("missing_dependency", i.name()+" is needed behind a proxy, and the installed version does not run on Minecraft "+*x.Version+". Update it with this change if there is a version for it, or wait for one")
		}
	}
	return nil
}

// Updates counts the plugins of a server that have a newer version. silent
// names the sources that did not answer.
func (s *Service) Updates(ctx context.Context, instanceID string) (count int, silent []string, err error) {
	x, err := getServer(ctx, s.Pool, instanceID)
	if err != nil {
		return 0, nil, err
	}
	r, err := load(ctx, s.Pool, *x.VolumeID)
	if err != nil {
		return 0, nil, err
	}
	all, err := s.access(ctx, s.Pool)
	if err != nil {
		return 0, nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, fitTimeout)
	defer cancel()
	// One whose update only waits for a restart is not listed again.
	found, failed := s.news(ctx, x.target(), all, [][]item{r.base()})
	for _, i := range r.base() {
		if !i.FromModpack && found[0][i.ref()].Update != nil {
			count++
		}
	}
	for _, name := range updateSources {
		if failed[name] {
			silent = append(silent, s.source(name).site().name)
		}
	}
	return count, silent, nil
}
