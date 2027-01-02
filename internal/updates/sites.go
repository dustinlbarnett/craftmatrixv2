package updates

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"craftmatrix/internal/bedrock"
	"craftmatrix/internal/lifecycle"
	"craftmatrix/internal/platform/httpapi"

	"golang.org/x/mod/semver"
)

// Sites are the addresses that are asked. Tests replace them.
type Sites struct{ Paper, Fabric, Forge, NeoForge, Mojang, Bedrock, Registry string }

var RealSites = Sites{
	Paper:    "https://fill.papermc.io/v3",
	Fabric:   "https://meta.fabricmc.net/v2",
	Forge:    "https://files.minecraftforge.net/net/minecraftforge/forge",
	NeoForge: "https://maven.neoforged.net/api/maven/versions/releases/net/neoforged",
	Mojang:   "https://piston-meta.mojang.com/mc/game",
	Bedrock:  "https://net-secondary.web.minecraft-services.net/api/v1.0/download",
	Registry: "https://ghcr.io",
}

// ownImage is published for each release as latest, and for each commit on the
// main branch as edge.
const ownImage = "dustinlbarnett/craftmatrix-api"

const (
	siteTimeout = 20 * time.Second
	maxAnswer   = 16 << 20
	keepAnswer  = 10 * time.Minute
)

// sites asks the sites, and remembers their answers for a while.
type sites struct {
	Sites
	agent string // User-Agent
	http  *http.Client

	mu    sync.Mutex
	saved map[string]*answer
}

type answer struct {
	once  sync.Once
	until time.Time
	body  []byte
	err   error
}

func newSites(s Sites, agent string) *sites {
	return &sites{Sites: s, agent: agent, http: &http.Client{Timeout: siteTimeout}, saved: map[string]*answer{}}
}

var errMissing = errors.New("not found")

// get reads a JSON answer. site is how people know it.
func (s *sites) get(ctx context.Context, site, address string, out any) error {
	s.mu.Lock()
	now := time.Now()
	for a, x := range s.saved {
		if now.After(x.until) {
			delete(s.saved, a)
		}
	}
	x := s.saved[address]
	if x == nil {
		x = &answer{until: now.Add(keepAnswer)}
		s.saved[address] = x
	}
	s.mu.Unlock()
	x.once.Do(func() {
		// The answer is for everyone who waits for it, so it outlives ctx.
		if x.body, x.err = s.fetch(context.WithoutCancel(ctx), site, address, nil); x.err != nil && !errors.Is(x.err, errMissing) {
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.saved[address] == x {
				delete(s.saved, address)
			}
		}
	})
	if x.err != nil {
		return x.err
	}
	return understand(site, x.body, out)
}

func understand(site string, body []byte, out any) error {
	if err := json.Unmarshal(body, out); err != nil {
		slog.Warn("a site sent an unexpected answer", "site", site, "error", err)
		return httpapi.Conflict("source_unavailable", site+" sent an answer that this version does not understand")
	}
	return nil
}

func (s *sites) fetch(ctx context.Context, site, address string, header http.Header) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", address, nil)
	if err != nil {
		return nil, err
	}
	for k, v := range header {
		req.Header[k] = v
	}
	req.Header.Set("User-Agent", s.agent)
	silent := httpapi.Conflict("source_unavailable", site+" does not answer")
	res, err := s.http.Do(req)
	if err != nil {
		if e := (*url.Error)(nil); errors.As(err, &e) {
			err = e.Err // without the address, which may hold a signature
		}
		slog.Warn("asking a site for versions", "site", site, "error", err)
		return nil, silent
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound {
		return nil, errMissing
	}
	if res.StatusCode != http.StatusOK {
		slog.Warn("a site refused a request for versions", "site", site, "status", res.Status)
		return nil, silent
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxAnswer))
	if err != nil {
		return nil, silent
	}
	return body, nil
}

func (s *sites) forget() {
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.saved)
}

// release is a version of the game, or of Velocity.
type release struct {
	Version string `json:"version"`
	Stable  bool   `json:"stable"`
}

var releasePattern = regexp.MustCompile(`^[0-9]+(\.[0-9]+){1,3}$`)

// siteOf is who publishes the software.
func siteOf(software string) string {
	switch software {
	case "fabric":
		return "Fabric"
	case "forge":
		return "Forge"
	case "neoforge":
		return "NeoForge"
	case "bedrock":
		return "Mojang"
	}
	return "PaperMC"
}

// releases returns every version above a version, the newest first. after may
// be empty. Pre-releases of the game are left out.
func (s *sites) releases(ctx context.Context, software, after string) (out []release, err error) {
	add := func(version string, stable bool) {
		if releasePattern.MatchString(version) && (after == "" || lifecycle.CompareVersions(version, after) > 0) {
			out = append(out, release{version, stable})
		}
	}
	switch software {
	case "fabric":
		var in []release
		if err := s.get(ctx, "Fabric", s.Fabric+"/versions/game", &in); err != nil {
			return nil, known("Fabric", err)
		}
		for _, r := range in {
			add(r.Version, r.Stable)
		}
	case "forge":
		all, err := s.promotions(ctx)
		if err != nil {
			return nil, err
		}
		for name := range all {
			if v, ok := strings.CutSuffix(name, "-latest"); ok {
				add(v, all[v+"-recommended"] != "")
			}
		}
	case "neoforge":
		// Versions that only have test builds are left out, because the image
		// does not install those.
		all, err := s.neoForge(ctx, "neoforge")
		if err != nil {
			return nil, err
		}
		add(lifecycle.NeoForgeFirst, true)
		seen := map[string]bool{}
		for _, v := range all {
			if g := lifecycle.NeoForgeGame(v); !seen[g] {
				seen[g] = true
				add(g, true)
			}
		}
	case "bedrock":
		// Only the newest one is offered.
		version, err := s.bedrock(ctx)
		if err != nil {
			return nil, err
		}
		add(version, true)
	default:
		var in struct {
			Versions []struct {
				Version struct {
					ID string `json:"id"`
				} `json:"version"`
				Builds []int `json:"builds"`
			} `json:"versions"`
		}
		if err := s.get(ctx, "PaperMC", s.Paper+"/projects/"+url.PathEscape(software)+"/versions", &in); err != nil {
			return nil, known("PaperMC", err)
		}
		for _, v := range in.Versions {
			if len(v.Builds) > 0 {
				add(v.Version.ID, false)
			}
		}
		if software == "velocity" {
			for n := range out {
				out[n].Stable = true // its test versions are named so
			}
			break
		}
		// Only the newest build says if a version is ready.
		var wg sync.WaitGroup
		slots, errs := make(chan struct{}, 4), make([]error, len(out))
		for n := range out {
			wg.Go(func() {
				slots <- struct{}{}
				defer func() { <-slots }()
				b, err := s.paperBuild(ctx, software, out[n].Version)
				out[n].Stable, errs[n] = b.Channel == "STABLE" || b.Channel == "RECOMMENDED", known("PaperMC", err)
			})
		}
		wg.Wait()
		if err := cmp.Or(errs...); err != nil {
			return nil, err
		}
	}
	slices.SortFunc(out, func(a, b release) int { return lifecycle.CompareVersions(b.Version, a.Version) })
	return out, nil
}

// known makes sure that people get to see an error.
func known(site string, err error) error {
	if errors.Is(err, errMissing) {
		return httpapi.Conflict("source_unavailable", site+" does not have the list of versions")
	}
	return err
}

// bedrock is the version of the server that Mojang offers. Players on phones
// and consoles get the same one without asking.
func (s *sites) bedrock(ctx context.Context) (string, error) {
	var in struct {
		Result struct {
			Links []struct {
				Type string `json:"downloadType"`
				URL  string `json:"downloadUrl"`
			} `json:"links"`
		} `json:"result"`
	}
	if err := s.get(ctx, "Mojang", s.Bedrock+"/links", &in); err != nil {
		return "", known("Mojang", err)
	}
	for _, l := range in.Result.Links {
		if l.Type == "serverBedrockLinux" {
			if v := bedrock.VersionOf(l.URL); v != "" {
				return v, nil
			}
		}
	}
	return "", httpapi.Conflict("source_unavailable", "Mojang does not say which Bedrock server is the newest")
}

type paperBuild struct {
	ID      int    `json:"id"`
	Channel string `json:"channel"`
}

func (s *sites) paperBuild(ctx context.Context, project, version string) (b paperBuild, err error) {
	err = s.get(ctx, "PaperMC", s.Paper+"/projects/"+project+"/versions/"+url.PathEscape(version)+"/builds/latest", &b)
	return b, err
}

func (s *sites) promotions(ctx context.Context) (map[string]string, error) {
	var in struct {
		Promos map[string]string `json:"promos"`
	}
	err := s.get(ctx, "Forge", s.Forge+"/promotions_slim.json", &in)
	return in.Promos, known("Forge", err)
}

// neoForge returns the finished versions of NeoForge. Those for its first
// version of the game are in a project of their own, which is called forge.
func (s *sites) neoForge(ctx context.Context, project string) ([]string, error) {
	var in struct {
		Versions []string `json:"versions"`
	}
	err := s.get(ctx, "NeoForge", s.NeoForge+"/"+project, &in)
	out := []string{}
	for _, v := range in.Versions {
		if project == "forge" {
			v, _ = strings.CutPrefix(v, lifecycle.NeoForgeFirst+"-")
		}
		if releasePattern.MatchString(v) { // tests have a word at the end
			out = append(out, v)
		}
	}
	return out, known("NeoForge", err)
}

// build is what a server has or would get. The images install the newest one
// for the version of the server at each start.
type build struct {
	Version string // of the game or of Velocity
	Build   string
}

// label is what people see. Velocity has one stream of versions, so there the
// version says more than the build.
func (b build) label(software string) string {
	switch software {
	case "velocity":
		return b.Version + " build " + b.Build
	case "paper":
		return "build " + b.Build
	case "fabric":
		return "loader " + b.Build
	}
	return b.Build
}

// before reports whether a restart would replace b with other.
func (b build) before(other build) bool {
	return cmp.Or(lifecycle.CompareVersions(b.Version, other.Version), lifecycle.CompareVersions(b.Build, other.Build)) < 0
}

// newest returns what a restart would install, and false if nobody knows.
func (s *sites) newest(ctx context.Context, software, version string) (b build, ok bool, err error) {
	switch software {
	case "bedrock":
		return b, false, nil // it has no builds, only versions
	case "fabric":
		var in []release
		if err := s.get(ctx, "Fabric", s.Fabric+"/versions/loader", &in); err != nil {
			return b, false, known("Fabric", err)
		}
		at := slices.IndexFunc(in, func(r release) bool { return r.Stable })
		if at < 0 {
			return b, false, nil
		}
		return build{version, in[at].Version}, true, nil
	case "forge":
		all, err := s.promotions(ctx)
		v := cmp.Or(all[version+"-recommended"], all[version+"-latest"])
		return build{version, v}, v != "", err
	case "neoforge":
		project := "neoforge"
		if version == lifecycle.NeoForgeFirst {
			project = "forge"
		}
		all, err := s.neoForge(ctx, project)
		for _, v := range all {
			if lifecycle.NeoForgeGame(v) == version && lifecycle.CompareVersions(v, b.Build) > 0 {
				b = build{version, v}
			}
		}
		return b, b.Build != "", err
	case "velocity":
		all, err := s.releases(ctx, software, "")
		if err != nil || len(all) == 0 {
			return b, false, err
		}
		version = all[0].Version
	}
	last, err := s.paperBuild(ctx, software, version)
	if errors.Is(err, errMissing) {
		return b, false, nil
	}
	return build{version, strconv.Itoa(last.ID)}, err == nil && last.ID > 0, err
}

// manifests are files that the images leave in a volume. They say what is
// installed there.
var manifests = map[string]string{
	"paper": ".papermc-manifest.json", "velocity": ".papermc-manifest.json",
	"fabric": ".fabric-manifest.json", "forge": ".forge-manifest.json", "neoforge": ".neoforge-manifest.json",
}

// readManifest returns false for a file that is not understood.
func readManifest(software string, body []byte) (b build, ok bool) {
	var in struct {
		Version string `json:"minecraftVersion"`
		Build   int    `json:"build"`
		Forge   string `json:"forgeVersion"`
		Origin  struct {
			Game   string `json:"game"`
			Loader string `json:"loader"`
		} `json:"origin"`
	}
	if json.Unmarshal(body, &in) != nil {
		return b, false
	}
	b = build{Version: in.Version}
	switch software {
	case "fabric":
		b = build{in.Origin.Game, in.Origin.Loader}
	case "forge", "neoforge":
		// Older versions of the image wrote both numbers.
		b.Build = strings.TrimPrefix(in.Forge, in.Version+"-")
	default:
		if in.Build > 0 {
			b.Build = strconv.Itoa(in.Build)
		}
	}
	return b, b.Version != "" && b.Build != ""
}

// java is the oldest Java that a version of the game runs on.
func (s *sites) java(ctx context.Context, version string) (int, error) {
	var list struct {
		Versions []struct {
			ID  string `json:"id"`
			URL string `json:"url"`
		} `json:"versions"`
	}
	if err := s.get(ctx, "Mojang", s.Mojang+"/version_manifest_v2.json", &list); err != nil {
		return 0, known("Mojang", err)
	}
	for _, v := range list.Versions {
		if v.ID != version {
			continue
		}
		var in struct {
			Java struct {
				Major int `json:"majorVersion"`
			} `json:"javaVersion"`
		}
		if err := s.get(ctx, "Mojang", v.URL, &in); err != nil {
			return 0, known("Mojang", err)
		}
		if in.Java.Major == 0 {
			return 8, nil // Mojang names it for every version that needs more
		}
		return in.Java.Major, nil
	}
	return 0, httpapi.Conflict("unsupported_software", "Mojang has no Minecraft "+version)
}

// ownLatest reads the version of the newest published image of the control
// plane: the newest release, or for an installation that follows the main branch
// the newest commit there. It is empty for an image without one.
func (s *sites) ownLatest(ctx context.Context, installed string) (string, error) {
	tag := "latest"
	if semver.Prerelease("v"+installed) != "" {
		tag = "edge"
	}
	const site = "The registry of CraftMatrix"
	var access struct {
		Token string `json:"token"`
	}
	b, err := s.fetch(ctx, site, s.Registry+"/token?"+url.Values{"scope": {"repository:" + ownImage + ":pull"}}.Encode(), nil)
	if err == nil {
		err = understand(site, b, &access)
	}
	if err != nil {
		return "", err
	}
	header := http.Header{"Authorization": {"Bearer " + access.Token}, "Accept": {"application/vnd.oci.image.index.v1+json", "application/vnd.oci.image.manifest.v1+json",
		"application/vnd.docker.distribution.manifest.list.v2+json", "application/vnd.docker.distribution.manifest.v2+json"}}
	read := func(path string, out any) error {
		b, err := s.fetch(ctx, site, s.Registry+"/v2/"+ownImage+path, header)
		if err != nil {
			return err
		}
		return understand(site, b, out)
	}
	type image struct {
		Digest   string `json:"digest"`
		Platform struct {
			OS string `json:"os"`
		} `json:"platform"`
	}
	type manifest struct {
		Manifests []image `json:"manifests"`
		Config    image   `json:"config"`
	}
	var m manifest
	if err := read("/manifests/"+tag, &m); err != nil {
		return "", err
	}
	if at := slices.IndexFunc(m.Manifests, func(i image) bool { return i.Platform.OS == "linux" }); at >= 0 {
		digest := m.Manifests[at].Digest
		m = manifest{}
		if err := read("/manifests/"+digest, &m); err != nil {
			return "", err
		}
	}
	if m.Config.Digest == "" {
		return "", fmt.Errorf("the image %s has no configuration", ownImage)
	}
	var config struct {
		Config struct {
			Labels map[string]string `json:"Labels"`
		} `json:"config"`
	}
	err = read("/blobs/"+m.Config.Digest, &config)
	return config.Config.Labels["org.opencontainers.image.version"], err
}

// newerThan compares versions of the control plane. A build from somebody's own
// source has no such version, and so no update.
func newerThan(version, installed string) bool {
	return semver.IsValid("v"+version) && semver.IsValid("v"+installed) && semver.Compare("v"+version, "v"+installed) > 0
}
