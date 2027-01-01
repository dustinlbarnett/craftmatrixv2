package ops

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"craftmatrix/internal/agent/core"
	"craftmatrix/internal/agent/ops/engine"
	"craftmatrix/internal/bedrock"
)

// Spec is the complete wanted state of one container, as in InstanceSpec.
type Spec struct {
	Name             string   `json:"name"`
	Kind             string   `json:"kind"`     // server or proxy
	Software         string   `json:"software"` // paper, fabric, forge, bedrock or velocity
	MinecraftVersion *string  `json:"minecraft_version"`
	Image            string   `json:"image"`
	MemoryMB         int      `json:"memory_mb"`
	CPULimit         *float64 `json:"cpu_limit"`
	StopTimeout      int      `json:"stop_timeout_seconds"`
	Settings         Settings `json:"settings"`
	VolumeName       string   `json:"volume_name"`
	Network          struct {
		Bind         string  `json:"bind"` // public, private or none
		HostPort     *int    `json:"host_port"`
		ProxyNetwork *string `json:"proxy_network"`
		// Bedrock lets Bedrock players join a proxy through its Geyser plugin.
		Bedrock *BedrockAccess `json:"bedrock,omitempty"`
	} `json:"network"`
	ForwardingSecret *string `json:"forwarding_secret"`
	// LoaderVersion pins Fabric or Forge to what a modpack was made with.
	LoaderVersion string `json:"loader_version,omitempty"`
}

// BedrockAccess is where Geyser waits for players.
type BedrockAccess struct {
	Port int `json:"port"` // on the host and in the container, because Geyser tells it to players
	// Addresses lead players to the host. Geyser cannot know them, because it
	// only sees the network of its container.
	Addresses []string `json:"addresses"`
}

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
	// PlayerAddress is what a Bedrock server tells players to connect to.
	PlayerAddress *string `json:"player_address,omitempty"`
	// LANVisible lets games in the network of the host find a Bedrock server or
	// a proxy.
	LANVisible *bool `json:"lan_visible,omitempty"`
}

func (s Spec) proxy() bool { return s.Kind == "proxy" }

func (s Spec) secret() string {
	if s.ForwardingSecret == nil {
		return ""
	}
	return *s.ForwardingSecret
}

// pluginDir is where the server loads plugins or mods from.
func (s Spec) pluginDir() string {
	if s.Software == "fabric" || s.Software == "forge" {
		return "mods"
	}
	return "plugins"
}

// Inside the container, Java servers and proxies always listen on gamePort, and
// Bedrock servers on bedrockPort.
const (
	gamePort    = 25565
	bedrockPort = 19132
)

func (s Spec) bedrock() bool { return s.Software == "bedrock" }

// port is a port of the container that is published on the host.
type port struct {
	Container, Host int
	// Bedrock connects through TCP and then plays through UDP. Both have the
	// same number, so one number is all that people have to open.
	UDP bool
}

func (p port) protocols() []string {
	if p.UDP {
		return []string{"tcp", "udp"}
	}
	return []string{"tcp"}
}

// listens is the port inside the container that players connect to.
func (s Spec) listens() int {
	if s.bedrock() {
		return bedrockPort
	}
	return gamePort
}

// ports returns what the instance publishes. A number belongs to one instance
// on a host, whatever the protocols.
func (s Spec) ports() []port {
	if s.Network.Bind == "none" || s.Network.HostPort == nil {
		return nil
	}
	out := []port{{Container: s.listens(), Host: *s.Network.HostPort, UDP: s.bedrock()}}
	if b := s.Network.Bedrock; b != nil {
		out = append(out, port{Container: b.Port, Host: b.Port, UDP: true})
	}
	return out
}

var (
	addressRE  = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)
	volumeRE   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,200}$`)
	imageRE    = regexp.MustCompile(`^[a-z0-9][A-Za-z0-9._/:@-]{0,300}$`)
	versionRE  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._ -]{0,63}$`)
	loaderRE   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.+_-]{0,63}$`)
	propertyRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)
)

// lockedProperties are set by the platform. See InstanceSettings.
var lockedProperties = []string{"online-mode", "server-ip", "server-port", "enable-status", "level-name", "enable-rcon",
	// These have a field of their own.
	"motd", "max-players", "difficulty", "gamemode", "pvp", "hardcore", "white-list", "enforce-whitelist", "level-seed", "view-distance"}

// javaName is stricter than the contract, because names become part of commands.
var javaName = regexp.MustCompile(`^[A-Za-z0-9_]{3,16}$`)

func (s Spec) checkName(name string) error {
	if s.bedrock() && bedrock.IsGamertag(name) || !s.bedrock() && javaName.MatchString(name) {
		return nil
	}
	return core.Refusef(400, "invalid_request", "%q is not the name of a player", name)
}

var lockedPrefixes = []string{"rcon.", "query.", "enable-query", "management-server-"}

// newWorldOnly cannot change once the world exists.
var newWorldOnly = []string{"level-type", "generator-settings"}

func (s Spec) validate() error {
	bad := func(format string, a ...any) error { return core.Refusef(400, "invalid_request", format, a...) }
	switch {
	case s.proxy() != (s.Software == "velocity"):
		return bad("%s cannot run as a %s", s.Software, s.Kind)
	case !volumeRE.MatchString(s.VolumeName):
		return bad("spec.volume_name is not a volume name")
	case !imageRE.MatchString(s.Image):
		return bad("spec.image is not an image name")
	case s.MinecraftVersion != nil && !versionRE.MatchString(*s.MinecraftVersion):
		return bad("spec.minecraft_version is not a version")
	case s.LoaderVersion != "" && (s.pluginDir() != "mods" || !loaderRE.MatchString(s.LoaderVersion)):
		return bad("spec.loader_version is not a version of Fabric or Forge")
	case s.CPULimit != nil && (*s.CPULimit < 0.01 || *s.CPULimit > 1024):
		return bad("spec.cpu_limit is out of range")
	case s.Network.ProxyNetwork != nil && !volumeRE.MatchString(*s.Network.ProxyNetwork):
		return bad("spec.network.proxy_network is not a network name")
	case s.Network.Bind != "none" && (s.Network.HostPort == nil || *s.Network.HostPort < 1 || *s.Network.HostPort > 65535):
		return bad("spec.network.host_port is needed to publish a port")
	case s.ForwardingSecret != nil && (len(*s.ForwardingSecret) < 16 || strings.ContainsFunc(*s.ForwardingSecret, func(r rune) bool { return r <= ' ' || r > '~' })):
		return bad("spec.forwarding_secret needs at least 16 printable characters")
	}
	if b := s.Network.Bedrock; b != nil {
		switch {
		case !s.proxy() || s.Network.Bind != "public":
			return bad("spec.network.bedrock is only for a proxy that players can reach")
		case b.Port < 1024 || b.Port > 65535 || b.Port == gamePort || b.Port == *s.Network.HostPort:
			return bad("spec.network.bedrock.port cannot be used")
		case len(b.Addresses) == 0 || slices.ContainsFunc(b.Addresses, func(a string) bool { return !addressRE.MatchString(a) }):
			return bad("spec.network.bedrock.addresses needs IPv4 addresses or domain names")
		}
	}
	if set := s.Settings; s.proxy() && (set.Difficulty != nil || set.Gamemode != nil || set.PVP != nil || set.Hardcore != nil ||
		set.WhitelistEnabled != nil || set.Seed != nil || set.ViewDistance != nil || len(set.Properties) > 0) {
		return bad("a proxy accepts only motd, max_players and lan_visible as settings")
	}
	for _, text := range []*string{s.Settings.MOTD, s.Settings.Seed} {
		if text != nil && strings.ContainsAny(*text, "\r\n\x00") {
			return bad("motd and seed must be one line")
		}
	}
	if s.bedrock() {
		return s.validateBedrock()
	}
	if s.Settings.PlayerAddress != nil {
		return bad("only a Bedrock server has a player_address")
	}
	if s.Settings.LANVisible != nil && !s.proxy() {
		return bad("only a Bedrock server or a proxy has lan_visible")
	}
	for k, v := range s.Settings.Properties {
		name := strings.ToLower(k)
		if !propertyRE.MatchString(k) || strings.ContainsAny(v, "\r\n\x00") {
			return bad("spec.settings.properties: %q is not a valid entry", k)
		}
		if slices.Contains(lockedProperties, name) || slices.ContainsFunc(lockedPrefixes, func(p string) bool { return strings.HasPrefix(name, p) }) {
			return bad("spec.settings.properties: %q is managed by the platform", k)
		}
	}
	return nil
}

// validateChange refuses what cannot change after deployment.
func (s Spec) validateChange(old Spec) error {
	bad := func(what string) error {
		return core.Refusef(400, "invalid_request", "%s cannot change after deployment", what)
	}
	switch {
	case s.Kind != old.Kind || s.Software != old.Software:
		return bad("The kind and software of an instance")
	case s.VolumeName != old.VolumeName:
		return bad("The volume of an instance")
	case s.Settings.Seed != nil && (old.Settings.Seed == nil || *s.Settings.Seed != *old.Settings.Seed):
		return bad("The world seed")
	}
	for _, k := range newWorldOnly {
		if v, ok := s.Settings.Properties[k]; ok && v != old.Settings.Properties[k] {
			return bad(k)
		}
	}
	return nil
}

// heap leaves room for what Java uses besides its heap.
func heap(memoryMB int) int {
	other := min(max(memoryMB/4, 400), 2048)
	return max(memoryMB-other, memoryMB/2)
}

// firstHeap is what a server's heap starts with. Java keeps at least that much
// for good, so with the whole heap an idle server would hold on to all of it.
func firstHeap(memoryMB int) int { return min(512, heap(memoryMB)) }

// javaOptions make Java use less memory. An idle server gives back the part of
// its heap that is free beyond 40%, 5 to 10 minutes after its last work.
//
// The first option lets older versions of Java skip what they do not know. Java
// 24 knows the last one, but starts with it only if the second one comes first.
var javaOptions = "JVM_XX_OPTS=" + strings.Join([]string{
	"-XX:+IgnoreUnrecognizedVMOptions",
	"-XX:+UnlockExperimentalVMOptions",
	"-XX:G1PeriodicGCInterval=300000", // milliseconds
	"-XX:MaxHeapFreeRatio=40",
	"-XX:+UseCompactObjectHeaders", // a normal option from Java 25 on
}, " ")

// env turns the spec into the variables that the image understands. The image
// writes them to server.properties at each start and leaves other entries alone.
func (s Spec) env() []string {
	if s.bedrock() {
		return s.bedrockEnv()
	}
	mem := fmt.Sprintf("MEMORY=%dM", heap(s.MemoryMB))
	if s.proxy() {
		// A proxy starts small and takes more only when it needs it.
		return []string{"TYPE=VELOCITY", mem, "INIT_MEMORY=64M", javaOptions, "ENABLE_RCON=false", fmt.Sprintf("SERVER_PORT=%d", gamePort)}
	}
	out := []string{
		"EULA=TRUE", mem, fmt.Sprintf("INIT_MEMORY=%dM", firstHeap(s.MemoryMB)), javaOptions, "TYPE=" + strings.ToUpper(s.Software),
		"ENABLE_RCON=true", // no password here: the image makes a new one at each start
		// A second way to stop the server, for when RCON does not work.
		"CREATE_CONSOLE_IN_PIPE=true",
		// After SIGTERM, the image kills the server when this ends. A force kill
		// must always be a separate request.
		"STOP_DURATION=86400",
		fmt.Sprintf("SERVER_PORT=%d", gamePort), "SERVER_IP=", "ENABLE_QUERY=false", "ENABLE_STATUS=true",
		"ONLINE_MODE=" + strconv.FormatBool(s.ForwardingSecret == nil),
	}
	if s.MinecraftVersion != nil {
		out = append(out, "VERSION="+*s.MinecraftVersion)
	}
	if s.LoaderVersion != "" {
		out = append(out, map[string]string{"fabric": "FABRIC_LOADER_VERSION=", "forge": "FORGE_VERSION="}[s.Software]+s.LoaderVersion)
	}
	str := func(name string, v *string) {
		if v != nil {
			out = append(out, name+"="+*v)
		}
	}
	number := func(name string, v *int) {
		if v != nil {
			out = append(out, name+"="+strconv.Itoa(*v))
		}
	}
	flag := func(name string, v *bool) {
		if v != nil {
			out = append(out, name+"="+strconv.FormatBool(*v))
		}
	}
	set := s.Settings
	str("MOTD", set.MOTD)
	number("MAX_PLAYERS", set.MaxPlayers)
	str("DIFFICULTY", set.Difficulty)
	str("MODE", set.Gamemode)
	flag("PVP", set.PVP)
	flag("HARDCORE", set.Hardcore)
	flag("ENABLE_WHITELIST", set.WhitelistEnabled)
	str("SEED", set.Seed)
	number("VIEW_DISTANCE", set.ViewDistance)
	if len(set.Properties) > 0 {
		var lines []string
		for _, k := range slices.Sorted(maps.Keys(set.Properties)) {
			lines = append(lines, k+"="+set.Properties[k])
		}
		out = append(out, "CUSTOM_SERVER_PROPERTIES="+strings.Join(lines, "\n"))
	}
	return out
}

const (
	instanceLabel = "craftmatrix.instance"
	ownedLabel    = "craftmatrix"
	// plainNetwork is for instances without a proxy network.
	plainNetwork = "craftmatrix"
)

func containerName(id string) string { return "cm-" + id }
func oldName(id string) string       { return containerName(id) + "-old" }

// container is the engine's description of the instance.
func (s Spec) container(id, privateAddress string, e engine.Info) map[string]any {
	data := "/data"
	if s.proxy() {
		data = "/server"
	}
	network := plainNetwork
	if s.Network.ProxyNetwork != nil {
		network = *s.Network.ProxyNetwork
	}
	exposed := map[string]any{fmt.Sprintf("%d/tcp", s.listens()): map[string]any{}}
	host := map[string]any{
		"Binds":       []string{s.VolumeName + ":" + data},
		"NetworkMode": network,
		// With unless-stopped, both engines start a server again after a clean stop.
		"RestartPolicy": map[string]any{"Name": "on-failure"},
		"SecurityOpt":   []string{"no-new-privileges"},
		"CapDrop":       []string{"NET_RAW", "MKNOD", "AUDIT_WRITE", "SETFCAP", "SETPCAP", "NET_BIND_SERVICE", "SYS_CHROOT"},
		"LogConfig":     map[string]any{"Type": "json-file", "Config": map[string]string{"max-size": "20m", "max-file": "3"}},
	}
	bindings := map[string]any{}
	for _, p := range s.ports() {
		b := map[string]string{"HostPort": strconv.Itoa(p.Host)}
		if s.Network.Bind == "private" {
			b["HostIp"] = privateAddress
		}
		for _, protocol := range p.protocols() {
			name := fmt.Sprintf("%d/%s", p.Container, protocol)
			exposed[name], bindings[name] = map[string]any{}, []map[string]string{b}
		}
	}
	if s.lan() && e.Rootless {
		// The agent cannot reach the container's network, so the engine picks a
		// port for it that only this host has.
		name := fmt.Sprintf("%d/udp", lanPort)
		exposed[name], bindings[name] = map[string]any{}, []map[string]string{{"HostIp": "127.0.0.1", "HostPort": ""}}
	}
	if len(bindings) > 0 {
		host["PortBindings"] = bindings
	}
	if e.MemoryLimit {
		host["Memory"] = int64(s.MemoryMB) << 20
	}
	if s.CPULimit != nil && e.CPULimit {
		host["NanoCpus"] = int64(*s.CPULimit * 1e9)
	}
	return map[string]any{
		"Image": s.Image, "Env": s.env(),
		"Labels":       map[string]string{ownedLabel: "1", instanceLabel: id},
		"ExposedPorts": exposed,
		// Used only when the engine itself shuts down.
		"StopTimeout": s.StopTimeout,
		"HostConfig":  host,
	}
}

// decode reads a request that already matches the contract.
func decode[T any](raw []byte) (v T, err error) {
	if err := json.Unmarshal(raw, &v); err != nil {
		return v, core.Refusef(400, "invalid_request", "%v", err)
	}
	return v, nil
}
