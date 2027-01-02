package plugins

import (
	"context"

	"craftmatrix/internal/lifecycle"
	"craftmatrix/internal/worldmap"
	"craftmatrix/lobby"
	"craftmatrix/protect"
)

// ourOwn is the source of the plugins that are part of this program, and of the
// one for the live map, which is BlueMap from Modrinth. Like GeyserMC, it cannot
// be searched and is always on. Because it is a source, the plugins are
// installed, updated and backed up like any other.
type ourOwn struct {
	*web
	modrinth *modrinth
}

func newOurOwn(agent string, m *modrinth) *ourOwn {
	return &ourOwn{newWeb("CraftMatrix", agent, 1, 1, false), m}
}

// included is a plugin that is part of this program, in its only version.
type included struct {
	project project
	release release
	oldest  string // version of Minecraft
}

func include(id, name, version, oldest string, jar []byte) included {
	return included{
		project{ID: id, Name: name, URL: "https://github.com/dustinlbarnett/craftmatrixv2/tree/main/" + id},
		release{ID: version, Name: version, Channel: "release", FileName: "craftmatrix-" + id + ".jar", Size: int64(len(jar)), content: jar},
		oldest,
	}
}

var includedPlugins = map[string]included{
	lobby.Project:   include(lobby.Project, "CraftMatrix Lobby", lobby.Version, lobby.MinecraftVersion, lobby.Jar),
	protect.Project: include(protect.Project, "CraftMatrix Protect", protect.Version, protect.MinecraftVersion, protect.Jar),
}

func (i included) fits(t target) bool {
	return t.Software == "paper" && lifecycle.CompareVersions(t.Version, i.oldest) >= 0
}

// site is where files come from. What is included needs no download.
func (o *ourOwn) site() *web { return o.modrinth.site() }

func (o *ourOwn) supports(t target) bool { return t.javaServer() }

func (o *ourOwn) search(context.Context, target, string, query, int) ([]project, bool, error) {
	return nil, false, nil
}

func (o *ourOwn) release(ctx context.Context, t target, _, projectID, versionID string) (project, release, bool, error) {
	if projectID == worldmap.Project {
		return o.mapVersion(ctx, t, versionID)
	}
	i, ok := includedPlugins[projectID]
	if !ok || versionID != i.release.ID {
		return project{}, release{}, false, o.notFound()
	}
	return i.project, i.release, i.fits(t), nil
}

func (o *ourOwn) releases(ctx context.Context, t target, _, projectID string) ([]release, error) {
	if projectID == worldmap.Project {
		return o.mapReleases(ctx, t)
	}
	i, ok := includedPlugins[projectID]
	if !ok {
		return nil, o.notFound()
	}
	if !i.fits(t) {
		return nil, nil
	}
	return []release{i.release}, nil
}

func (o *ourOwn) projects(_ context.Context, _ string, ids []string) (map[string]project, error) {
	out := map[string]project{}
	for _, id := range ids {
		if id == worldmap.Project {
			out[id] = project{ID: id, Name: "BlueMap", URL: o.modrinth.page(blueMap)}
		} else if i, ok := includedPlugins[id]; ok {
			out[id] = i.project
		}
	}
	return out, nil
}

func (o *ourOwn) news(ctx context.Context, t target, _ string, items []item) (map[string]news, error) {
	out := map[string]news{}
	var failed error
	for _, i := range items {
		if i.ProjectID == worldmap.Project {
			found, err := newsFromReleases(ctx, o, t, []item{i})
			if err != nil {
				failed = err
			} else {
				out[i.ProjectID] = found[i.ProjectID]
			}
			continue
		}
		n := news{}
		if own, ok := includedPlugins[i.ProjectID]; ok && own.fits(t) && i.VersionID != own.release.ID {
			n.Update = &update{own.release.ID, own.release.Name}
		}
		out[i.ProjectID] = n
	}
	return out, failed
}
