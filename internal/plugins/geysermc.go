package plugins

import (
	"context"
	"regexp"
	"slices"
	"strconv"
	"time"
)

// geysermc is the download page of the GeyserMC project, which makes Geyser and
// Floodgate. It has builds for Velocity that no other source has, and is only
// used for access for Bedrock players. So it is not among sourceNames, cannot
// be searched and is always on. See https://download.geysermc.org/docs.
//
// It also has MCXboxBroadcast, an extension that Geyser loads. That one comes
// from Modrinth, where no other plugin for a proxy has such files.
type geysermc struct {
	*web
	base     string
	modrinth *modrinth
}

const (
	geyserMC  = "geysermc"
	geyser    = "geyser"
	floodgate = "floodgate"
	broadcast = "mcxboxbroadcast"
)

var geyserNames = map[string]string{geyser: "Geyser", floodgate: "Floodgate", broadcast: "MCXboxBroadcast"}

// broadcastID is its id on Modrinth.
const broadcastID = "Vcl7t1Oa"

// forGeyser is what Modrinth calls the platform of an extension.
var forGeyser = target{Software: "geyser"}

func newGeyserMC(agent string, m *modrinth) *geysermc {
	return &geysermc{newWeb("GeyserMC", agent, 2, 10, true, "download.geysermc.org", "cdn.modrinth.com"), "https://download.geysermc.org/v2/projects", m}
}

func (g *geysermc) site() *web             { return g.web }
func (g *geysermc) supports(t target) bool { return t.Software == "velocity" }

func (g *geysermc) search(context.Context, target, string, query, int) ([]project, bool, error) {
	return nil, false, nil
}

type geyserBuild struct {
	Build     int       `json:"build"`
	Time      time.Time `json:"time"`
	Channel   string    `json:"channel"`
	Downloads map[string]struct {
		Name   string `json:"name"`
		SHA256 string `json:"sha256"`
	} `json:"downloads"`
}

// convert reports false if there is no file for Velocity.
func (g *geysermc) convert(projectID, version string, b geyserBuild) (release, bool) {
	d, ok := b.Downloads["velocity"]
	if !ok || !isJar(d.Name) {
		return release{}, false
	}
	name := version + "-b" + strconv.Itoa(b.Build) // like the plugins call themselves
	channel := "release"
	if b.Channel != "default" {
		channel = "beta"
	}
	return release{ID: name, Name: name, Channel: channel, Published: b.Time, FileName: d.Name, Hash: d.SHA256, HashKind: "sha256",
		URL: g.base + "/" + projectID + "/versions/" + version + "/builds/" + strconv.Itoa(b.Build) + "/downloads/velocity"}, true
}

func (g *geysermc) project(id string) (project, error) {
	name, ok := geyserNames[id]
	if !ok {
		return project{}, g.notFound()
	}
	if id == broadcast {
		return project{ID: id, Name: name, URL: g.modrinth.page(broadcastID)}, nil
	}
	return project{ID: id, Name: name, URL: "https://geysermc.org/wiki/" + id}, nil
}

// geyserPage is how many builds are listed. There is a new one every few days.
const geyserPage = 25

func (g *geysermc) releases(ctx context.Context, _ target, _, projectID string) ([]release, error) {
	if _, err := g.project(projectID); err != nil {
		return nil, err
	}
	if projectID == broadcast {
		return g.modrinth.releases(ctx, forGeyser, "", broadcastID)
	}
	var in struct {
		Version string        `json:"version"`
		Builds  []geyserBuild `json:"builds"`
	}
	if err := g.call(ctx, g.base+"/"+projectID+"/versions/latest/builds", "", nil, &in); err != nil {
		return nil, err
	}
	out := []release{}
	for _, b := range in.Builds {
		if r, ok := g.convert(projectID, in.Version, b); ok && geyserVersion.MatchString(r.ID) {
			out = append(out, r)
		}
	}
	newestFirst(out)
	return out[:min(len(out), geyserPage)], nil
}

var geyserVersion = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+)*(?:-[A-Za-z]+)?)-b([0-9]+)$`)

func (g *geysermc) release(ctx context.Context, t target, _, projectID, versionID string) (p project, r release, fits bool, err error) {
	if p, err = g.project(projectID); err != nil {
		return p, r, false, err
	}
	if projectID == broadcast {
		_, r, fits, err = g.modrinth.release(ctx, forGeyser, "", broadcastID, versionID)
		return p, r, fits && g.supports(t), err
	}
	part := geyserVersion.FindStringSubmatch(versionID)
	if part == nil {
		return p, r, false, g.notFound()
	}
	var b geyserBuild
	if err := g.call(ctx, g.base+"/"+projectID+"/versions/"+part[1]+"/builds/"+part[2], "", nil, &b); err != nil {
		return p, r, false, err
	}
	r, fits = g.convert(projectID, part[1], b)
	return p, r, fits && g.supports(t), nil
}

func (g *geysermc) projects(_ context.Context, _ string, ids []string) (map[string]project, error) {
	out := map[string]project{}
	for _, id := range ids {
		if p, err := g.project(id); err == nil {
			out[id] = p
		}
	}
	return out, nil
}

func (g *geysermc) news(ctx context.Context, t target, _ string, items []item) (map[string]news, error) {
	return newsFromReleases(ctx, g, t, slices.Clone(items))
}
