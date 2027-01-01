package volume

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
)

// BlueMap draws the map of a server. Everything that it writes is in MapDir,
// which backups leave out: it can be large, and BlueMap can draw it again.
const (
	MapDir    = ".craftmatrix-map"
	MapList   = MapDir + "/maps.json"
	maxWorlds = 50
)

// World is one dimension that is drawn.
type World struct {
	ID        string `json:"id"`
	Dimension string `json:"dimension"`
	folder    string // as BlueMap wants it, in the volume
}

// mapFiles are the settings of BlueMap, apart from those of each world. It needs
// no web server, because the agent reads the files. It sends no statistics, and
// fetches no pictures of players.
var mapFiles = map[string]string{
	"core.conf": "accept-download: true\ndata: \"" + MapDir + "/data\"\nrender-thread-count: 1\nscan-for-mod-resources: true\nmetrics: false\n" +
		"log: {\n  file: \"" + MapDir + "/debug.log\"\n  append: false\n}\n",
	"webserver.conf": "enabled: false\n",
	"webapp.conf":    "enabled: false\nwebroot: \"" + MapDir + "/web\"\n",
	"plugin.conf": "live-player-markers: true\nhidden-game-modes: []\nhide-vanished: false\nhide-invisible: false\nhide-sneaking: false\n" +
		"hide-different-world: true\nskin-download: false\nwrite-players-interval: 3\n",
	"storages/file.conf": "storage-type: file\nroot: \"" + MapDir + "/maps\"\ncompression: gzip\n",
}

const managedNote = "# CraftMatrix writes this file again at each start.\n"

// prepareMap writes all settings of BlueMap to in.Dir. in.Names has the folder
// of the server's world, and in.File is BlueMap itself.
func prepareMap(root *os.Root, job string, in Request) error {
	if len(in.Names) != 1 || !Clean(in.Dir) || !Clean(in.Names[0]) || !Clean(in.File) {
		return errors.New("unsafe path")
	}
	masks, err := hasMasks(root, in.File)
	if err != nil {
		return err
	}
	// What is no longer a world must not stay.
	if err := removeFolder(root, in.Dir); err != nil {
		return err
	}
	worlds, err := findWorlds(root, in.Names[0])
	if err != nil {
		return err
	}
	list, err := json.Marshal(worlds)
	if err != nil {
		return err
	}
	writes := []Write{{Path: MapList, Text: string(list)}}
	for name, text := range mapFiles {
		writes = append(writes, Write{Path: in.Dir + "/" + name, Text: managedNote + text})
	}
	for n, w := range worlds {
		writes = append(writes, Write{Path: in.Dir + "/maps/" + w.ID + ".conf", Text: managedNote + w.settings(n, masks)})
	}
	for _, w := range writes {
		if err := write(root, job, w); err != nil {
			return fmt.Errorf("write %s: %w", w.Path, err)
		}
	}
	return nil
}

// hasMasks tells the two ways apart to leave out a part of a world. BlueMap has
// masks since 5.11, and no longer starts with the setting from before.
func hasMasks(root *os.Root, jar string) (bool, error) {
	f, err := root.Open(jar)
	if err != nil {
		return false, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return false, err
	}
	z, err := zip.NewReader(f, info.Size())
	if err != nil {
		return false, fmt.Errorf("read %s: %w", jar, err)
	}
	return slices.ContainsFunc(z.File, func(f *zip.File) bool { return strings.HasPrefix(f.Name, "de/bluecolored/bluemap/common/config/mask/") }), nil
}

func (w World) settings(sorting int, masks bool) string {
	quote := func(s string) string { b, _ := json.Marshal(s); return string(b) }
	s := fmt.Sprintf("world: %s\ndimension: %s\nname: %s\nsorting: %d\nenable-hires: false\nstorage: \"file\"\n", quote(w.folder), quote(w.Dimension), quote(w.ID), sorting)
	switch w.Dimension {
	case "minecraft:overworld":
		return s + "remove-caves-below-y: 55\n"
	case "minecraft:the_nether":
		// Without the roof, which is all that could be seen from above.
		s += "remove-caves-below-y: -10000\nambient-light: 0.6\n"
		if masks {
			return s + "render-mask: [ {}, { subtract: true, min-y: 90, max-y: 127 } ]\n"
		}
		return s + "max-y: 89\n"
	}
	return s + "remove-caves-below-y: -10000\nambient-light: 0.6\n"
}

// removeMap deletes the map and the settings in in.Dir.
func removeMap(root *os.Root, in Request) error {
	if !Clean(in.Dir) {
		return errors.New("unsafe path")
	}
	return errors.Join(removeFolder(root, in.Dir), removeFolder(root, MapDir))
}

// removeFolder deletes a folder, but follows no link to it.
func removeFolder(root *os.Root, p string) error {
	_, problem, err := look(root, p)
	switch {
	case err != nil || problem == "missing":
		return err
	case problem != "":
		return fmt.Errorf("the path %s contains a link", p)
	}
	return root.RemoveAll(p)
}

var notInID = regexp.MustCompile(`[^a-z0-9_-]+`)

// findWorlds looks for the dimensions of the world in the folder level. Since
// Minecraft 26.1 they are all in its folder dimensions. Before, only those of
// mods and data packs were. Paper then had the Nether and the End in folders
// next to the world.
func findWorlds(root *os.Root, level string) ([]World, error) {
	out := []World{}
	add := func(folder, dimension string) {
		name := strings.TrimPrefix(dimension, "minecraft:")
		id := notInID.ReplaceAllString(strings.ToLower(name), "_")
		if len(id) <= 100 && len(out) < maxWorlds && !slices.ContainsFunc(out, func(w World) bool { return w.ID == id }) {
			out = append(out, World{id, dimension, folder})
		}
	}
	has := func(p string) (bool, error) {
		info, problem, err := look(root, p)
		return err == nil && problem == "" && info.IsDir(), err
	}
	// Before its first start, a server has no world yet. After it, the folders of
	// the Nether and the End are there, and BlueMap waits for somebody to go.
	add(level, "minecraft:overworld")
	for _, x := range []struct{ folder, inside, dimension string }{
		{level + "_nether", "DIM-1", "minecraft:the_nether"}, {level, "DIM-1", "minecraft:the_nether"},
		{level, "dimensions/minecraft/the_nether", "minecraft:the_nether"},
		{level + "_the_end", "DIM1", "minecraft:the_end"}, {level, "DIM1", "minecraft:the_end"},
		{level, "dimensions/minecraft/the_end", "minecraft:the_end"},
	} {
		ok, err := has(x.folder + "/" + x.inside)
		if err != nil {
			return nil, err
		}
		if ok {
			add(x.folder, x.dimension)
		}
	}
	top := level + "/dimensions"
	if ok, err := has(top); err != nil || !ok {
		return out, err
	}
	return out, fs.WalkDir(root.FS(), top, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if gone(err) {
				return nil
			}
			return err
		}
		if !d.IsDir() {
			return nil
		}
		space, name, ok := strings.Cut(strings.TrimPrefix(p, top+"/"), "/")
		if !ok {
			return nil
		}
		if path.Base(p) == "region" {
			if dir := path.Dir(name); dir != "." {
				add(level, space+":"+dir)
			}
			return fs.SkipDir
		}
		if strings.Count(name, "/") > 4 {
			return fs.SkipDir
		}
		return nil
	})
}
