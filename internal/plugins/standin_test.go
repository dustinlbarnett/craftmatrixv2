package plugins

import (
	"archive/zip"
	"bytes"
	"cmp"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// standIn answers like the three sites, as far as this module uses them. The
// answers have the shape that the sites document.
type standIn struct {
	*httptest.Server
	mu       sync.Mutex
	key      string            // what CurseForge accepts
	noSearch bool              // CurseForge refuses searches with the key
	files    map[string][]byte // by path
	damaged  map[string]bool   // files that arrive with other content
	down     map[string]int    // status for every request to a source
	header   http.Header       // sent with that status
	requests []string          // "source path"
	agents   map[string]bool
	leaked   bool // the key reached something other than CurseForge
	extra    []standInVersion
	pictures map[string][]byte
	packs    map[string]standInPack // by "source version"
	page     int                    // projects on a page, 20 if it is 0
}

func (x *standIn) pages() int { return cmp.Or(x.page, 20) }

type standInVersion struct {
	source, project, id, version string
	channel                      string
	software                     []string
	minecraft                    []string
	needs                        []string
	conflicts                    []string
	manual                       string // where Hangar links to. For CurseForge, any text
	noHash                       bool
}

// The projects. Ids have the form that each site uses.
var standInNames = map[string]string{
	"hangar 11": "ViaVersion", "hangar 12": "ViaBackwards", "hangar 13": "Elsewhere", "hangar 14": "Busy",
	"modrinth LuckPerm": "LuckPerms", "modrinth wKkoqHrH": "Geyser", "modrinth Vcl7t1Oa": "MCXboxBroadcast", "modrinth ClientOn": "Shaders", "modrinth Rivalxxx": "Rival",
	"modrinth 8dI2tmqs": "FabricProxy-Lite", "modrinth P7dR8mSH": "Fabric API", "modrinth vDyrHl8l": "Proxy Compatible Forge",
	"curseforge 21": "WorldEdit", "curseforge 22": "NoTools", "curseforge 23": "WorldGuard",
	"geysermc geyser": "Geyser", "geysermc floodgate": "Floodgate",
	"modrinth swbUV1cr": "BlueMap", "modrinth Terralit": "Terralith", "modrinth FreshAni": "Fresh Animations", "curseforge 31": "Tree Feller", "curseforge 32": "Faithful",
	"modrinth Complemt": "Complementary", "curseforge 41": "Better Recipes",
}

// packsBy lists the packs that a source has of each kind.
var packsBy = map[string][]string{"modrinth datapack": {"Terralit"}, "modrinth minecraft": {"FreshAni"}, "curseforge datapack": {"31"}, "curseforge minecraft": {"32"}}

// What the sites sort by, and their own names for a category. The rest has
// 100, 200 or 300 downloads by site, changed on the first day and no category.
var standInFacts = map[string]struct {
	downloads, day int
	category       string
}{
	"hangar 11": {9000, 3, "gameplay"}, "hangar 12": {500, 9, "gameplay"}, "hangar 13": {100, 5, "admin_tools"},
	"modrinth LuckPerm": {7000, 4, "management"}, "modrinth Rivalxxx": {50, 8, "management"},
	"curseforge 21": {8000, 2, "world-generators"}, "curseforge 22": {300, 7, "admin-tools"}, "curseforge 23": {200, 6, "anti-griefing-tools"},
	"modrinth Terralit": {400, 1, "worldgen"}, "modrinth FreshAni": {400, 1, ""}, "curseforge 31": {900, 1, ""}, "curseforge 32": {900, 1, ""},
	"modrinth Complemt": {800, 1, "bloom"}, "curseforge 41": {600, 1, "recipes"},
}

var curseTestCategories = []string{"admin-tools", "anti-griefing-tools", "world-editing-and-management", "world-generators", "recipes", "scripts", "customization"}

// browse returns the ids that match, in the wanted order.
func browse(source, text, sort string, categories []string, ids ...string) []string {
	ids = slices.DeleteFunc(ids, func(id string) bool {
		k := source + " " + id
		return !strings.Contains(strings.ToLower(standInNames[k]), strings.ToLower(text)) ||
			len(categories) > 0 && !slices.Contains(categories, standInFacts[k].category)
	})
	slices.SortStableFunc(ids, func(a, b string) int {
		x, y := standInFacts[source+" "+a], standInFacts[source+" "+b]
		switch sort {
		case "downloads":
			return y.downloads - x.downloads
		case "updated":
			return y.day - x.day
		}
		return 0
	})
	return ids
}

func day(key string) string {
	return fmt.Sprintf("2026-02-%02dT00:00:00Z", max(1, standInFacts[key].day))
}

const mc = "1.21.4"

var standInVersions = []standInVersion{
	{source: "hangar", project: "11", id: "5.0", software: []string{"paper", "velocity"}},
	{source: "hangar", project: "11", id: "5.1", software: []string{"paper", "velocity"}},
	{source: "hangar", project: "11", id: "5.2-SNAPSHOT", channel: "Snapshot", software: []string{"paper", "velocity"}},
	{source: "hangar", project: "12", id: "5.1", software: []string{"paper"}, needs: []string{"11"}},
	{source: "hangar", project: "13", id: "1.0", software: []string{"paper"}, manual: "https://author.example/get"},
	{source: "modrinth", project: "LuckPerm", id: "luck0001", version: "5.4", software: []string{"bukkit", "fabric"}},
	{source: "modrinth", project: "LuckPerm", id: "luck0002", version: "5.5", software: []string{"paper", "fabric", "velocity"}},
	{source: "modrinth", project: "LuckPerm", id: "luck0003", version: "6.0", software: []string{"paper"}, minecraft: []string{"26.3"}},
	{source: "modrinth", project: "LuckPerm", id: "luckbare", version: "5.3", software: []string{"paper"}, noHash: true},
	{source: "modrinth", project: "Rivalxxx", id: "rival001", version: "1", software: []string{"paper"}, conflicts: []string{"LuckPerm"}},
	{source: "modrinth", project: "8dI2tmqs", id: "fabprox1", version: "2.9", software: []string{"fabric"}, needs: []string{"P7dR8mSH"}},
	{source: "modrinth", project: "P7dR8mSH", id: "fabapi01", version: "0.119", software: []string{"fabric"}},
	{source: "modrinth", project: "vDyrHl8l", id: "pcfneo01", version: "1.3", software: []string{"neoforge"}},
	{source: "curseforge", project: "21", id: "2101", version: "WorldEdit 7.3", software: []string{"paper"}},
	{source: "curseforge", project: "21", id: "2102", version: "WorldEdit 7.4", software: []string{"paper"}},
	{source: "curseforge", project: "22", id: "2201", version: "NoTools 1", software: []string{"paper"}, manual: "x"},
	{source: "modrinth", project: "Terralit", id: "terra001", version: "2.5", software: []string{"datapack"}},
	{source: "modrinth", project: "Terralit", id: "terra002", version: "2.6", software: []string{"datapack"}},
	{source: "modrinth", project: "Terralit", id: "terra003", version: "2.7", software: []string{"datapack"}, minecraft: []string{"26.3"}},
	{source: "modrinth", project: "Terralit", id: "terramod", version: "2.6", software: []string{"fabric"}},
	{source: "modrinth", project: "FreshAni", id: "fresh001", version: "1.9", software: []string{"minecraft"}},
	{source: "curseforge", project: "31", id: "3101", version: "Tree Feller 1", software: []string{"datapack"}},
	{source: "curseforge", project: "32", id: "3201", version: "Faithful 32x", software: []string{"minecraft"}},
	{source: "geysermc", project: "geyser", id: "2.13.0-b1357", software: []string{"velocity"}},
	{source: "geysermc", project: "geyser", id: "2.13.0-b1358", software: []string{"velocity"}},
	{source: "geysermc", project: "geyser", id: "2.13.0-b1359", channel: "experimental", software: []string{"velocity"}},
	{source: "geysermc", project: "floodgate", id: "2.2.5-b141", software: []string{"velocity"}},
	{source: "modrinth", project: "Vcl7t1Oa", id: "xbox0166", version: "166", software: []string{"geyser"}},
	{source: "modrinth", project: "Vcl7t1Oa", id: "xbox0167", version: "167", software: []string{"geyser"}},
	{source: "modrinth", project: "swbUV1cr", id: "blue0054", version: "5.4-paper", software: []string{"paper"}},
	{source: "modrinth", project: "swbUV1cr", id: "blue0515", version: "5.15-paper", software: []string{"paper"}},
	{source: "modrinth", project: "swbUV1cr", id: "blue0516", version: "5.16-paper", software: []string{"paper"}},
	{source: "modrinth", project: "swbUV1cr", id: "blue516f", version: "5.16-fabric", software: []string{"fabric"}, needs: []string{"P7dR8mSH"}},
	{source: "modrinth", project: "swbUV1cr", id: "blue054o", version: "5.4-forge", software: []string{"forge"}},
	{source: "modrinth", project: "swbUV1cr", id: "blue516n", version: "5.16-neoforge", software: []string{"neoforge"}},
	{source: "curseforge", project: "23", id: "2301", version: "WorldGuard 7", software: []string{"paper"}, needs: []string{"21"}},
}

const goodKey = "$2a$10$good"

func newStandIn(t *testing.T) *standIn {
	x := &standIn{key: goodKey, files: map[string][]byte{}, damaged: map[string]bool{}, down: map[string]int{}, header: http.Header{}, agents: map[string]bool{}}
	x.extra = []standInVersion{{source: "hangar", project: "14", id: "1.0", software: []string{"paper"}}}
	for n := range 30 {
		x.extra = append(x.extra, standInVersion{source: "hangar", project: "14", id: fmt.Sprint("b", n+1), channel: "Beta", software: []string{"paper"}})
	}
	x.Server = httptest.NewServer(x)
	t.Cleanup(x.Close)
	return x
}

// use points a service at the stand-in instead of the real sites.
func (x *standIn) use(s *Service) {
	for name, base := range map[string]*string{"hangar": &s.hangar.base, "modrinth": &s.modrinth.base, "curseforge": &s.curseforge.base, "geysermc": &s.geysermc.base} {
		*base = x.URL + "/" + name
		w := s.source(name).site()
		w.plain, w.files = true, []string{"127.0.0.1"}
		w.limit.SetLimit(1000)
		w.limit.SetBurst(1000)
		if w.pictures != nil {
			w.pictures.plain, w.pictures.files = true, []string{"127.0.0.1"}
		}
	}
	s.curseforge.pictures.files = []string{"localhost"}
	for _, w := range s.packFiles {
		w.plain, w.files = true, []string{"127.0.0.1"}
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	x.pictures = map[string][]byte{"ok.png": []byte("\x89PNG\r\n\x1a\n picture"), "bad.svg": []byte("<svg onload='x()'/>"), "big.png": append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, maxPicture)...)}
}

func (x *standIn) set(f func()) {
	x.mu.Lock()
	defer x.mu.Unlock()
	f()
}

func (x *standIn) count(prefix string) (n int) {
	x.set(func() {
		for _, r := range x.requests {
			if strings.HasPrefix(r, prefix) {
				n++
			}
		}
	})
	return n
}

func jar(content string) []byte {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	f, _ := z.Create("plugin.yml")
	f.Write([]byte("name: " + content))
	z.Close()
	return b.Bytes()
}

func (v standInVersion) file() string {
	ending := ".jar"
	if v.pack() != "" {
		ending = ".zip"
	}
	return strings.ReplaceAll(standInNames[v.source+" "+v.project], " ", "-") + " (" + v.id + ")" + ending
}
func (v standInVersion) pack() string {
	return map[string]string{"datapack": "data/", "minecraft": "assets/"}[v.software[0]]
}
func (v standInVersion) content() []byte {
	if p := v.pack(); p != "" {
		return zipped("pack.mcmeta", v.id, p+"x.json", "{}")
	}
	return jar(v.source + v.id)
}

// zipped makes a .zip file from names and contents.
func zipped(files ...string) []byte {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for n := 0; n < len(files); n += 2 {
		f, _ := z.Create(files[n])
		f.Write([]byte(files[n+1]))
	}
	z.Close()
	return b.Bytes()
}
func (v standInVersion) games() []string {
	if v.minecraft != nil {
		return v.minecraft
	}
	return []string{"1.21.3", mc}
}

func sum(kind string, b []byte) string {
	h := hashes[kind]()
	h.Write(b)
	return hex.EncodeToString(h.Sum(nil))
}

func (x *standIn) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	x.mu.Lock()
	defer x.mu.Unlock()
	source, path, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	x.requests = append(x.requests, source+" /"+path)
	x.agents[r.UserAgent()] = true
	fail := func(status int) { w.WriteHeader(status); w.Write([]byte(`{}`)) }
	key := r.Header.Get("x-api-key")
	if key != "" && source != "curseforge" {
		x.leaked = true
	}
	if code := x.down[source]; code != 0 {
		for k, v := range x.header {
			w.Header()[k] = v
		}
		fail(code)
		return
	}
	if source == "pictures" {
		if b := x.pictures[path]; b != nil {
			w.Write(b)
		} else {
			fail(404)
		}
		return
	}
	if source == "curseforge" && (key != x.key || x.noSearch && path == "mods/search") {
		fail(403)
		return
	}
	all := append(slices.Clone(standInVersions), x.extra...)
	at := func(v standInVersion) int {
		return slices.IndexFunc(all, func(o standInVersion) bool { return o.source == v.source && o.id == v.id && o.project == v.project })
	}
	date := func(v standInVersion) string {
		return time.Date(2026, 1, 1+at(v), 0, 0, 0, 0, time.UTC).Format("2006-01-02T15:04:05Z")
	}
	versions := func(ok func(v standInVersion) bool) []standInVersion {
		out := []standInVersion{}
		for _, v := range all {
			if v.source == source && ok(v) {
				out = append(out, v)
			}
		}
		return out
	}
	send := func(v any) { json.NewEncoder(w).Encode(v) }
	parts := strings.Split(path, "/")
	q := r.URL.Query()

	if x.pack(w, r, source, parts) {
		return
	}
	if parts[0] == "file" { // file/<project>/<version>
		v := versions(func(v standInVersion) bool { return v.project == parts[1] && v.id == parts[2] })[0]
		b := v.content()
		if x.damaged[v.id] {
			b[len(b)-30] ^= 1
		}
		w.Write(b)
		return
	}
	fileURL := func(v standInVersion) string { return x.URL + "/" + source + "/file/" + v.project + "/" + v.id }

	switch source {
	case "geysermc": // <project>/versions/latest/builds, or <project>/versions/<version>/builds/<build>
		builds, version := []obj{}, ""
		for _, v := range versions(func(v standInVersion) bool { return v.project == parts[0] }) {
			var number string
			version, number, _ = strings.Cut(v.id, "-b")
			n, _ := strconv.Atoi(number)
			one := obj{"build": n, "time": date(v), "channel": cmp.Or(v.channel, "default"), "promoted": false, "changes": []obj{},
				"downloads": obj{"velocity": obj{"name": v.project + "-velocity.jar", "sha256": sum("sha256", v.content())}, "spigot": obj{"name": "x.jar", "sha256": "0"}}}
			if len(parts) > 4 && parts[2] == version && parts[4] == number {
				if len(parts) > 5 {
					b := v.content()
					if x.damaged[v.id] {
						b[len(b)-30] ^= 1
					}
					w.Write(b)
				} else {
					send(one)
				}
				return
			}
			builds = append(builds, one)
		}
		if len(builds) == 0 || len(parts) > 4 {
			fail(404)
			return
		}
		send(obj{"project_id": parts[0], "project_name": parts[0], "version": version, "builds": builds})
	case "hangar":
		project := func(id string) obj {
			n, _ := strconv.Atoi(id)
			return obj{"id": n, "name": standInNames["hangar "+id], "namespace": obj{"owner": "someone", "slug": standInNames["hangar "+id]}, "description": "About it", "stats": obj{"downloads": standInFacts["hangar "+id].downloads}, "lastUpdated": day("hangar " + id), "avatarUrl": x.URL + "/pictures/ok.png"}
		}
		version := func(v standInVersion) obj {
			channel := v.channel
			if channel == "" {
				channel = "Release"
			}
			downloads, platforms, needs := obj{}, obj{}, obj{}
			for _, s := range v.software {
				p := strings.ToUpper(s)
				downloads[p] = obj{"fileInfo": obj{"name": v.file(), "sizeBytes": len(v.content()), "sha256Hash": sum("sha256", v.content())}, "externalUrl": nil, "downloadUrl": fileURL(v)}
				if v.manual != "" {
					downloads[p] = obj{"fileInfo": nil, "externalUrl": v.manual, "downloadUrl": nil}
				}
				platforms[p] = v.games()
				list := []obj{}
				for _, n := range v.needs {
					id, _ := strconv.Atoi(n)
					list = append(list, obj{"name": standInNames["hangar "+n], "projectId": id, "required": true, "externalUrl": nil, "platform": p})
				}
				needs[p] = list
			}
			return obj{"name": v.id, "createdAt": date(v), "visibility": "public", "channel": obj{"name": channel, "flags": []string{}}, "downloads": downloads,
				"platformDependencies": platforms, "pluginDependencies": needs}
		}
		switch {
		case path == "projects":
			ids := browse(source, q.Get("query"), strings.TrimPrefix(q.Get("sort"), "-"), q["category"], "11", "12", "13")
			from, _ := strconv.Atoi(q.Get("offset"))
			list := []obj{}
			for _, id := range ids[min(from, len(ids)):min(from+x.pages(), len(ids))] {
				list = append(list, project(id))
			}
			send(obj{"pagination": obj{"count": len(ids), "limit": 20, "offset": from}, "result": list})
		case standInNames["hangar "+parts[1]] == "":
			fail(404)
		case len(parts) == 2:
			send(project(parts[1]))
		default:
			list := []obj{}
			for _, v := range versions(func(v standInVersion) bool { return v.project == parts[1] && (len(parts) == 3 || v.id == parts[3]) }) {
				list = append(list, version(v))
			}
			if len(parts) == 3 {
				slices.Reverse(list) // newest first
				from, _ := strconv.Atoi(q.Get("offset"))
				from = min(from, len(list))
				send(obj{"pagination": obj{"count": len(list)}, "result": list[from:min(from+25, len(list))]})
			} else if len(list) == 0 {
				fail(404)
			} else {
				send(list[0])
			}
		}

	case "modrinth":
		project := func(id string) obj {
			return obj{"id": id, "project_id": id, "title": standInNames["modrinth "+id], "description": "About it",
				"downloads": standInFacts["modrinth "+id].downloads, "date_modified": day("modrinth " + id), "updated": day("modrinth " + id), "icon_url": nil}
		}
		version := func(v standInVersion) obj {
			needs := []obj{}
			for _, n := range v.needs {
				needs = append(needs, obj{"project_id": n, "version_id": nil, "file_name": nil, "dependency_type": "required"})
			}
			for _, n := range v.conflicts {
				needs = append(needs, obj{"project_id": n, "version_id": nil, "file_name": nil, "dependency_type": "incompatible"})
			}
			h := obj{"sha512": sum("sha512", v.content()), "sha1": sum("sha1", v.content())}
			if v.noHash {
				h = obj{}
			}
			return obj{"id": v.id, "project_id": v.project, "version_number": v.version, "version_type": "release", "date_published": date(v), "loaders": v.software,
				"game_versions": v.games(), "dependencies": needs, "files": []obj{
					{"hashes": obj{}, "url": "https://cdn.modrinth.com/sources.jar", "filename": "sources.jar", "primary": false, "size": 1, "file_type": "sources-jar"},
					{"hashes": h, "url": fileURL(v), "filename": v.file(), "primary": true, "size": len(v.content()), "file_type": nil}}}
		}
		switch parts[0] {
		case "search":
			list := []obj{}
			var facets [][]string
			json.Unmarshal([]byte(q.Get("facets")), &facets)
			var categories []string
			for _, f := range facets[1:] {
				if c, ok := strings.CutPrefix(f[0], "categories:"); ok {
					categories = append(categories, c)
				}
			}
			ids := []string{"LuckPerm", "Rivalxxx"}
			if facets[0][0] == "categories:datapack" {
				ids = packsBy["modrinth datapack"]
			} else if facets[0][0] == "project_type:resourcepack" {
				ids = packsBy["modrinth minecraft"]
			} else if facets[0][0] == "project_type:shader" {
				ids = []string{"Complemt"}
			}
			ids = browse(source, q.Get("query"), q.Get("index"), categories, slices.Clone(ids)...)
			from, _ := strconv.Atoi(q.Get("offset"))
			for _, id := range ids[min(from, len(ids)):min(from+x.pages(), len(ids))] {
				list = append(list, project(id))
			}
			send(obj{"hits": list, "offset": from, "limit": 20, "total_hits": len(ids)})
		case "projects":
			var ids []string
			json.Unmarshal([]byte(q.Get("ids")), &ids)
			list := []obj{}
			for _, id := range ids {
				list = append(list, project(id))
			}
			send(list)
		case "project":
			list := []obj{}
			for _, v := range versions(func(v standInVersion) bool { return v.project == parts[1] }) {
				list = append(list, version(v))
			}
			send(list)
		case "version":
			if v := versions(func(v standInVersion) bool { return v.id == parts[1] }); len(v) > 0 {
				send(version(v[0]))
			} else {
				fail(404)
			}
		}

	case "curseforge":
		mod := func(id string) obj {
			n, _ := strconv.Atoi(id)
			latest, class := []obj{}, 5
			for _, v := range versions(func(v standInVersion) bool { return v.project == id }) {
				file, _ := strconv.Atoi(v.id)
				class = map[string]int{"data/": 6945, "assets/": 12, "": 5}[v.pack()]
				latest = append(latest, obj{"gameVersion": mc, "fileId": file, "filename": v.file(), "releaseType": 1, "modLoader": nil})
			}
			return obj{"id": n, "name": standInNames["curseforge "+id], "summary": "About it", "classId": class, "downloadCount": standInFacts["curseforge "+id].downloads, "dateModified": day("curseforge " + id), "logo": obj{"thumbnailUrl": strings.Replace(x.URL, "127.0.0.1", "localhost", 1) + "/pictures/ok.png"},
				"links": obj{"websiteUrl": "https://www.curseforge.com/minecraft/bukkit-plugins/" + id}, "latestFilesIndexes": latest}
		}
		file := func(v standInVersion) obj {
			id, _ := strconv.Atoi(v.id)
			modID, _ := strconv.Atoi(v.project)
			needs := []obj{}
			for _, n := range v.needs {
				m, _ := strconv.Atoi(n)
				needs = append(needs, obj{"modId": m, "relationType": 3})
			}
			f := obj{"id": id, "modId": modID, "isAvailable": true, "displayName": v.version, "fileName": v.file(), "releaseType": 1, "fileDate": date(v), "fileLength": len(v.content()),
				"downloadUrl": fileURL(v), "gameVersions": v.games(), "dependencies": needs, "hashes": []obj{{"value": "00", "algo": 2}, {"value": sum("sha1", v.content()), "algo": 1}}}
			if v.manual != "" {
				f["downloadUrl"] = nil
			}
			return f
		}
		var in struct {
			Mods  []int `json:"modIds"`
			Files []int `json:"fileIds"`
		}
		json.NewDecoder(r.Body).Decode(&in)
		list := []obj{}
		switch {
		case parts[0] == "games":
			send(obj{"data": obj{"id": 432}})
		case path == "mods":
			for _, id := range in.Mods {
				list = append(list, mod(strconv.Itoa(id)))
			}
			send(obj{"data": list})
		case path == "mods/search":
			var categories []string
			var numbers []int
			json.Unmarshal([]byte(q.Get("categoryIds")), &numbers)
			for _, n := range numbers {
				categories = append(categories, curseTestCategories[n-100])
			}
			ids := []string{"21", "22", "23"}
			switch q.Get("classId") {
			case "6945":
				ids = packsBy["curseforge datapack"]
			case "12":
				ids = packsBy["curseforge minecraft"]
			case "106": // customization, by its place in curseTestCategories
				ids = []string{"41"}
			}
			ids = browse(source, q.Get("searchFilter"), map[string]string{"3": "updated", "6": "downloads"}[q.Get("sortField")], categories, slices.Clone(ids)...)
			from, _ := strconv.Atoi(q.Get("index"))
			for _, id := range ids[min(from, len(ids)):min(from+x.pages(), len(ids))] {
				list = append(list, mod(id))
			}
			send(obj{"data": list, "pagination": obj{"index": from, "pageSize": 20, "resultCount": len(list), "totalCount": len(ids)}})
		case path == "categories":
			for n, slug := range curseTestCategories {
				list = append(list, obj{"id": 100 + n, "slug": slug, "classId": 5})
			}
			send(obj{"data": list})
		case path == "mods/files":
			for _, v := range versions(func(v standInVersion) bool { n, _ := strconv.Atoi(v.id); return slices.Contains(in.Files, n) }) {
				list = append(list, file(v))
			}
			send(obj{"data": list})
		default: // mods/<id>/files[/<file>]
			for _, v := range versions(func(v standInVersion) bool { return v.project == parts[1] && (len(parts) == 3 || v.id == parts[3]) }) {
				list = append(list, file(v))
			}
			if len(parts) == 3 {
				send(obj{"data": list, "pagination": obj{"totalCount": len(list)}})
			} else if len(list) == 0 {
				fail(404)
			} else {
				send(obj{"data": list[0]})
			}
		}
	}
}
