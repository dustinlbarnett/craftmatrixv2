package plugins

import (
	"cmp"
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"

	"craftmatrix/internal/lifecycle"
	"craftmatrix/internal/platform/httpapi"
	"craftmatrix/internal/plugins/categories"
)

// target is what a plugin has to run on. For packs, which run on any server,
// the software is the kind of pack.
type target struct {
	Software string // paper, fabric, forge, neoforge, velocity, data_pack or resource_pack
	Version  string // Minecraft version, empty for a proxy
}

// A search for no server in particular can also take any software that runs
// plugins or mods, and no version. Nothing can be installed on these.
const (
	anyPlugin = "plugin"
	anyMod    = "mod"
)

const (
	dataPack     = "data_pack"
	resourcePack = "resource_pack"
	shader       = "shader"
)

// lookOnly are kinds of content that people use in their own game, or that no
// server takes as they are. They can be found here but not installed.
var lookOnly = []string{shader, "customization", "mod_addon", "bedrock_world", "bedrock_resource_pack", "bedrock_script", "bedrock_skin"}

func (t target) mods() bool {
	return lifecycle.RunsMods(t.Software) || t.Software == anyMod
}

// alsoForge reports whether mods for Forge run on a NeoForge server.
func (t target) alsoForge() bool {
	return t.Software == "neoforge" && t.Version == lifecycle.NeoForgeFirst
}

func (t target) pack() bool { return t.Software == dataPack || t.Software == resourcePack }

// kind is what package categories calls it.
func (t target) kind() string {
	switch {
	case t.pack(), slices.Contains(lookOnly, t.Software):
		return t.Software
	case t.mods():
		return anyMod
	}
	return anyPlugin
}

// ending is what the files have that can be installed.
func (t target) ending() string {
	if t.pack() {
		return ".zip"
	}
	return ".jar"
}

func (t target) accepts(fileName string) bool {
	return strings.HasSuffix(strings.ToLower(fileName), t.ending())
}

// project is a plugin or mod on a source.
type project struct {
	ID, Name, Summary, URL string
	Downloads              int64
	Updated                time.Time
	Picture                string // where the console finds it, or empty
	Players                players
}

// query is what to look for. Without a text it browses everything that fits.
type query struct {
	Text, Sort string
	Category   categories.Category // without an id for all of them
	Players    string              // needNothing or needRequired, or empty for all
}

// setCategory takes the id of a category, or nil.
func (q *query) setCategory(kind string, id *string) error {
	if id == nil {
		return nil
	}
	var ok bool
	if q.Category, ok = categories.Find(kind, *id); !ok {
		return httpapi.Invalid("There is no such category here")
	}
	return nil
}

// slugs are what a source calls the wanted category. There are none if any will do.
func (q query) slugs(source string) ([]string, error) {
	if q.Category.ID == "" {
		return nil, nil
	}
	if s := q.Category.Slugs(source); len(s) > 0 {
		return s, nil
	}
	return nil, errNoCategory
}

const (
	byRelevance = "relevance"
	byDownloads = "downloads"
	byUpdated   = "updated"
)

// errNoCategory says that a source has nothing like the wanted category.
var errNoCategory = errors.New("the source has no such category")

// release is one version of a project.
type release struct {
	ID, Name, Channel string
	Published         time.Time
	Needs             []need
	Conflicts         []string // project ids that the author says do not work with it

	// The file. ManualURL is set if the platform may not or cannot download it.
	FileName, URL string
	Size          int64
	Hash          string // hex, the strongest one that the source publishes
	HashKind      string // sha512, sha256, sha1 or md5
	SHA1          string // if the source publishes it. Games check a resource pack with it
	ManualURL     string
	content       []byte // instead of an address, if this program brings the file
}

// need is a dependency.
type need struct {
	ProjectID string // empty if the source only gives a name
	Name      string
	Required  bool
	Source    string // if it is not the one that says so
}

func (n need) ref(source string) string { return ref(cmp.Or(n.Source, source), n.ProjectID) }

// news is what a source says about an installed plugin.
type news struct {
	Name, URL, VersionName string
	Update                 *update
}

type update struct {
	VersionID   string `json:"version_id"`
	VersionName string `json:"version_name"`
}

// source is one of the three sites. Its errors may be shown to people.
type source interface {
	site() *web
	// supports reports whether the source has anything for this software.
	supports(t target) bool
	// search returns a page of projects, and whether there are more. It fails
	// with errNoCategory if the source does not know the category, and with
	// errNoPlayers if it cannot tell what players need. A result without an id
	// only keeps the place.
	search(ctx context.Context, t target, key string, f query, offset int) (list []project, more bool, err error)
	// releases returns the compatible versions that have a file of the right type, newest first.
	releases(ctx context.Context, t target, key, projectID string) ([]release, error)
	// release returns one version. fits is false if it does not run on t.
	release(ctx context.Context, t target, key, projectID, versionID string) (p project, r release, fits bool, err error)
	// projects returns the names of projects. Unknown ones are left out.
	projects(ctx context.Context, key string, ids []string) (map[string]project, error)
	// news looks up installed plugins, by project id. It returns what it could
	// find, also with an error.
	news(ctx context.Context, t target, key string, list []item) (map[string]news, error)
}

const pageSize = 20

func newestFirst(list []release) {
	slices.SortStableFunc(list, func(a, b release) int { return b.Published.Compare(a.Published) })
}

// newer finds the newest release if it is newer than the installed version.
// list has the newest first. A version that is not in it is too old for the
// list, or does not fit this server. Without a checksum it could not be
// installed, so it is not offered either.
func newer(list []release, installed string) *update {
	for _, r := range list {
		if r.ID == installed {
			return nil
		}
		if r.Channel == "release" && (r.Hash != "" || r.ManualURL != "") {
			return &update{r.ID, r.Name}
		}
	}
	return nil
}

const maxName = 121 // before .jar

var badInName = regexp.MustCompile(`[^A-Za-z0-9._+-]+`)

func isJar(name string) bool { return strings.HasSuffix(strings.ToLower(name), ".jar") }

// jarName turns a published file name into one that the contract accepts.
func jarName(name, prefix string) string { return cleanName(name, prefix, "plugin", ".jar") }

func cleanName(name, prefix, fallback, ending string) string {
	name = prefix + strings.TrimLeft(badInName.ReplaceAllString(name[:len(name)-len(ending)], "-"), "._+-")
	return cmp.Or(name[:min(len(name), maxName)], fallback) + ending
}

var notInWord = regexp.MustCompile(`[^a-z0-9]+`)

// word reduces a name to compare it with others.
func word(name string) string {
	return notInWord.ReplaceAllString(strings.TrimSuffix(strings.ToLower(name), ".jar"), "")
}
