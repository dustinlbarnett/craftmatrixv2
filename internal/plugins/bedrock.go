package plugins

import (
	"context"
	"encoding/json"
	"path"
	"slices"
	"strings"
	"time"

	"craftmatrix/internal/jobs"
	"craftmatrix/internal/lifecycle"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
)

// bedrockPlugins let Bedrock players join through a proxy. Geyser translates
// for their game, and Floodgate vouches for them without a Java account.
var bedrockPlugins = []string{geyser, floodgate}

// sameAsBedrock recognizes the same plugins from another source. Two copies of
// a plugin cannot run together.
func sameAsBedrock(name string) bool {
	return slices.Contains([]string{"geyser", "geyservelocity", "floodgate", "floodgatevelocity"}, word(name))
}

// PrepareBedrock sends the newest Geyser and Floodgate to the host of a proxy,
// and for consoles MCXboxBroadcast.
// The job puts them on its list, or takes them off, and locks them meanwhile.
func (s *Service) PrepareBedrock(ctx context.Context, instanceID string, on, consoles bool, userID string) (lifecycle.PluginJob, error) {
	x, err := getServer(ctx, s.Pool, instanceID)
	if err != nil {
		return nil, err
	}
	r, err := load(ctx, s.Pool, *x.VolumeID)
	if err != nil {
		return nil, err
	}
	if r.State == "staged" {
		return nil, httpapi.Conflict("wrong_state", "Other plugin changes of "+x.Name+" wait for a restart. Restart it or drop them first")
	}
	wanted := []string{}
	if on {
		wanted = forBedrock(consoles)
	}
	next := slices.DeleteFunc(slices.Clone(r.Active), func(i item) bool {
		if i.Source == geyserMC && geyserNames[i.ProjectID] != "" {
			return !slices.Contains(wanted, i.ProjectID)
		}
		return on && (sameAsBedrock(i.name()) || sameAsBedrock(i.FileName))
	})
	if on {
		others, err := s.otherFiles(ctx, x)
		if err != nil {
			return nil, hostError(err)
		}
		for _, f := range others {
			name := path.Base(f) // with its folder, for an extension of Geyser
			if isJar(name) && (sameAsBedrock(name) || consoles && strings.HasPrefix(word(name), broadcast)) {
				return nil, httpapi.Conflict("conflict", "There is already a copy of this plugin that CraftMatrix did not install: plugins/"+f+". Delete it on the Files tab first. Its settings can stay")
			}
		}
		if next, err = s.sendBedrock(ctx, x, next, wanted, userID); err != nil {
			return nil, err
		}
	}
	return func(ctx context.Context, tx pgx.Tx) (*jobs.NewJob, error) {
		now, err := load(ctx, tx, *x.VolumeID)
		if err != nil {
			return nil, err
		}
		if !equal(now, r) {
			return nil, errChanged()
		}
		if sameList(r.Active, next) {
			return nil, nil
		}
		j := now.job(x, next)
		return &j, nil
	}, nil
}

func forBedrock(consoles bool) []string {
	if consoles {
		return append(slices.Clone(bedrockPlugins), broadcast)
	}
	return bedrockPlugins
}

// sendBedrock adds the newest of the wanted plugins to a list, unless it has
// them, and sends their files to the host.
func (s *Service) sendBedrock(ctx context.Context, x server, next []item, wanted []string, userID string) ([]item, error) {
	var fetches []fetch
	for _, id := range wanted {
		at := find(next, geyserMC, id)
		if at < 0 {
			list, err := s.geysermc.releases(ctx, x.target(), "", id)
			if err != nil {
				return nil, err
			}
			n := slices.IndexFunc(list, func(r release) bool { return r.Channel == "release" })
			if n < 0 {
				return nil, s.geysermc.unavailable("has no " + geyserNames[id] + " for Velocity now")
			}
			p, _ := s.geysermc.project(id)
			i := s.item(x.target(), geyserMC, p, list[n], "")
			i.InstalledBy, i.InstalledAt = &userID, time.Now().UTC().Truncate(time.Microsecond)
			at, next = len(next), append(next, i)
			fetches = append(fetches, fetch{at: at, source: s.geysermc, release: list[n]})
		}
		next[at].Enabled, next[at].Locked = true, true
	}
	return next, s.deliver(ctx, x, next, fetches)
}

// PrepareNewProxy is PrepareBedrock for a proxy that is about to be made. The
// record takes effect when its deployment succeeds.
func (s *Service) PrepareNewProxy(ctx context.Context, hostID string, consoles bool, userID string) (lifecycle.AddPlugins, error) {
	list, err := s.sendBedrock(ctx, server{Software: "velocity", HostID: hostID}, []item{}, forBedrock(consoles), userID)
	if err != nil {
		return nil, hostError(err)
	}
	return func(ctx context.Context, tx pgx.Tx, volumeID string) error {
		return record{State: "staged", Staged: list}.store(ctx, tx, volumeID)
	}, nil
}

func (s *Service) ForConsoles(ctx context.Context, q db.Querier, volumeID string) (bool, error) {
	r, err := load(ctx, q, volumeID)
	return find(r.Active, geyserMC, broadcast) >= 0, err
}

func sameList(a, b []item) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// PutBack returns the job that brings back a list from Snapshot, or nil if the
// proxy would start with it anyway.
func (s *Service) PutBack(ctx context.Context, tx pgx.Tx, instanceID string, snapshot json.RawMessage) (*jobs.NewJob, error) {
	x, r, err := s.serverAndRecord(ctx, tx, instanceID)
	if err != nil {
		return nil, err
	}
	list, err := fromSnapshot(snapshot)
	if err != nil || sameList(r.base(), list) {
		return nil, err
	}
	j := r.job(x, list)
	return &j, nil
}
