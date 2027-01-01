package lifecycle

import (
	"fmt"
	"reflect"
	"slices"
	"strings"

	"craftmatrix/internal/platform/httpapi"
)

// Settings is the InstanceSettings schema of the API, and Settings of the
// agent.
type Settings struct {
	MOTD             *string           `json:"motd,omitempty"`
	MaxPlayers       *int              `json:"max_players,omitempty"`
	Difficulty       *string           `json:"difficulty,omitempty"`
	Gamemode         *string           `json:"gamemode,omitempty"`
	PVP              *bool             `json:"pvp,omitempty"`
	Hardcore         *bool             `json:"hardcore,omitempty"`
	WhitelistEnabled *bool             `json:"whitelist_enabled,omitempty"`
	Seed             *string           `json:"seed,omitempty"`
	ViewDistance     *int              `json:"view_distance,omitempty"`
	Properties       map[string]string `json:"properties,omitempty"`
	PlayerAddress    *string           `json:"player_address,omitempty"`
	LANVisible       *bool             `json:"lan_visible,omitempty"`
}

// InstanceConfig is the schema of the same name.
type InstanceConfig struct {
	MemoryMB    int      `json:"memory_mb"`
	CPULimit    *float64 `json:"cpu_limit"`
	StopTimeout int      `json:"stop_timeout_seconds"`
	Settings    Settings `json:"settings"`
}

var (
	// Entries of server.properties that have a field of their own.
	ownField = []string{"motd", "max-players", "difficulty", "gamemode", "pvp", "hardcore", "white-list", "view-distance", "level-seed"}
	// Entries that the platform depends on.
	lockedEntries  = []string{"online-mode", "server-ip", "server-port", "enable-status", "level-name", "enable-rcon", "enable-query"}
	lockedPrefixes = []string{"rcon.", "query.", "management-server-"}
	// Entries that only matter when a world is created.
	worldEntries = []string{"level-type", "generator-settings"}
)

func locked(name, why string) error {
	e := httpapi.Conflict("locked_setting", name+" "+why)
	e.Details = map[string]any{"setting": name}
	return e
}

// checkSettings refuses locked entries. old holds the settings in use, or is
// nil for something that is not deployed yet.
func checkSettings(kind, software string, s Settings, old *Settings) error {
	if kind == "proxy" {
		rest := s
		rest.MOTD, rest.MaxPlayers, rest.LANVisible = nil, nil, nil
		if len(rest.Properties) == 0 {
			rest.Properties = nil
		}
		if !reflect.DeepEqual(rest, Settings{}) {
			return httpapi.Conflict("locked_setting", "A proxy only has a welcome message, a player limit and whether the local network sees it")
		}
	}
	if software == "bedrock" {
		if err := checkBedrock(s); err != nil {
			return err
		}
	} else if s.PlayerAddress != nil {
		return httpapi.Invalid("Only a Bedrock server has an address for players")
	} else if s.LANVisible != nil && kind != "proxy" {
		return httpapi.Invalid("Only a Bedrock server or a proxy can be shown in the local network")
	}
	for name := range s.Properties {
		if strings.ContainsAny(name, "=:# \t\r\n\\") || name == "" {
			return httpapi.Invalid(fmt.Sprintf("%q is not a name for a server.properties entry", name))
		}
		if slices.Contains(ownField, name) {
			return locked(name, "has its own field")
		}
		if slices.Contains(lockedEntries, name) || slices.ContainsFunc(lockedPrefixes, func(p string) bool { return strings.HasPrefix(name, p) }) {
			return locked(name, "is controlled by the platform")
		}
	}
	if old == nil {
		return nil
	}
	if !reflect.DeepEqual(s.Seed, old.Seed) {
		return locked("seed", "cannot change after deployment")
	}
	for _, name := range worldEntries {
		a, was := old.Properties[name]
		b, is := s.Properties[name]
		if was != is || a != b {
			return locked(name, "cannot change after deployment")
		}
	}
	return nil
}

func (s Settings) lanVisible() bool { return s.LANVisible != nil && *s.LANVisible }

// CompareVersions compares dotted numbers such as 1.21.4 or 26.3.
func CompareVersions(a, b string) int {
	parse := func(s string) (out [4]int) {
		fmt.Sscanf(s, "%d.%d.%d.%d", &out[0], &out[1], &out[2], &out[3])
		return out
	}
	x, y := parse(a), parse(b)
	return slices.Compare(x[:], y[:])
}

// oldest is the first Minecraft version that supports modern forwarding.
// NeoForge has no older one.
var oldest = map[string]string{"paper": "1.13", "fabric": "1.13", "forge": "1.14", "neoforge": NeoForgeFirst}

func supportsForwarding(software string, version *string) bool {
	return version != nil && oldest[software] != "" && CompareVersions(*version, oldest[software]) >= 0
}

func needsMod(software string) bool { return RunsMods(software) }

// RunsMods reports whether servers of this type run mods, and not plugins.
func RunsMods(software string) bool {
	return software == "fabric" || software == "forge" || software == "neoforge"
}

// NeoForgeFirst is the first Minecraft version of NeoForge. It was still a copy
// of Forge then: it runs the same mods, and has the version numbers of Forge.
const NeoForgeFirst = "1.20.1"

// NeoForgeGame returns the Minecraft version that a version of NeoForge is made
// for, or nothing if the number does not tell. 21.1.100 is for 1.21.1, 21.0.10
// for 1.21, and 26.1.2.5 for 26.1.2.
func NeoForgeGame(version string) string {
	number, _, _ := strings.Cut(version, "-") // -beta
	if !versionPattern.MatchString(number) {
		return ""
	}
	p := strings.Split(number, ".")
	switch {
	case len(p) == 3 && p[0] == "47":
		return NeoForgeFirst
	case len(p) == 3:
		p = []string{"1", p[0], p[1]}
	case len(p) == 4:
		p = p[:3]
	default:
		return ""
	}
	return strings.TrimSuffix(strings.Join(p, "."), ".0")
}
