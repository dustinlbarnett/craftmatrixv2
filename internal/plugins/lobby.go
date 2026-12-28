package plugins

import (
	"context"

	"craftmatrix/internal/lifecycle"
	"craftmatrix/lobby"
)

// ourOwn is the source of the plugin for lobbies, which is part of this
// program. Like GeyserMC, it cannot be searched and is always on. Because it is
// a source, the plugin is installed, updated and backed up like any other.
type ourOwn struct{ *web }

func newOurOwn(agent string) *ourOwn { return &ourOwn{newWeb("CraftMatrix", agent, 1, 1, false)} }

func (o *ourOwn) site() *web { return o.web }

func (o *ourOwn) supports(t target) bool {
	return t.Software == "paper" && lifecycle.CompareVersions(t.Version, lobby.MinecraftVersion) >= 0
}

func (o *ourOwn) search(context.Context, target, string, query, int) ([]project, bool, error) {
	return nil, false, nil
}

func (o *ourOwn) release(_ context.Context, t target, _, projectID, versionID string) (project, release, bool, error) {
	if projectID != lobby.Project || versionID != lobby.Version {
		return project{}, release{}, false, o.notFound()
	}
	return project{ID: lobby.Project, Name: "CraftMatrix Lobby", URL: "https://github.com/dustinlbarnett/craftmatrixv2/tree/main/lobby"},
		release{ID: lobby.Version, Name: lobby.Version, Channel: "release", FileName: "craftmatrix-lobby.jar", Size: int64(len(lobby.Jar)), content: lobby.Jar},
		o.supports(t), nil
}

func (o *ourOwn) releases(ctx context.Context, t target, _, projectID string) ([]release, error) {
	_, r, fits, err := o.release(ctx, t, "", projectID, lobby.Version)
	if err != nil || !fits {
		return nil, err
	}
	return []release{r}, nil
}

func (o *ourOwn) projects(ctx context.Context, _ string, ids []string) (map[string]project, error) {
	out := map[string]project{}
	for _, id := range ids {
		if p, _, _, err := o.release(ctx, target{}, "", id, lobby.Version); err == nil {
			out[id] = p
		}
	}
	return out, nil
}

func (o *ourOwn) news(_ context.Context, t target, _ string, items []item) (map[string]news, error) {
	out := map[string]news{}
	for _, i := range items {
		n := news{}
		if o.supports(t) && i.VersionID != lobby.Version {
			n.Update = &update{lobby.Version, lobby.Version}
		}
		out[i.ProjectID] = n
	}
	return out, nil
}
