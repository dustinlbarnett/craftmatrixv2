package plugins

import (
	"archive/zip"
	"cmp"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"craftmatrix/internal/lifecycle"
	"craftmatrix/internal/platform/httpapi"
)

// uploaded is the source of a server pack that a person has downloaded. It
// has its mods inside, so it needs neither a site nor a key.
const uploaded = "upload"

const (
	maxServerPack = 2 << 30
	quietUpload   = time.Minute // then the browser is gone
)

// ---------------------------------------------------------------- upload

// A file keeps its size in its name until it is complete.
func (s *store) part(id string, size int64) string {
	return filepath.Join(s.dir, "part-"+id+"-"+strconv.FormatInt(size, 10))
}

// findPart returns the file of an upload, its size so far and its final size.
func (s *store) findPart(id string) (path string, have, size int64, err error) {
	if !uuidPattern.MatchString(id) { // Glob would read more into it
		return "", 0, 0, packGone()
	}
	path = s.pack(uploaded, id)
	info, err := os.Stat(path)
	if err == nil {
		return path, info.Size(), info.Size(), nil
	}
	found, _ := filepath.Glob(filepath.Join(s.dir, "part-"+id+"-*"))
	if !errors.Is(err, fs.ErrNotExist) || len(found) != 1 {
		return "", 0, 0, packGone()
	}
	path = found[0]
	if info, err = os.Stat(path); err != nil {
		return "", 0, 0, packGone()
	}
	size, err = strconv.ParseInt(path[strings.LastIndex(path, "-")+1:], 10, 64)
	return path, info.Size(), size, err
}

func packGone() error {
	return httpapi.Fail(http.StatusNotFound, "not_found", "The server pack is not here any more. Uploads are kept for 24 hours, so choose the file again")
}

func (s *Service) createModpackFile(q *httpapi.Request) (any, error) {
	var in struct {
		Name string `json:"file_name"`
		Size int64  `json:"size_bytes"`
	}
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	if in.Size > maxServerPack {
		return nil, tooLarge(maxServerPack)
	}
	b := make([]byte, 16)
	rand.Read(b)
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	id := fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
	f, err := os.OpenFile(s.files.part(id, in.Size), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	return obj{"id": id, "upload_url": "/api/v1/modpack-files/" + id}, f.Close()
}

func (s *Service) modpackFileOffset(q *httpapi.Request) error {
	h := q.W.Header()
	h.Set("Tus-Resumable", "1.0.0")
	_, have, size, err := s.files.findPart(q.ID())
	if err != nil {
		return err
	}
	h.Set("Upload-Offset", strconv.FormatInt(have, 10))
	h.Set("Upload-Length", strconv.FormatInt(size, 10))
	q.W.WriteHeader(http.StatusOK)
	return nil
}

func (s *Service) modpackFileChunk(q *httpapi.Request) error {
	q.W.Header().Set("Tus-Resumable", "1.0.0")
	id := q.ID()
	if _, busy := s.receiving.LoadOrStore(id, true); busy {
		return httpapi.Conflict("offset_mismatch", "Another request still sends this file")
	}
	defer s.receiving.Delete(id)
	name, have, size, err := s.files.findPart(id)
	if err != nil {
		return err
	}
	if at, err := strconv.ParseInt(q.Header.Get("Upload-Offset"), 10, 64); err != nil || at != have || have == size {
		return httpapi.Conflict("offset_mismatch", fmt.Sprintf("The upload is at %d", have))
	}
	if q.ContentLength > size-have {
		return httpapi.Fail(http.StatusRequestEntityTooLarge, "too_large", "More bytes than announced")
	}
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, io.LimitReader(httpapi.NewPatient(q, quietUpload), size-have))
	have += n
	var disk *os.PathError
	if e := f.Close(); e != nil || errors.As(err, &disk) {
		return httpapi.Conflict("insufficient_capacity", "The control plane could not store the file: "+cmp.Or(e, err).Error())
	}
	if have == size {
		if err := os.Rename(name, s.files.pack(uploaded, id)); err != nil {
			return err
		}
	} else if err != nil {
		return httpapi.Invalid("The upload was interrupted") // it goes on after what is there
	}
	q.W.Header().Set("Upload-Offset", strconv.FormatInt(have, 10))
	q.W.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Service) getModpackFile(q *httpapi.Request) (any, error) {
	z, _, err := s.openServerPack(q.ID())
	if err != nil {
		return nil, err
	}
	defer z.Close()
	folder, err := serverFolder(&z.Reader)
	if err != nil {
		return nil, err
	}
	t, complete := findTarget(&z.Reader, folder)
	if complete || t.Software != "" && !runs(loaderName(t.Software)) {
		if err := t.check(); err != nil {
			return nil, err
		}
	}
	return obj{"complete": complete, "software": null(t.Software), "minecraft_version": null(t.Minecraft), "loader_version": null(t.Loader)}, nil
}

func (s *Service) openServerPack(id string) (*zip.ReadCloser, string, error) {
	name := s.files.pack(uploaded, id)
	now := time.Now()
	if !uuidPattern.MatchString(id) || os.Chtimes(name, now, now) != nil {
		return nil, "", packGone()
	}
	z, err := zip.OpenReader(name)
	if err != nil {
		return nil, "", damaged("it is not a zip archive")
	}
	return z, name, nil
}

var uuidPattern = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

// readServerPack is readPack for an upload.
func (s *Service) readServerPack(fileName, id string, target packTarget) (*pack, error) {
	z, name, err := s.openServerPack(id)
	if err != nil {
		return nil, err
	}
	defer z.Close()
	folder, err := serverFolder(&z.Reader)
	if err != nil {
		return nil, err
	}
	if target.Software == "" || target.Minecraft == "" {
		found, complete := findTarget(&z.Reader, folder)
		if !complete {
			return nil, httpapi.Invalid("The server pack does not say which loader and which version of Minecraft it needs. Say both")
		}
		target = found
	}
	if err := target.check(); err != nil {
		return nil, err
	}
	p := &pack{path: name, server: true, packTarget: target}
	p.project = project{ID: fileName, Name: packName(fileName)}
	p.release.ID = id
	if err := p.readOverrides(&z.Reader, folder); err != nil {
		return nil, err
	}
	p.finish()
	return p, nil
}

func (t packTarget) check() error {
	if name := loaderName(t.Software); !runs(name) {
		return wrongLoader(name)
	}
	return t.problem()
}

func loaderName(software string) string {
	i := slices.IndexFunc(loaderNames, func(n string) bool { return strings.EqualFold(n, software) })
	if i < 0 {
		return "an unknown loader"
	}
	return loaderNames[i]
}

// packName makes a name for people out of that of the file.
func packName(file string) string {
	name := strings.Join(strings.FieldsFunc(file[:max(0, len(file)-len(".zip"))], func(r rune) bool { return r == '_' || r == '+' || r == ' ' }), " ")
	if r := []rune(name); len(r) > 100 {
		name = string(r[:100])
	}
	return cmp.Or(name, "Server pack")
}

// ---------------------------------------------------------------- reading

// startsServer reports what a server pack brings to install and start its
// server by itself. Its scripts come from strangers and are never run, and the
// image brings the rest.
func startsServer(name string) bool {
	top, _, inFolder := strings.Cut(strings.ToLower(name), "/")
	if inFolder {
		return slices.Contains([]string{".fabric", ".quilt", ".mixin.out", "java", "jre", "jdk"}, top)
	}
	return slices.Contains([]string{".sh", ".bat", ".cmd", ".ps1", ".command", ".exe", ".log"}, path.Ext(top)) ||
		slices.Contains([]string{"variables.txt", "server-setup-config.yaml", "manifest.json", "modlist.html", "fabric-server-launcher.properties"}, top)
}

func slashed(name string) string { return strings.ReplaceAll(name, `\`, "/") }

// serverFolder finds where the server is in a server pack. Some have
// everything in one more folder.
func serverFolder(z *zip.Reader) (string, error) {
	if len(z.File) > maxPackEntries {
		return "", damaged("it has too many files")
	}
	mods, manifest, modrinth := map[string]int{}, false, false
	for _, f := range z.File {
		name := slashed(f.Name)
		manifest, modrinth = manifest || name == "manifest.json", modrinth || name == "modrinth.index.json"
		at := 0
		if !strings.HasPrefix(name, "mods/") {
			if at = strings.Index(name, "/mods/") + 1; at == 0 {
				continue
			}
		}
		if folder := name[:at]; strings.Count(folder, "/") <= 2 && isMod(name[at:]) {
			mods[cmp.Or(strings.TrimSuffix(folder, "/"), ".")]++
		}
	}
	best := ""
	for folder, n := range mods {
		if best == "" || n > mods[best] || n == mods[best] && folder < best {
			best = folder
		}
	}
	switch {
	case modrinth:
		return "", unsupportedPack("This is a pack from Modrinth. Search for it here, which needs no key")
	case manifest && (best == "" || best == "overrides"):
		return "", unsupportedPack("This is the file for players. It only lists its mods, but has none inside. On the page of the pack on CurseForge, open the same version and download its server pack")
	case best == "":
		return "", unsupportedPack("It has no mods inside. Some server packs only have a script that downloads them, and scripts of others are never run here")
	}
	return best, nil
}

const versionText = `[0-9]+\.[0-9]+(?:\.[0-9]+)*`

var (
	// settingLine is a line of a script or of its settings.
	settingLine = regexp.MustCompile(`(?m)^[ \t]*(?:export |set "?|SET "?|\$)?([A-Za-z_-]{3,40})[ \t]*[=:][ \t]*["']?([A-Za-z0-9][A-Za-z0-9.+_-]*)`)

	// These are in the names of files and in the scripts.
	neoForgeName = regexp.MustCompile(`neoforged/(?:neo)?forge/|neoforge-` + versionText)
	neoForgeAt   = regexp.MustCompile(`(?:neoforged/(?:neo)?forge/|neoforge-)(` + versionText + `(?:-` + versionText + `)?(?:-beta)?)`)
	forgeAt      = regexp.MustCompile(`(?:^|[^a-zA-Z])forge[/-](` + versionText + `)-(` + versionText + `)`)
	fabricAt     = regexp.MustCompile(`fabric-server-mc\.(` + versionText + `)-loader\.(` + versionText + `)-|fabricmc\.net/v2/versions/loader/(` + versionText + `)/(` + versionText + `)/`)
	fabricLoader = regexp.MustCompile(`net/fabricmc/fabric-loader/(` + versionText + `)/|fabric-loader-(` + versionText + `)\.jar`)
	quiltName    = regexp.MustCompile(`quilt-server-launch|org/quiltmc/quilt-loader/`)
	gameAt       = regexp.MustCompile(`minecraft_server\.(` + versionText + `)\.jar|net/fabricmc/intermediary/(` + versionText + `)/|net/minecraft/server/(` + versionText + `)[/-]|-mcversion (` + versionText + `)`)

	// modVersion is what many authors put into the names of their files.
	modVersion = regexp.MustCompile(`(?:^|[^0-9.])(1\.[0-9]{2}(?:\.[0-9]{1,2})?)(?:[^0-9.]|\.jar|$)`)
)

// findTarget finds out what a server pack is made for. There is no common
// format, so this looks at the files that the usual tools leave behind. It
// reports false if something is missing or only a guess.
func findTarget(z *zip.Reader, folder string) (packTarget, bool) {
	var t packTarget
	set := func(to *string, value string, ok bool) {
		if *to == "" && ok {
			*to = value
		}
	}
	loader := func(name, v string) {
		name = strings.ToLower(name)
		if !slices.ContainsFunc(loaderNames, func(n string) bool { return strings.EqualFold(n, name) }) {
			return
		}
		set(&t.Software, name, true)
		if t.Software != name || !loaderVersion.MatchString(v) || v[0] < '0' || v[0] > '9' {
			return
		}
		// Forge often has the version of Minecraft in front.
		if game, rest, ok := strings.Cut(v, "-"); ok && gameVersion.MatchString(game) && gameVersion.MatchString(rest) {
			set(&t.Minecraft, game, true)
			v = rest
		}
		set(&t.Loader, v, true)
	}
	game := func(v string) { set(&t.Minecraft, v, gameVersion.MatchString(v)) }

	var names, texts, mods []string
	var jars []*zip.File
	for _, f := range z.File {
		name := slashed(f.Name)
		if folder != "." {
			inner, ok := strings.CutPrefix(name, folder+"/")
			if !ok {
				continue
			}
			name = inner
		}
		switch {
		case isMod(name):
			mods, jars = append(mods, path.Base(name)), append(jars, f)
		case strings.HasPrefix(name, "libraries/"), !strings.Contains(name, "/"):
			names = append(names, name)
		}
		if strings.Contains(name, "/") || f.UncompressedSize64 > 1<<20 {
			continue
		}
		if name == "manifest.json" {
			var in curseManifest
			if readList(z, slashed(f.Name), &in) == nil {
				game(in.Minecraft.Version)
				for _, l := range in.Minecraft.Loaders {
					kind, v, _ := strings.Cut(l.ID, "-")
					loader(kind, v)
				}
			}
		}
		if slices.Contains([]string{".sh", ".bat", ".cmd", ".ps1", ".command", ".yaml", ".yml", ".cfg", ".conf", ".ini"}, strings.ToLower(path.Ext(name))) ||
			slices.Contains([]string{"variables.txt", "settings.txt", "server.txt"}, strings.ToLower(name)) {
			if text, err := readText(f); err == nil {
				texts = append(texts, text)
			}
		}
	}

	// What settings say goes first, since scripts can support several loaders.
	settings := map[string]string{}
	for _, text := range texts {
		for _, m := range settingLine.FindAllStringSubmatch(text, -1) {
			key := strings.ToLower(strings.NewReplacer("_", "", "-", "").Replace(m[1]))
			settings[key] = cmp.Or(settings[key], m[2])
		}
	}
	first := func(keys ...string) string {
		for _, k := range keys {
			if v := settings[k]; v != "" {
				return v
			}
		}
		return ""
	}
	game(first("minecraftversion", "mcversion", "mcver", "minecraftver"))
	loader(first("modloader", "modloadertype", "loadertype", "loader"), first("modloaderversion", "loaderversion"))
	for _, x := range []struct{ name, version string }{
		{"neoforge", first("neoforgeversion", "neoforgever")}, {"quilt", first("quiltloaderversion", "quiltversion")},
		{"forge", first("forgeversion", "forgever")}, {"fabric", first("fabricloaderversion", "fabricversion", "fabricloader")},
	} {
		if x.version != "" && x.version[0] >= '0' && x.version[0] <= '9' {
			loader(x.name, x.version)
		}
	}

	all := strings.Join(append(names, texts...), "\n")
	group := func(re *regexp.Regexp) []string {
		m := re.FindStringSubmatch(all)
		return slices.DeleteFunc(m[min(1, len(m)):], func(s string) bool { return s == "" })
	}
	if neoForgeName.MatchString(all) {
		loader("neoforge", strings.Join(group(neoForgeAt), ""))
	}
	if quiltName.MatchString(all) {
		loader("quilt", "")
	}
	if m := group(forgeAt); len(m) == 2 && !neoForgeName.MatchString(all) {
		game(m[0])
		loader("forge", m[1])
	}
	if m := group(fabricAt); len(m) == 2 {
		game(m[0])
		loader("fabric", m[1])
	}
	if m := group(fabricLoader); len(m) == 1 {
		loader("fabric", m[0])
	}
	if slices.Contains(names, "fabric-server-launch.jar") {
		loader("fabric", "")
	}
	if m := group(gameAt); len(m) == 1 {
		game(m[0])
	}
	if t.Software == "" {
		loader(loaderOfMods(jars), "")
	}
	loader(t.Software, first("modloaderversion", "loaderversion")) // if only the version was written there
	if t.Software == "neoforge" {
		game(lifecycle.NeoForgeGame(t.Loader))
	}
	if t.Minecraft != "" && t.Software != "" && t.Loader != "" {
		return t, true
	}
	if t.Minecraft == "" {
		t.Minecraft = commonVersion(mods)
	}
	return t, false
}

func readText(f *zip.File) (string, error) {
	r, err := f.Open()
	if err != nil {
		return "", err
	}
	defer r.Close()
	b, err := io.ReadAll(io.LimitReader(r, 1<<20))
	return string(b), err
}

// loaderOfMods asks a few small mods which loader they are made for.
func loaderOfMods(jars []*zip.File) string {
	jars = slices.DeleteFunc(slices.Clone(jars), func(f *zip.File) bool { return f.UncompressedSize64 > 4<<20 })
	slices.SortFunc(jars, func(a, b *zip.File) int { return cmp.Compare(a.UncompressedSize64, b.UncompressedSize64) })
	votes, best := map[string]int{}, ""
	for _, f := range jars[:min(len(jars), 15)] {
		text, err := readJar(f)
		if err != nil {
			continue
		}
		for name, file := range map[string]string{"fabric": "fabric.mod.json", "quilt": "quilt.mod.json", "forge": "META-INF/mods.toml", "neoforge": "META-INF/neoforge.mods.toml"} {
			if g, err := text.Open(file); err == nil {
				g.Close()
				votes[name]++
			}
		}
	}
	for _, name := range []string{"forge", "fabric", "neoforge", "quilt"} {
		if votes[name] > votes[best] {
			best = name
		}
	}
	return best
}

func readJar(f *zip.File) (*zip.Reader, error) {
	r, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	b, err := io.ReadAll(io.LimitReader(r, 4<<20))
	if err != nil {
		return nil, err
	}
	return zip.NewReader(strings.NewReader(string(b)), int64(len(b)))
}

// commonVersion is the version of Minecraft in the names of most mods.
func commonVersion(mods []string) string {
	votes, best := map[string]int{}, ""
	for _, name := range mods {
		if m := modVersion.FindStringSubmatch(name); m != nil {
			votes[m[1]]++
		}
	}
	for v, n := range votes {
		if n > votes[best] || n == votes[best] && compareVersions(v, best) > 0 {
			best = v
		}
	}
	return best
}
