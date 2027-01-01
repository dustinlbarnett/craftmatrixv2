// Package addon reads add-ons for Bedrock servers. A .mcpack file is a zip with
// one pack, and a .mcaddon file is a zip with several packs, either as folders
// or as .mcpack files. The packs are written by strangers, so nothing in them
// is trusted.
package addon

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"cmp"
	"compress/flate"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"craftmatrix/internal/agent/ops/volume"
)

const (
	maxBytes    = 4 << 30 // unpacked, where packs inside other files count twice
	maxEntries  = 100_000
	maxPacks    = 40
	maxManifest = 1 << 20
	maxDepth    = 2 // a .mcpack inside a .mcaddon inside a .zip
)

// The kinds of packs, which are also the start of the names that the server uses.
const (
	Behavior = "behavior"
	Resource = "resource"
)

// Invalid is an add-on that cannot be used. People get to see its text.
type Invalid string

func (e Invalid) Error() string { return string(e) }

// Manifest is what the server needs to know about a pack.
type Manifest struct {
	ID          string          // lower case
	Version     json.RawMessage // three numbers or a text. The server's list needs it as it is
	Kind        string
	Name        string
	Description string
	// Needs are the ids of other packs.
	Needs []string
	// Beta is true for a script that uses functions which Mojang can still change.
	Beta bool
}

var idRE = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// ReadManifest understands a manifest.json. lang is the text of the pack's
// en_US.lang, or empty.
func ReadManifest(text []byte, lang string) (m Manifest, err error) {
	var in struct {
		Header struct {
			UUID, Name, Description string
			Version                 json.RawMessage
		} `json:"header"`
		Modules []struct {
			Type string `json:"type"`
		} `json:"modules"`
		Dependencies []struct {
			UUID    string          `json:"uuid"`
			Module  string          `json:"module_name"`
			Version json.RawMessage `json:"version"`
		} `json:"dependencies"`
	}
	if err := json.Unmarshal(plainJSON(text), &in); err != nil {
		return m, Invalid("The manifest.json of a pack cannot be read")
	}
	m = Manifest{ID: strings.ToLower(in.Header.UUID), Version: in.Header.Version}
	if !idRE.MatchString(m.ID) {
		return m, Invalid("The manifest.json of a pack has no valid id")
	}
	if !validVersion(m.Version) {
		return m, Invalid("The manifest.json of a pack has no valid version")
	}
	for _, x := range in.Modules {
		switch x.Type {
		case "data", "script", "javascript":
			m.Kind = Behavior
		case "resources", "client_data":
			if m.Kind == "" {
				m.Kind = Resource
			}
		case "world_template":
			return m, Invalid("This is a world template, not an add-on")
		case "skin_pack":
			return m, Invalid("This is a skin pack. Players use those in their own game, not on a server")
		}
	}
	if m.Kind == "" {
		return m, Invalid("The manifest.json does not say if a pack is a behavior pack or a resource pack")
	}
	for _, d := range in.Dependencies {
		if id := strings.ToLower(d.UUID); idRE.MatchString(id) {
			m.Needs = append(m.Needs, id)
		}
		if d.Module != "" && bytes.Contains(d.Version, []byte("beta")) {
			m.Beta = true
		}
	}
	words := translations(lang)
	m.Name, m.Description = show(in.Header.Name, words, 100), show(in.Header.Description, words, 300)
	return m, nil
}

// validVersion accepts [1, 0, 0] and "1.0.0".
func validVersion(raw json.RawMessage) bool {
	var numbers []int
	var text string
	return json.Unmarshal(raw, &numbers) == nil && len(numbers) == 3 ||
		json.Unmarshal(raw, &text) == nil && regexp.MustCompile(`^[0-9A-Za-z.+-]{1,64}$`).MatchString(text)
}

// VersionText is a version for people.
func VersionText(raw json.RawMessage) string {
	var numbers []int
	if json.Unmarshal(raw, &numbers) == nil && len(numbers) > 0 {
		return strings.Trim(strings.ReplaceAll(fmt.Sprint(numbers), " ", "."), "[]")
	}
	var text string
	_ = json.Unmarshal(raw, &text)
	return text
}

var formatting = regexp.MustCompile(`§.`)

// show looks a text up if it is a key such as pack.name, and makes it plain.
func show(s string, words map[string]string, most int) string {
	if w := words[s]; w != "" {
		s = w
	}
	s = strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f {
			return ' '
		}
		return r
	}, formatting.ReplaceAllString(s, ""))
	r := []rune(strings.TrimSpace(s))
	return string(r[:min(len(r), most)])
}

func translations(lang string) map[string]string {
	out := map[string]string{}
	for line := range strings.Lines(strings.TrimPrefix(lang, "\ufeff")) {
		if k, v, ok := strings.Cut(line, "="); ok {
			v, _, _ = strings.Cut(v, "\t#")
			out[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return out
}

// plainJSON removes what the game accepts and JSON does not: comments, commas
// before a closing bracket and a byte order mark.
func plainJSON(in []byte) []byte {
	in = bytes.TrimPrefix(in, []byte("\xef\xbb\xbf"))
	out := make([]byte, 0, len(in))
	for i := 0; i < len(in); i++ {
		switch c := in[i]; {
		case c == '"':
			from := i
			for i++; i < len(in) && in[i] != '"'; i++ {
				if in[i] == '\\' {
					i++
				}
			}
			out = append(out, in[from:min(i+1, len(in))]...)
		case c == '/' && i+1 < len(in) && in[i+1] == '/':
			for i < len(in) && in[i] != '\n' {
				i++
			}
		case c == '/' && i+1 < len(in) && in[i+1] == '*':
			end := bytes.Index(in[i+2:], []byte("*/"))
			if end < 0 {
				return out
			}
			i += end + 3
		case c == ']' || c == '}':
			if t := bytes.TrimRight(out, " \t\r\n"); len(t) > 0 && t[len(t)-1] == ',' {
				out = t[:len(t)-1]
			}
			out = append(out, c)
		default:
			out = append(out, c)
		}
	}
	return out
}

// Pack is one pack of an opened add-on.
type Pack struct {
	Manifest
	files []file
}

type file struct {
	name string // in the pack
	zip  *zip.File
}

// Addon is an open file with packs.
type Addon struct {
	Packs []Pack
	temp  string // a folder for the packs that were inside the file
	open  []*zip.ReadCloser
	bytes uint64
	count int
}

func (a *Addon) Close() {
	for _, z := range a.open {
		z.Close()
	}
	os.RemoveAll(a.temp)
}

// Open reads the packs of a file. temp is a folder for what it has to unpack.
func Open(name, temp string) (*Addon, error) {
	dir, err := os.MkdirTemp(temp, "addon-")
	if err != nil {
		return nil, err
	}
	a := &Addon{temp: dir}
	err = a.read(name, 0)
	if err == nil && len(a.Packs) == 0 {
		err = Invalid("There is no add-on in this file, because it has no manifest.json")
	}
	for i, p := range a.Packs {
		if slices.ContainsFunc(a.Packs[:i], func(q Pack) bool { return q.ID == p.ID }) {
			err = Invalid("Two packs in this file have the same id, so the server could not tell them apart")
		}
	}
	if err != nil {
		a.Close()
		return nil, err
	}
	return a, nil
}

func (a *Addon) read(name string, depth int) error {
	z, err := zip.OpenReader(name)
	if err != nil {
		return Invalid("This is not a .mcaddon, .mcpack or .zip file, or it is damaged")
	}
	a.open = append(a.open, z)
	files := map[string]*zip.File{}
	var roots, inner []string
	for _, f := range z.File {
		p := strings.ReplaceAll(f.Name, `\`, "/") // some tools on Windows write it so
		if strings.HasSuffix(p, "/") || strings.HasPrefix(p, "__MACOSX/") || path.Base(p) == ".DS_Store" {
			continue
		}
		p = strings.TrimPrefix(p, "./")
		if !f.Mode().IsRegular() || !volume.Clean(p) {
			return Invalid("The file contains a name that is not allowed")
		}
		a.count++
		a.bytes += f.UncompressedSize64
		if a.count > maxEntries || a.bytes > maxBytes || f.UncompressedSize64 > maxBytes {
			return Invalid("The packs in this file are too large")
		}
		files[p] = f
		switch base := strings.ToLower(path.Base(p)); {
		case base == "manifest.json":
			roots = append(roots, path.Dir(p))
		case base == "level.dat":
			return Invalid("This file has a world in it, not only an add-on")
		case slices.Contains([]string{".mcpack", ".mcaddon", ".zip"}, path.Ext(base)):
			inner = append(inner, p)
		}
	}
	under := func(p, root string) bool { return root == "." || strings.HasPrefix(p, root+"/") }
	// A manifest inside another pack is only a file of that pack.
	slices.SortFunc(roots, func(x, y string) int { return cmp.Or(len(x)-len(y), strings.Compare(x, y)) }) // "." is the shortest
	var top []string
	for _, r := range roots {
		if !slices.ContainsFunc(top, func(t string) bool { return under(r, t) || r == t }) {
			top = append(top, r)
		}
	}
	for _, root := range top {
		if len(a.Packs) >= maxPacks {
			return Invalid("The file has too many packs")
		}
		var p Pack
		var manifest *zip.File
		var lang *zip.File
		for name, f := range files {
			if !under(name, root) {
				continue
			}
			if root != "." {
				name = strings.TrimPrefix(name, root+"/")
			}
			switch strings.ToLower(name) {
			case "manifest.json":
				name, manifest = "manifest.json", f // the server only knows this spelling
			case "texts/en_us.lang":
				lang = f
			}
			p.files = append(p.files, file{name, f})
		}
		slices.SortFunc(p.files, func(x, y file) int { return strings.Compare(x.name, y.name) })
		text, err := content(manifest)
		if err != nil {
			return err
		}
		var words []byte
		if lang != nil {
			words, _ = content(lang) // the names stay keys without it
		}
		if p.Manifest, err = ReadManifest(text, string(words)); err != nil {
			return err
		}
		a.Packs = append(a.Packs, p)
	}
	for _, name := range inner {
		if slices.ContainsFunc(top, func(t string) bool { return under(name, t) }) {
			continue
		}
		if depth >= maxDepth {
			return Invalid("The packs are inside too many other files")
		}
		to := path.Join(a.temp, fmt.Sprint(len(a.open), "-", a.count, ".zip"))
		if err := extract(files[name], to); err != nil {
			return err
		}
		if err := a.read(to, depth+1); err != nil {
			return err
		}
	}
	return nil
}

func content(f *zip.File) ([]byte, error) {
	if f.UncompressedSize64 > maxManifest {
		return nil, Invalid("The manifest.json of a pack is too large")
	}
	r, err := f.Open()
	if err != nil {
		return nil, Invalid("The file is damaged")
	}
	defer r.Close()
	b, err := io.ReadAll(io.LimitReader(r, maxManifest))
	if err != nil {
		return nil, Invalid("The file is damaged")
	}
	return b, nil
}

func extract(f *zip.File, to string) error {
	r, err := f.Open()
	if err != nil {
		return Invalid("The file is damaged")
	}
	defer r.Close()
	w, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(w, r) // archive/zip stops at the size that was counted
	if err != nil {
		err = Invalid("The file is damaged")
	}
	return errors.Join(err, w.Close())
}

// Bytes is the unpacked size.
// Main is the pack that names the whole add-on. The behavior pack usually has
// the better name.
func (a *Addon) Main() Pack {
	if at := slices.IndexFunc(a.Packs, func(p Pack) bool { return p.Kind == Behavior }); at > 0 {
		return a.Packs[at]
	}
	return a.Packs[0]
}

// NeedsBeta reports whether a script needs the experiment Beta APIs.
func (a *Addon) NeedsBeta() bool {
	return slices.ContainsFunc(a.Packs, func(p Pack) bool { return p.Beta })
}

func (a *Addon) Bytes() int64 { return int64(a.bytes) }

// WriteTar writes all packs, each into the folder that place returns, for the
// given owner. The folders have to be plain paths.
func (a *Addon) WriteTar(w io.Writer, owner int, place func(Pack) string) error {
	out, now, dirs := tar.NewWriter(w), time.Now().Truncate(time.Second), map[string]bool{".": true}
	header := func(kind byte, name string, mode, size int64) error {
		return out.WriteHeader(&tar.Header{Typeflag: kind, Name: name, Mode: mode, Size: size, Uid: owner, Gid: owner, ModTime: now})
	}
	var folder func(name string) error
	folder = func(name string) error {
		if dirs[name] {
			return nil
		}
		if err := folder(path.Dir(name)); err != nil {
			return err
		}
		dirs[name] = true
		return header(tar.TypeDir, name+"/", 0o755, 0)
	}
	for _, p := range a.Packs {
		for _, f := range p.files {
			name, size := path.Join(place(p), f.name), int64(f.zip.UncompressedSize64)
			if err := folder(path.Dir(name)); err != nil {
				return err
			}
			if err := header(tar.TypeReg, name, 0o644, size); err != nil {
				return err
			}
			r, err := f.zip.Open()
			if err != nil {
				return Invalid("The file is damaged")
			}
			// To the end, because a zip file only compares its checksum there.
			_, err = io.Copy(out, r)
			r.Close()
			if errors.Is(err, zip.ErrChecksum) || errors.Is(err, zip.ErrFormat) || errors.Is(err, io.ErrUnexpectedEOF) || errors.As(err, new(flate.CorruptInputError)) {
				return Invalid("The file is damaged")
			}
			if err != nil {
				return err
			}
		}
	}
	return out.Close()
}
