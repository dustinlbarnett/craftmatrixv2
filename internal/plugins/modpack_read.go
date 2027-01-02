package plugins

import (
	"archive/tar"
	"archive/zip"
	"cmp"
	"compress/gzip"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"craftmatrix/internal/lifecycle"
	"craftmatrix/internal/platform/httpapi"
)

const (
	maxPack    = 1 << 30   // the file of a pack
	maxPackMod = 256 << 20 // one mod. The host has the same limit
	// The host has limits for what the other files of a pack may be too.
	maxPackFiles    = 2 << 30
	maxPackUnpacked = 4 << 30
	maxPackEntries  = 100_000
	maxPackList     = 16 << 20
)

// packTarget is what a pack is made for.
type packTarget struct {
	Software  string `json:"software"` // fabric or forge
	Minecraft string `json:"minecraft"`
	Loader    string `json:"loader"` // its version, or empty for the newest one
}

// pack is a modpack that was read, with what a server gets from it.
type pack struct {
	project project
	release packRelease
	packTarget
	mods []packMod

	path   string            // of the downloaded file
	once   bool              // the file must not be kept
	server bool              // a server pack, which has more in it than needed
	inside map[string]string // files of the server by path, and their names in the pack
	extra  map[string]release
	bytes  int64 // of both, unpacked
	// properties are entries of server.properties that change the game.
	properties map[string]string
}

// packMod is one mod of a pack. Its item is complete except for the hash.
type packMod struct {
	item
	name, page string // from CurseForge, only to show them
	from       release
	inside     string // name in the pack, instead of from
	sha1       string
	clientOnly bool
	install    bool // unless somebody says otherwise

	// For an update of the pack
	kept    bool   // the server has this very file
	change  string // new, updated or same
	off     bool   // the version before is turned off
	leftOut bool   // the server had it once, or nobody wanted it
}

func (m packMod) label() string { return cmp.Or(m.name, m.item.name()) }

// drop deletes the file of a pack that must not be kept.
func (p *pack) drop() {
	if p.once {
		os.Remove(p.path)
	}
}

// readPack downloads a pack and reads it. The file is kept for a day, so that
// it is not downloaded again, but not from CurseForge, whose terms forbid that.
// The caller drops the pack when it no longer needs the file. An upload can need
// the target, if it does not say that itself.
func (s *Service) readPack(ctx context.Context, source, projectID, versionID string, target packTarget) (_ *pack, err error) {
	if source == uploaded {
		return s.readServerPack(projectID, versionID, target)
	}
	all, err := s.access(ctx, s.Pool)
	if err != nil {
		return nil, err
	}
	key, err := s.open(all[source])
	if err != nil {
		return nil, err
	}
	src := s.packSource(source)
	p := &pack{path: s.files.pack(source, versionID)}
	keep := source != "curseforge"
	if p.project, p.release, err = src.packRelease(ctx, key, projectID, versionID); err != nil {
		return nil, err
	}
	if problem := p.release.problem(); problem != nil && *problem == "loader" {
		return nil, wrongLoader(p.release.Loader)
	}
	now := time.Now()
	if !keep || os.Chtimes(p.path, now, now) != nil { // it is not there yet
		if p.release.ManualURL != "" {
			e := httpapi.Conflict("plugin_manual_download", "The author of "+p.project.Name+" does not let other programs download it, so it cannot be installed here")
			e.Details = obj{"url": p.release.ManualURL}
			return nil, e
		}
		var got received // the deferred function needs the err of the whole function
		if got, err = s.files.download(ctx, s.packFiles[source], key, p.release.release, maxPack); err != nil {
			return nil, err
		}
		if !keep {
			p.path, p.once = got.path, true
			defer func() {
				if err != nil {
					p.drop()
				}
			}()
		} else if err := os.Rename(got.path, p.path); err != nil {
			got.drop()
			return nil, err
		}
	}
	z, err := zip.OpenReader(p.path)
	if err != nil {
		return nil, damaged("it is not a zip archive")
	}
	defer z.Close()
	if source == "modrinth" {
		err = p.readModrinth(&z.Reader, s.packFiles[source])
	} else {
		err = p.readCurseForge(&z.Reader)
	}
	if err != nil {
		return nil, err
	}
	if err := src.describePack(ctx, key, p); err != nil {
		return nil, err
	}
	if source == "curseforge" && all["modrinth"].Enabled {
		// CurseForge often does not say what only works in the game itself.
		if err := s.modrinth.recognize(ctx, p); err != nil && ctx.Err() != nil {
			return nil, err
		}
	}
	p.finish()
	return p, nil
}

func damaged(why string) error {
	return httpapi.Conflict("archive_invalid", "The pack cannot be read: "+why)
}

func wrongLoader(name string) error {
	return unsupportedPack("This version is made for " + name + ", which cannot run here. Packs for Fabric and Forge can")
}

var gameVersion = regexp.MustCompile(`^[0-9]+(\.[0-9]+){1,3}$`)
var loaderVersion = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.+_-]{0,63}$`)

func compareVersions(a, b string) int { return lifecycle.CompareVersions(a, b) }

func tooOld(software, version string) bool { return lifecycle.TooOld(software, version) }

// runsOn stores what the pack is made for. loaders are the versions by name.
func (p *pack) runsOn(minecraft string, loaders map[string]string) error {
	for _, name := range loaderNames[:2] {
		if v := loaders[strings.ToLower(name)]; v != "" {
			p.Software, p.Loader = strings.ToLower(name), strings.TrimPrefix(v, minecraft+"-")
		}
	}
	switch {
	case p.Software == "" && loaders["neoforge"] != "":
		return wrongLoader("NeoForge")
	case p.Software == "" && loaders["quilt"] != "":
		return wrongLoader("Quilt")
	case p.Software == "":
		return unsupportedPack("This version names no mod loader that can run here. Packs for Fabric and Forge can")
	case !loaderVersion.MatchString(p.Loader):
		return damaged("it names no valid version of its loader")
	}
	p.Minecraft = minecraft
	return p.problem()
}

// problem says why nothing with this target can run here.
func (t packTarget) problem() error {
	switch {
	case !gameVersion.MatchString(t.Minecraft):
		return unsupportedPack("This version is made for a test version of Minecraft")
	case tooOld(t.Software, t.Minecraft):
		return unsupportedPack("This version is made for Minecraft " + t.Minecraft + ", which is too old to run here")
	}
	return nil
}

func readList(z *zip.Reader, name string, to any) error {
	f, err := z.Open(name)
	if err != nil {
		return damaged("it has no " + name)
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxPackList))
	if err != nil || json.Unmarshal(b, to) != nil {
		return damaged(name + " is damaged")
	}
	return nil
}

// modrinthPath finds the ids in the address of a file.
var modrinthPath = regexp.MustCompile(`/data/([0-9A-Za-z]{8})/versions/([0-9A-Za-z]{8})/[^/]+$`)

// readModrinth reads https://support.modrinth.com/en/articles/8802351.
func (p *pack) readModrinth(z *zip.Reader, w *web) error {
	var in struct {
		Format int    `json:"formatVersion"`
		Game   string `json:"game"`
		Files  []struct {
			Path   string `json:"path"`
			Hashes struct {
				SHA1   string `json:"sha1"`
				SHA512 string `json:"sha512"`
			} `json:"hashes"`
			Env struct {
				Server string `json:"server"`
			} `json:"env"`
			Downloads []string `json:"downloads"`
			Size      int64    `json:"fileSize"`
		} `json:"files"`
		Needs map[string]string `json:"dependencies"`
	}
	if err := readList(z, "modrinth.index.json", &in); err != nil {
		return err
	}
	if in.Format != 1 || in.Game != "minecraft" {
		return damaged("it has a format that this version does not know")
	}
	if err := p.runsOn(in.Needs["minecraft"], map[string]string{"fabric": in.Needs["fabric-loader"], "forge": in.Needs["forge"],
		"neoforge": in.Needs["neoforge"], "quilt": in.Needs["quilt-loader"]}); err != nil {
		return err
	}
	if err := p.readOverrides(z, "overrides", "server-overrides"); err != nil {
		return err
	}
	for _, f := range in.Files {
		name, err := packPath(f.Path)
		if err != nil {
			return err
		}
		m := packMod{from: release{FileName: path.Base(name), Size: f.Size, Hash: f.Hashes.SHA512, HashKind: "sha512"},
			sha1: strings.ToLower(f.Hashes.SHA1), clientOnly: f.Env.Server == "unsupported"}
		for _, u := range f.Downloads {
			if w.trustedText(u) {
				m.from.URL = u
				break
			}
		}
		if m.from.URL == "" {
			if len(f.Downloads) == 0 {
				return damaged("it does not say where " + name + " comes from")
			}
			m.from.ManualURL = link(f.Downloads[0], "")
		}
		if isMod(name) {
			m.Size = f.Size
			if u, err := url.Parse(m.from.URL); err == nil {
				if ids := modrinthPath.FindStringSubmatch(u.Path); ids != nil {
					m.Source, m.ProjectID, m.VersionID = "modrinth", ids[1], ids[2]
				}
			}
			p.mods = append(p.mods, m)
			continue
		}
		if m.clientOnly || notForServer(name) || m.from.URL == "" {
			continue
		}
		p.extra[name] = m.from
		delete(p.inside, name)
		p.bytes += f.Size
	}
	return nil
}

// curseManifest is the export format of the CurseForge app.
type curseManifest struct {
	Minecraft struct {
		Version string `json:"version"`
		Loaders []struct {
			ID      string `json:"id"`
			Primary bool   `json:"primary"`
		} `json:"modLoaders"`
	} `json:"minecraft"`
	Files []struct {
		Project int64 `json:"projectID"`
		File    int64 `json:"fileID"`
	} `json:"files"`
	Overrides string `json:"overrides"`
}

func (p *pack) readCurseForge(z *zip.Reader) error {
	var in curseManifest
	if err := readList(z, "manifest.json", &in); err != nil {
		return err
	}
	loaders := map[string]string{}
	for _, l := range in.Minecraft.Loaders {
		name, version, _ := strings.Cut(l.ID, "-")
		if l.Primary || len(in.Minecraft.Loaders) == 1 {
			loaders[strings.ToLower(name)] = version
		}
	}
	if err := p.runsOn(in.Minecraft.Version, loaders); err != nil {
		return err
	}
	if err := p.readOverrides(z, cmp.Or(strings.Trim(in.Overrides, "/"), "overrides")); err != nil {
		return err
	}
	for _, f := range in.Files {
		p.mods = append(p.mods, packMod{item: item{Source: "curseforge", ProjectID: strconv.FormatInt(f.Project, 10), VersionID: strconv.FormatInt(f.File, 10)}})
	}
	return nil
}

// packPath checks a path in a pack. Some tools write them like Windows does.
func packPath(name string) (string, error) {
	name = strings.TrimPrefix(strings.ReplaceAll(name, `\`, "/"), "./")
	if !fs.ValidPath(name) || name == "." || strings.ToValidUTF8(name, "") != name || strings.ContainsFunc(name, func(r rune) bool { return r < ' ' || r == 0x7f }) {
		return "", damaged(fmt.Sprintf("it has a file with the name %q", name))
	}
	return name, nil
}

func isMod(name string) bool { return strings.HasPrefix(name, "mods/") && isJar(name) }

var (
	// What only the game itself uses, by its first folder.
	clientFolders = []string{"resourcepacks", "shaderpacks", "saves", "screenshots", "logs", "crash-reports"}
	// What the image or the platform writes.
	platformFolders = []string{"cache", "libraries", "versions"}
	platformFiles   = []string{"eula.txt", "server.properties", "user_jvm_args.txt", "ops.json", "whitelist.json", "banned-players.json", "banned-ips.json", "usercache.json"}
)

func notForServer(name string) bool {
	top, _, inFolder := strings.Cut(strings.ToLower(name), "/")
	switch {
	case strings.HasPrefix(top, ".craftmatrix"), strings.HasPrefix(top, ".rcon"), strings.HasPrefix(top, ".install-formatted"),
		strings.HasPrefix(top, ".") && strings.HasSuffix(top, "manifest.json"):
		return true
	case inFolder:
		return slices.Contains(clientFolders, top) || slices.Contains(platformFolders, top)
	}
	return slices.Contains(platformFiles, top) || isJar(top) || strings.HasPrefix(top, "servers.dat") ||
		strings.HasPrefix(top, "options") && strings.HasSuffix(top, ".txt")
}

// readOverrides finds the files that are in the pack itself. Later folders
// win, and "." is the whole pack.
func (p *pack) readOverrides(z *zip.Reader, folders ...string) error {
	p.inside, p.extra, p.properties = map[string]string{}, map[string]release{}, map[string]string{}
	if len(z.File) > maxPackEntries {
		return damaged("it has too many files")
	}
	sizes, mods := map[string]int64{}, map[string]*zip.File{}
	for _, folder := range folders {
		if folder += "/"; folder == "./" {
			folder = ""
		}
		for _, f := range z.File {
			inner, ok := strings.CutPrefix(strings.ReplaceAll(f.Name, `\`, "/"), folder)
			if !ok || inner == "" || strings.HasSuffix(inner, "/") || !f.Mode().IsRegular() {
				continue
			}
			name, err := packPath(inner)
			if err != nil {
				return err
			}
			if f.UncompressedSize64 > maxPackUnpacked {
				return damaged("it is too large")
			}
			switch {
			case isMod(name):
				mods[name] = f
			case name == "server.properties":
				if err := p.readProperties(f); err != nil {
					return err
				}
			case !notForServer(name) && !(p.server && startsServer(name)):
				p.inside[name], sizes[name] = f.Name, int64(f.UncompressedSize64)
			}
		}
	}
	for _, n := range sizes {
		if p.bytes += n; p.bytes > maxPackUnpacked {
			return damaged("it is too large")
		}
	}
	for _, name := range slices.Sorted(maps.Keys(mods)) {
		f := mods[name]
		if f.UncompressedSize64 > maxPackMod || f.UncompressedSize64 == 0 {
			return damaged(name + " is empty or too large")
		}
		m := packMod{inside: f.Name, item: item{Size: int64(f.UncompressedSize64)}, from: release{FileName: path.Base(name)}}
		r, err := f.Open()
		if err != nil {
			return damaged(name + " is damaged")
		}
		first, second := sha1.New(), sha256.New()
		_, err = io.Copy(io.MultiWriter(first, second), r)
		r.Close()
		if err != nil {
			return damaged(name + " is damaged")
		}
		m.sha1, m.SHA256 = hex.EncodeToString(first.Sum(nil)), hex.EncodeToString(second.Sum(nil))
		p.mods = append(p.mods, m)
	}
	return nil
}

// packProperties are the entries that a pack may set. The rest is for the
// person who makes the server, or could open it to others.
var packProperties = []string{"level-type", "generator-settings", "allow-flight", "max-tick-time", "enable-command-block", "spawn-protection"}

func (p *pack) readProperties(f *zip.File) error {
	r, err := f.Open()
	if err != nil {
		return damaged("server.properties is damaged")
	}
	defer r.Close()
	b, err := io.ReadAll(io.LimitReader(r, 1<<20))
	if err != nil {
		return damaged("server.properties is damaged")
	}
	for line := range strings.Lines(string(b)) {
		name, value, _ := strings.Cut(strings.TrimSpace(line), "=")
		value = strings.TrimSpace(value)
		if name = strings.TrimSpace(name); slices.Contains(packProperties, name) && value != "" && len(value) <= 1000 {
			p.properties[name] = strings.NewReplacer(`\:`, ":", `\=`, "=").Replace(value)
		}
	}
	return nil
}

// finish gives every mod its own file name and id, and keeps what only works
// in the game itself if another mod needs it.
func (p *pack) finish() {
	ids, names := map[string]bool{}, map[string]bool{}
	for i := range p.mods {
		m := &p.mods[i]
		m.Enabled, m.FromModpack = true, true
		if m.FileName == "" {
			m.FileName = jarName(m.from.FileName, "")
		}
		for base, n := m.FileName, 2; names[strings.ToLower(m.FileName)] || !fileNamePattern.MatchString(m.FileName); n++ {
			m.FileName = jarName(base, "file-"+strconv.Itoa(n)+"-")
		}
		names[strings.ToLower(m.FileName)] = true
		if m.Source == "" || ids[m.ref()] {
			m.Source, m.ProjectID, m.VersionID, m.ProjectName, m.VersionName, m.URL = "manual", m.FileName, "", nil, nil, nil
		}
		ids[m.ref()] = true
		if m.Requires == nil {
			m.Requires = []string{}
		}
	}
	for again := true; again; {
		again = false
		needed := map[string]bool{}
		for _, m := range p.mods {
			if !m.clientOnly {
				for _, r := range m.Requires {
					needed[r] = true
				}
			}
		}
		for i := range p.mods {
			if m := &p.mods[i]; m.clientOnly && needed[m.ref()] {
				m.clientOnly, again = false, true
			}
		}
	}
	for i := range p.mods {
		p.mods[i].install = !p.mods[i].clientOnly
	}
	slices.SortStableFunc(p.mods, func(a, b packMod) int { return cmp.Compare(strings.ToLower(a.label()), strings.ToLower(b.label())) })
}

// memoryMB is a good start for this many mods.
func (p *pack) memoryMB() int {
	n := 0
	for _, m := range p.mods {
		if !m.clientOnly {
			n++
		}
	}
	switch {
	case n < 30:
		return 4096
	case n < 100:
		return 6144
	case n < 200:
		return 8192
	}
	return 10240
}

// diskMB is what the host needs. The server itself and a new world take the
// rest.
func (p *pack) diskMB() int64 {
	size := p.bytes
	for _, m := range p.mods {
		if !m.clientOnly {
			size += m.Size
		}
	}
	return size>>20 + 2048
}

// bundle writes the pack's own files as an archive for the host. extra holds
// the downloaded ones by path.
func (p *pack) bundle(s *store, extra map[string]string) (r received, err error) {
	z, err := zip.OpenReader(p.path)
	if err != nil {
		return r, err
	}
	defer z.Close()
	pr, pw := io.Pipe()
	go func() { pw.CloseWithError(p.writeBundle(pw, &z.Reader, extra)) }()
	defer pr.Close()
	return s.receive(pr, nil, maxPackFiles)
}

func (p *pack) writeBundle(w io.Writer, z *zip.Reader, extra map[string]string) error {
	zw := gzip.NewWriter(w)
	tw := tar.NewWriter(zw)
	add := func(name string, size int64, from io.Reader) error {
		if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: 0o644, Size: size}); err != nil {
			return err
		}
		// To the end, because a zip file only compares its checksum there.
		_, err := io.Copy(tw, from)
		return err
	}
	byName := map[string]*zip.File{}
	for _, f := range z.File {
		byName[f.Name] = f
	}
	for _, name := range slices.Sorted(maps.Keys(p.inside)) {
		f := byName[p.inside[name]]
		r, err := f.Open()
		if err == nil {
			err = add(name, int64(f.UncompressedSize64), r)
			r.Close()
		}
		if err != nil {
			return damaged(name + " is damaged")
		}
	}
	for _, name := range slices.Sorted(maps.Keys(extra)) {
		f, err := os.Open(extra[name])
		if err != nil {
			return err
		}
		info, err := f.Stat()
		if err == nil {
			err = add(name, info.Size(), f)
		}
		f.Close()
		if err != nil {
			return err
		}
	}
	return cmp.Or(tw.Close(), zw.Close())
}
