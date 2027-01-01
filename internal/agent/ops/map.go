package ops

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image/png"
	"log/slog"
	"math"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"craftmatrix/internal/agent/core"
	"craftmatrix/internal/agent/ops/engine"
	"craftmatrix/internal/agent/ops/volume"
	"craftmatrix/internal/worldmap"
)

// The live map of a Java server. The control plane installs BlueMap under a
// name of its own, and that turns the map on. See internal/worldmap.

// inContainer is where a server has its volume.
const inContainer = "/data/"

// mapPlugin reports whether a list of plugins has the one for the map.
func mapPlugin(list []PluginFile) bool {
	return slices.ContainsFunc(list, func(p PluginFile) bool { return p.FileName == worldmap.FileName })
}

// mapSettings is the folder with the settings of BlueMap.
func (s Spec) mapSettings() string {
	if s.pluginDir() == "mods" {
		return "config/bluemap"
	}
	return "plugins/BlueMap"
}

// prepareMap writes the settings of BlueMap before a start, also for worlds
// that are new since the last one. Without a map, the server still works, so a
// problem does not stop it.
func (o *Ops) prepareMap(ctx context.Context, r Record) {
	state, err := o.store.plugins(r.Spec.VolumeName)
	if err == nil && !mapPlugin(state.Files) {
		return
	}
	var files map[string]string
	if err == nil {
		files, err = o.readTexts(ctx, r.volume(), []string{"server.properties"})
	}
	if err == nil {
		level := o.Import.LevelName(files["server.properties"])
		_, err = o.files.Do(ctx, r.volume(), volume.Request{Op: "map", Dir: r.Spec.mapSettings(), File: r.Spec.pluginDir() + "/" + worldmap.FileName, Names: []string{level}}, nil)
	}
	if err != nil {
		slog.Warn("the settings of the map could not be written", "instance", r.ID, "error", err)
	}
}

// dropMap deletes the map when its plugin is gone. The server may run again by
// now, but no longer with BlueMap.
func (o *Ops) dropMap(ctx context.Context, r Record, before []PluginFile) {
	now, err := o.store.plugins(r.Spec.VolumeName)
	if err == nil && (!mapPlugin(before) || mapPlugin(now.Files)) {
		return
	}
	if err == nil {
		_, err = o.files.Do(ctx, r.volume(), volume.Request{Op: "unmap", Dir: r.Spec.mapSettings()}, nil)
	}
	if err != nil {
		slog.Warn("the map of a server could not be deleted", "instance", r.ID, "error", err)
	}
}

func (o *Ops) forMap(i Record) error {
	if i.Spec.proxy() || i.Spec.bedrock() {
		return core.Refusef(400, "invalid_request", "Only a Java server has a map")
	}
	return nil
}

type mapPlayer struct {
	Name string  `json:"name"`
	UUID string  `json:"uuid"`
	Map  string  `json:"map"`
	X    float64 `json:"x"`
	Y    float64 `json:"y"`
	Z    float64 `json:"z"`
	Yaw  float64 `json:"yaw"`
}

type mapAnswer struct {
	Conflict *string        `json:"conflict"`
	Maps     []volume.World `json:"maps"`
	Players  []mapPlayer    `json:"players"`
}

// readMap asks the container of the server itself for the files, because that
// is many times faster than the volume tool. The server writes these files, so
// nothing in them is trusted, and only what was understood is passed on.
func (o *Ops) readMap(r *http.Request, i Record) (any, error) {
	if err := o.forMap(i); err != nil {
		return nil, err
	}
	ctx := r.Context()
	out := mapAnswer{Maps: []volume.World{}, Players: []mapPlayer{}}
	state, err := o.store.plugins(i.Spec.VolumeName)
	if err != nil {
		return nil, err
	}
	if !mapPlugin(state.Files) {
		out.Conflict, err = o.mapConflict(ctx, i)
		return out, err
	}
	c, err := o.engine.Inspect(ctx, containerName(i.ID))
	if engine.IsNotFound(err) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	b, err := o.mapFile(ctx, i, volume.MapList, 1<<20)
	if err != nil || b == nil {
		return out, err
	}
	var maps []volume.World
	if json.Unmarshal(b, &maps) != nil {
		return out, nil
	}
	for _, m := range maps {
		if worldmap.ID.MatchString(m.ID) && len(m.Dimension) <= 200 && len(out.Maps) < 50 {
			out.Maps = append(out.Maps, m)
		}
	}
	if !c.Up() {
		return out, nil // the file still has those from before
	}
	started, _ := time.Parse(time.RFC3339Nano, c.State.StartedAt)
	for _, m := range out.Maps {
		b, at, err := o.mapFileAt(ctx, i, volume.MapDir+"/maps/"+m.ID+"/live/players.json", 4<<20)
		if err != nil {
			return nil, err
		}
		if at.Before(started.Truncate(time.Second)) {
			continue
		}
		out.Players = append(out.Players, playersOn(m.ID, b)...)
	}
	return out, nil
}

// playersOn reads what BlueMap writes every few seconds.
func playersOn(id string, b []byte) (out []mapPlayer) {
	var in struct {
		Players []struct {
			Name, UUID string
			Foreign    bool
			Position   struct{ X, Y, Z float64 }
			Rotation   struct{ Yaw float64 }
		}
	}
	if json.Unmarshal(b, &in) != nil {
		return nil // it is being written right now
	}
	for _, p := range in.Players[:min(len(in.Players), 1000)] {
		if p.Foreign || p.Name == "" || len(p.Name) > 100 || len(p.UUID) > 36 {
			continue
		}
		tenth := func(v float64) float64 { return math.Round(v*10) / 10 }
		out = append(out, mapPlayer{plain(p.Name), p.UUID, id, tenth(p.Position.X), tenth(p.Position.Y), tenth(p.Position.Z), tenth(p.Rotation.Yaw)})
	}
	return out
}

// mapConflict says what would be in the way of the map: another BlueMap, or
// settings of one that was there before. Writing ours would destroy them.
func (o *Ops) mapConflict(ctx context.Context, i Record) (*string, error) {
	files, err := o.jars(ctx, i)
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		if strings.Contains(strings.ToLower(path.Base(f.Path)), "bluemap") {
			return new("plugin"), nil
		}
	}
	res, err := o.files.Do(ctx, i.volume(), volume.Request{Op: "stat", Paths: []string{i.Spec.mapSettings()}}, nil)
	if err != nil {
		return nil, err
	}
	if res.Files[0].Problem == "missing" {
		return nil, nil
	}
	return new("settings"), nil
}

func (o *Ops) mapFile(ctx context.Context, i Record, p string, most int64) ([]byte, error) {
	b, _, err := o.mapFileAt(ctx, i, p, most)
	return b, err
}

// mapFileAt returns nil if there is no such file, or if it is no file.
func (o *Ops) mapFileAt(ctx context.Context, i Record, p string, most int64) ([]byte, time.Time, error) {
	b, at, err := o.engine.ReadFileAt(ctx, containerName(i.ID), inContainer+p, most)
	if engine.IsNotFound(err) || errors.Is(err, engine.ErrNoFile) {
		return nil, at, nil
	}
	return b, at, err
}

// readMapTile answers with a picture, or with 204 where nothing is drawn.
func (o *Ops) readMapTile(w http.ResponseWriter, r *http.Request) {
	i, ok := o.store.get(r.PathValue("id"))
	if !ok || i.Deploying {
		core.WriteError(w, core.Refusef(404, "not_found", "This agent does not manage that instance"))
		return
	}
	if err := o.forMap(i); err != nil {
		core.WriteError(w, err)
		return
	}
	q := r.URL.Query()
	id := q.Get("map")
	level, err1 := strconv.Atoi(q.Get("level"))
	x, err2 := strconv.Atoi(q.Get("x"))
	z, err3 := strconv.Atoi(q.Get("z"))
	if errors.Join(err1, err2, err3) != nil || !worldmap.ID.MatchString(id) || level < 1 || level > worldmap.Levels || max(x, -x, z, -z) > worldmap.MaxTile {
		core.WriteError(w, core.Refusef(400, "invalid_request", "There is no such tile"))
		return
	}
	b, err := o.mapFile(r.Context(), i, volume.MapDir+"/maps/"+id+"/tiles/"+strconv.Itoa(level)+"/"+tilePath(x, z), worldmap.MaxTileBytes)
	if err != nil {
		core.WriteError(w, err)
		return
	}
	// The server could put anything in its place, such as a link to a secret.
	if c, err := png.DecodeConfig(bytes.NewReader(b)); err != nil || c.Width != worldmap.TileSize+1 || c.Height != 2*(worldmap.TileSize+1) {
		w.WriteHeader(204)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	_, _ = w.Write(b)
}

// tilePath is where BlueMap keeps a tile: a folder ends after each digit.
func tilePath(x, z int) string {
	var s strings.Builder
	for _, c := range "x" + strconv.Itoa(x) + "z" + strconv.Itoa(z) {
		s.WriteRune(c)
		if c >= '0' && c <= '9' {
			s.WriteByte('/')
		}
	}
	return strings.TrimSuffix(s.String(), "/") + ".png"
}
