package plugins

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"craftmatrix/internal/hosts/agentapi"
	"craftmatrix/internal/lifecycle"
	"craftmatrix/internal/platform/httpapi"
	"craftmatrix/internal/worldmap"
	"craftmatrix/lobby"
)

// The live map is BlueMap from Modrinth, installed under a name of our own. The
// agent recognizes the name, writes the settings and reads what is drawn.

// blueMap is its id on Modrinth.
const blueMap = "swbUV1cr"

var mapNumber = regexp.MustCompile(`^(\d{1,4})\.(\d{1,4})`) // such as 5.16-paper

// mapRelease makes a version of BlueMap one of the project for the map. It
// reports false for those that cannot leave out the 3D models.
func mapRelease(r release) (release, bool) {
	r.FileName = worldmap.FileName
	r.Needs = slices.Clone(r.Needs)
	for n := range r.Needs {
		r.Needs[n].Source = "modrinth"
	}
	v := mapNumber.FindStringSubmatch(r.Name)
	if v == nil {
		return r, false
	}
	major, _ := strconv.Atoi(v[1])
	minor, _ := strconv.Atoi(v[2])
	return r, major > worldmap.OldestMajor || major == worldmap.OldestMajor && minor >= worldmap.OldestMinor
}

func (o *ourOwn) mapReleases(ctx context.Context, t target) ([]release, error) {
	if !t.javaServer() {
		return nil, nil
	}
	list, err := o.modrinth.releases(ctx, t, "", blueMap)
	out := []release{}
	for _, r := range list {
		if r, ok := mapRelease(r); ok {
			out = append(out, r)
		}
	}
	return out, err
}

func (o *ourOwn) mapVersion(ctx context.Context, t target, versionID string) (project, release, bool, error) {
	p, r, fits, err := o.modrinth.release(ctx, t, "", blueMap, versionID)
	if err != nil {
		return p, r, false, err
	}
	p.ID, p.Name = worldmap.Project, "BlueMap"
	r, ok := mapRelease(r)
	return p, r, ok && fits && t.javaServer(), nil
}

func (t target) javaServer() bool {
	return t.Software == "paper" || t.Software == "fabric" || t.Software == "forge"
}

// liveMap is the LiveMap schema, and with conflict that of the agent.
type liveMap struct {
	State    string          `json:"state"`
	Maps     json.RawMessage `json:"maps"`
	Players  json.RawMessage `json:"players"`
	Conflict *string         `json:"conflict,omitempty"`
}

func (s *Service) hostOf(ctx context.Context, x server) (*agentapi.Client, error) {
	if !x.Online {
		return nil, httpapi.Conflict("host_offline", "The host of "+x.Name+" is not reachable")
	}
	c, err := s.Agents.Client(ctx, x.HostID)
	if err != nil {
		return nil, hostError(err)
	}
	return c, nil
}

// askMap asks the agent, without State.
func (s *Service) askMap(ctx context.Context, x server) (out liveMap, err error) {
	ctx, cancel := context.WithTimeout(ctx, apiTimeout)
	defer cancel()
	c, err := s.hostOf(ctx, x)
	if err != nil {
		return out, err
	}
	if err := c.Call(ctx, "GET", "/instances/"+x.ID+"/map", nil, &out); err != nil {
		return out, hostError(err)
	}
	return out, nil
}

func (s *Service) getMap(q *httpapi.Request) (any, error) {
	ctx, none := q.Context(), json.RawMessage("[]")
	x, err := getServer(ctx, s.Pool, q.ID())
	if err != nil {
		return nil, err
	}
	if !x.target().javaServer() {
		return liveMap{State: "not_supported", Maps: none, Players: none}, nil
	}
	r, err := load(ctx, s.Pool, *x.VolumeID)
	if err != nil {
		return nil, err
	}
	on := func(list []item) bool {
		at := find(list, lobby.Source, worldmap.Project)
		return at >= 0 && list[at].Enabled
	}
	switch {
	case on(r.Active):
		out, err := s.askMap(ctx, x)
		out.State, out.Conflict = "on", nil
		return out, err
	case on(r.base()):
		return liveMap{State: "waiting", Maps: none, Players: none}, nil
	}
	return liveMap{State: "off", Maps: none, Players: none}, nil
}

func (s *Service) updateMap(q *httpapi.Request) (any, error) {
	var in struct {
		Enabled bool `json:"enabled"`
		EULA    bool `json:"eula_accepted"`
		Restart bool `json:"restart"`
		Warning *int `json:"warning_seconds"`
	}
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	ctx := q.Context()
	x, err := getServer(ctx, s.Pool, q.ID())
	if err != nil {
		return nil, err
	}
	if !x.target().javaServer() {
		return nil, httpapi.Conflict("unsupported_software", "Only Java servers have a map")
	}
	if err := x.available(); err != nil {
		return nil, err
	}
	r, err := load(ctx, s.Pool, *x.VolumeID)
	if err != nil {
		return nil, err
	}
	at := find(r.base(), lobby.Source, worldmap.Project)
	change := lifecycle.PluginChange{Action: "remove", Source: lobby.Source, ProjectID: worldmap.Project}
	changes := []lifecycle.PluginChange{}
	switch {
	case !in.Enabled && at < 0:
		return nil, httpapi.Conflict("wrong_state", "The map is off already, or will be after the next restart")
	case !in.Enabled:
		changes = append(changes, change)
	case !in.EULA:
		return nil, httpapi.Conflict("eula_not_accepted", "The map needs files of the game, so accept the Minecraft EULA first")
	case at >= 0 && r.base()[at].Enabled:
		return nil, httpapi.Conflict("wrong_state", "The map is on already, or will be after the next restart")
	case at >= 0:
		change.Action = "enable"
		changes = append(changes, change)
	default:
		if changes, err = s.installMap(ctx, x, r.base()); err != nil {
			return nil, err
		}
	}
	return s.apply(q, x, r, changeBody{Changes: changes, Restart: in.Restart, Warning: in.Warning}, true)
}

// installMap finds what to install for the map.
func (s *Service) installMap(ctx context.Context, x server, base []item) ([]lifecycle.PluginChange, error) {
	// This also fails if the agent is too old to read a map.
	now, err := s.askMap(ctx, x)
	if err != nil {
		return nil, err
	}
	// BlueMap from a source may still wait for a restart.
	for _, i := range base {
		if strings.Contains(word(i.name()), "bluemap") || strings.Contains(word(i.FileName), "bluemap") {
			now.Conflict = new("plugin")
		}
	}
	if now.Conflict != nil {
		if *now.Conflict == "settings" {
			return nil, httpapi.Conflict("conflict", "An earlier BlueMap has left its settings on this server, and the map would replace them. Move or delete its folder under Files first")
		}
		return nil, httpapi.Conflict("conflict", "BlueMap is installed on this server already. Remove it first, because the map brings its own and replaces its settings")
	}
	all, err := s.access(ctx, s.Pool)
	if err != nil {
		return nil, err
	}
	if _, err := s.open(all["modrinth"]); err != nil {
		return nil, err
	}
	list, err := s.ourOwn.mapReleases(ctx, x.target())
	if err != nil {
		return nil, err
	}
	best := newest(list)
	if best == nil {
		return nil, httpapi.Conflict("plugin_incompatible", "There is no version of BlueMap for "+x.Software+" "+x.target().Version+" that can draw this map")
	}
	out := []lifecycle.PluginChange{{Action: "install", Source: lobby.Source, ProjectID: worldmap.Project, VersionID: best.ID}}
	for _, n := range best.Needs {
		if !n.Required {
			continue
		}
		others, err := s.otherFiles(ctx, x)
		if err != nil {
			return nil, hostError(err)
		}
		if newKnown(base, others).has("modrinth", n.ProjectID, n.Name) {
			continue
		}
		if at := find(base, "modrinth", n.ProjectID); at >= 0 {
			out = append(out, lifecycle.PluginChange{Action: "enable", Source: "modrinth", ProjectID: n.ProjectID})
			continue
		}
		list, err := s.modrinth.releases(ctx, x.target(), "", n.ProjectID)
		if err != nil {
			return nil, err
		}
		if r := newest(list); r != nil { // otherwise the check for what is missing says so
			out = append(out, lifecycle.PluginChange{Action: "install", Source: "modrinth", ProjectID: n.ProjectID, VersionID: r.ID})
		}
	}
	return out, nil
}

// newest prefers a finished version. The list has the newest first.
func newest(list []release) *release {
	for _, finished := range []bool{true, false} {
		for n := range list {
			if list[n].ManualURL == "" && (!finished || list[n].Channel == "release") {
				return &list[n]
			}
		}
	}
	return nil
}

func (s *Service) getMapTile(q *httpapi.Request) error {
	ctx, cancel := context.WithTimeout(q.Context(), apiTimeout)
	defer cancel()
	x, err := getServer(ctx, s.Pool, q.ID())
	if err != nil {
		return err
	}
	c, err := s.hostOf(ctx, x)
	if err != nil {
		return err
	}
	ask := url.Values{}
	for _, name := range []string{"map", "level", "x", "z"} {
		ask.Set(name, *q.Query(name))
	}
	res, err := c.Send(ctx, "GET", "/instances/"+x.ID+"/map/tile?"+ask.Encode(), nil, nil)
	if err != nil {
		return hostError(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, worldmap.MaxTileBytes+1))
	if err != nil {
		return hostError(err)
	}
	h := q.W.Header()
	h.Set("Cache-Control", "private, max-age=30")
	if res.StatusCode == http.StatusNoContent {
		q.W.WriteHeader(http.StatusNoContent)
		return nil
	}
	if len(b) > worldmap.MaxTileBytes || http.DetectContentType(b) != "image/png" {
		return httpapi.NotFound("picture that can be shown")
	}
	h.Set("Content-Type", "image/png")
	h.Set("Content-Length", strconv.Itoa(len(b)))
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	_, err = q.W.Write(b)
	return err
}
