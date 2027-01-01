package ops

import (
	"bytes"
	"cmp"
	"fmt"
	"net"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
	"go.yaml.in/yaml/v4"
)

// ProxyConfig is the complete server list of a proxy, as in ConfigureProxyRequest.
type ProxyConfig struct {
	Revision         int          `json:"revision"`
	ForwardingSecret string       `json:"forwarding_secret"`
	Backends         []Backend    `json:"backends"`
	ForcedHosts      []ForcedHost `json:"forced_hosts"`
}

type Backend struct {
	Alias        string `json:"alias"`
	Address      string `json:"address"`
	Port         int    `json:"port"`
	DefaultOrder *int   `json:"default_order"`
	Outside      bool   `json:"outside"`
}

type ForcedHost struct {
	Domain  string   `json:"domain"`
	Aliases []string `json:"aliases"`
}

// edit is a new content for a text file, or its removal when Text is nil.
type edit struct {
	Path string
	Text *string
}

const (
	velocityFile = "velocity.toml"
	secretFile   = "forwarding.secret"
	geyserFile   = "plugins/Geyser-Velocity/config.yml"
)

// forwardingFiles are where each server type keeps the forwarding secret.
var forwardingFiles = map[string][]string{
	"paper":  {"config/paper-global.yml", "paper.yml", "spigot.yml"},
	"fabric": {"config/FabricProxy-Lite.toml"},
	// The mod renamed its file in version 1.2.
	"forge":    {"config/proxy-compatible-forge.toml", "config/pcf-common.toml"},
	"neoforge": {"config/proxy-compatible-forge.toml", "config/pcf-common.toml"},
	"velocity": {velocityFile, secretFile},
}

// managedFiles returns the files that write_config can change.
func managedFiles(s Spec) []string {
	if s.Network.Bedrock != nil {
		return append(slices.Clone(forwardingFiles[s.Software]), geyserFile)
	}
	return forwardingFiles[s.Software]
}

// older reports whether the version is known and below major.minor.
func older(v *string, major, minor int) bool {
	if v == nil {
		return false
	}
	parts := strings.SplitN(*v, ".", 3)
	if len(parts) < 2 {
		return false
	}
	a, err := strconv.Atoi(parts[0])
	b, err2 := strconv.Atoi(strings.FieldsFunc(parts[1]+" ", func(r rune) bool { return r < '0' || r > '9' })[0])
	if err != nil || err2 != nil {
		return false
	}
	return a < major || a == major && b < minor
}

// serverConfig returns the edits that turn Velocity modern forwarding on or
// off. files holds the current texts. A missing file is left out.
func serverConfig(s Spec, files map[string]string) ([]edit, error) {
	secret, on := s.secret(), s.ForwardingSecret != nil
	var out []edit
	set := func(name, text string, err error) error {
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		if old, ok := files[name]; !ok || old != text {
			out = append(out, edit{name, &text})
		}
		return nil
	}
	switch s.Software {
	case "paper":
		name, keys := "config/paper-global.yml", []string{"proxies", "velocity"}
		if older(s.MinecraftVersion, 1, 19) {
			name, keys = "paper.yml", []string{"settings", "velocity-support"}
		}
		if old, ok := files[name]; ok || on {
			text, err := setYAML(old, keys, map[string]any{"enabled": on, "online-mode": true, "secret": secret})
			if err := set(name, text, err); err != nil {
				return nil, err
			}
		}
		// The older BungeeCord forwarding trusts anyone, so it is always off.
		if old, ok := files["spigot.yml"]; ok {
			text, err := setYAML(old, []string{"settings"}, map[string]any{"bungeecord": false})
			if err := set("spigot.yml", text, err); err != nil {
				return nil, err
			}
		}
	case "fabric":
		name := "config/FabricProxy-Lite.toml"
		if old, ok := files[name]; ok || on {
			text, err := setTOML(old, nil, map[string]any{"secret": secret, "hackOnlineMode": on})
			if err := set(name, text, err); err != nil {
				return nil, err
			}
		}
	case "forge", "neoforge": // the same mod for both
		for _, f := range []struct {
			name, table string
			values      map[string]any
		}{
			{"config/proxy-compatible-forge.toml", "forwarding", map[string]any{"enabled": on, "mode": "MODERN", "secret": secret}},
			{"config/pcf-common.toml", "modernForwarding", map[string]any{"forwardingSecret": secret}},
		} {
			if old, ok := files[f.name]; ok || on {
				text, err := setTOML(old, []string{f.table}, f.values)
				if err := set(f.name, text, err); err != nil {
					return nil, err
				}
			}
		}
	}
	return out, nil
}

// proxyConfig returns the edits for velocity.toml and its secret. Entries that
// the platform does not manage stay as they are.
func proxyConfig(s Spec, c *ProxyConfig, files map[string]string) ([]edit, error) {
	doc := map[string]any{}
	if old, ok := files[velocityFile]; ok {
		if _, err := toml.Decode(old, &doc); err != nil {
			return nil, fmt.Errorf("%s: %w", velocityFile, err)
		}
	} else {
		doc["config-version"] = "2.7"
	}
	doc["bind"] = fmt.Sprintf("0.0.0.0:%d", gamePort)
	doc["online-mode"] = true
	doc["player-info-forwarding-mode"] = "modern"
	doc["forwarding-secret-file"] = secretFile
	delete(doc, "forwarding-secret") // the old place, before config version 2
	if s.Settings.MOTD != nil {
		doc["motd"] = miniMessage(*s.Settings.MOTD)
	}
	if s.Settings.MaxPlayers != nil {
		doc["show-max-players"] = *s.Settings.MaxPlayers
	}
	secret := s.secret()
	if c != nil {
		secret = c.ForwardingSecret
		servers, landing := map[string]any{}, []Backend{}
		for _, b := range c.Backends {
			servers[b.Alias] = net.JoinHostPort(b.Address, strconv.Itoa(b.Port))
			if b.DefaultOrder != nil {
				landing = append(landing, b)
			}
		}
		slices.SortStableFunc(landing, func(a, b Backend) int { return cmp.Compare(*a.DefaultOrder, *b.DefaultOrder) })
		try := []string{}
		for _, b := range landing {
			try = append(try, b.Alias)
		}
		servers["try"] = try
		doc["servers"] = servers
		hosts := map[string]any{}
		for _, h := range c.ForcedHosts {
			hosts[h.Domain] = h.Aliases
		}
		doc["forced-hosts"] = hosts
	} else if _, ok := doc["servers"]; !ok {
		doc["servers"], doc["forced-hosts"] = map[string]any{"try": []string{}}, map[string]any{}
	}
	text, err := encodeTOML(doc)
	if err != nil {
		return nil, err
	}
	var out []edit
	if files[velocityFile] != text {
		out = append(out, edit{velocityFile, &text})
	}
	if secret != "" && files[secretFile] != secret {
		out = append(out, edit{secretFile, &secret})
	}
	if b := s.Network.Bedrock; b != nil {
		text, err := geyserConfig(files[geyserFile], *b)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", geyserFile, err)
		}
		if files[geyserFile] != text {
			out = append(out, edit{geyserFile, &text})
		}
	}
	return out, nil
}

// geyserConfig sets how Bedrock players reach Geyser, and lets Floodgate vouch
// for them. Geyser adds everything that is missing, so the text may be empty.
//
// Bedrock clients ask for a connection through TCP, and get the addresses and
// the port for UDP as the answer. Both use the same port.
func geyserConfig(text string, b BedrockAccess) (string, error) {
	for _, part := range []struct {
		keys   []string
		values map[string]any
	}{
		{[]string{"bedrock"}, map[string]any{"address": "0.0.0.0", "port": b.Port, "webrtc-port": 0, "transport": "nethernet", "clone-remote-port": false}},
		{[]string{"bedrock", "signaling"}, map[string]any{"mode": "builtin", "advertise-addresses": b.Addresses}},
		{[]string{"java"}, map[string]any{"auth-type": "floodgate"}},
	} {
		var err error
		if text, err = setYAML(text, part.keys, part.values); err != nil {
			return "", err
		}
	}
	return text, nil
}

var (
	// legacyCode is a color code as servers take it, and hexCode one for any color.
	legacyCode = regexp.MustCompile(`§.?`)
	hexCode    = regexp.MustCompile(`(?i)§x((?:§[0-9a-f]){6})`)
	miniTags   = map[string]string{
		"0": "black", "1": "dark_blue", "2": "dark_green", "3": "dark_aqua", "4": "dark_red", "5": "dark_purple", "6": "gold", "7": "gray",
		"8": "dark_gray", "9": "blue", "a": "green", "b": "aqua", "c": "red", "d": "light_purple", "e": "yellow", "f": "white",
	}
	miniStyles = map[string]string{"k": "obfuscated", "l": "bold", "m": "strikethrough", "n": "underlined", "o": "italic", "r": "reset"}
)

// miniMessage turns color codes into the tags of Velocity, which does not start
// with the codes. A color also ends the styles before it, as it does in a server.
func miniMessage(text string) string {
	text = hexCode.ReplaceAllStringFunc(text, func(code string) string {
		return "<reset><#" + strings.ReplaceAll(code, "§", "")[1:] + ">"
	})
	return legacyCode.ReplaceAllStringFunc(text, func(code string) string {
		code = strings.ToLower(strings.TrimPrefix(code, "§"))
		if color := miniTags[code]; color != "" {
			return "<reset><" + color + ">"
		}
		if style := miniStyles[code]; style != "" {
			return "<" + style + ">"
		}
		return ""
	})
}

// checkProxyConfig refuses a list that Velocity could not load.
func checkProxyConfig(c ProxyConfig) error {
	known := map[string]bool{}
	for _, b := range c.Backends {
		// "try" is the name of the landing list in the same table.
		if l := strings.ToLower(b.Alias); known[l] || l == "try" {
			return fmt.Errorf("the server name %q is used twice or reserved", b.Alias)
		} else {
			known[l] = true
		}
		if b.Address == "" || strings.ContainsFunc(b.Address, func(r rune) bool { return r <= ' ' || r == '"' || r > '~' || r == '/' }) {
			return fmt.Errorf("the address of server %q is not valid", b.Alias)
		}
	}
	for _, h := range c.ForcedHosts {
		for _, a := range h.Aliases {
			if !known[strings.ToLower(a)] {
				return fmt.Errorf("the domain %s leads to the unknown server %q", h.Domain, a)
			}
		}
	}
	return nil
}

func encodeTOML(doc map[string]any) (string, error) {
	var b bytes.Buffer
	e := toml.NewEncoder(&b)
	e.Indent = ""
	err := e.Encode(doc)
	return b.String(), err
}

func setTOML(text string, table []string, values map[string]any) (string, error) {
	doc := map[string]any{}
	if _, err := toml.Decode(text, &doc); err != nil {
		return "", err
	}
	at := doc
	for _, k := range table {
		next, ok := at[k].(map[string]any)
		if !ok {
			next = map[string]any{}
			at[k] = next
		}
		at = next
	}
	same := true
	for k, v := range values {
		same = same && at[k] == v
		at[k] = v
	}
	if same {
		return text, nil
	}
	return encodeTOML(doc)
}

// setYAML changes values in a mapping and keeps comments and order.
func setYAML(text string, keys []string, values map[string]any) (string, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(text), &doc); err != nil {
		return "", err
	}
	if doc.Kind == 0 || len(doc.Content) == 0 {
		doc = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}}
	}
	at := doc.Content[0]
	child := func(m *yaml.Node, key string) *yaml.Node {
		for i := 0; i+1 < len(m.Content); i += 2 {
			if m.Content[i].Value == key {
				return m.Content[i+1]
			}
		}
		n := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, n)
		return n
	}
	for _, k := range keys {
		if at.Kind == yaml.AliasNode {
			return "", fmt.Errorf("%s is an alias, which is not supported", k)
		}
		if at.Kind != yaml.MappingNode {
			*at = yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		}
		at = child(at, k)
	}
	if at.Kind != yaml.MappingNode {
		*at = yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	}
	changed := false
	for _, k := range slices.Sorted(mapKeys(values)) {
		var n yaml.Node
		if err := n.Encode(values[k]); err != nil {
			return "", err
		}
		old := child(at, k)
		if old.Kind == yaml.ScalarNode && old.Value == n.Value && old.Tag == n.Tag {
			continue
		}
		changed = true
		n.HeadComment, n.LineComment, n.FootComment = old.HeadComment, old.LineComment, old.FootComment
		*old = n
	}
	if !changed {
		return text, nil
	}
	var b bytes.Buffer
	e := yaml.NewEncoder(&b)
	e.SetIndent(2)
	if err := e.Encode(&doc); err != nil {
		return "", err
	}
	return b.String(), e.Close()
}

func mapKeys(m map[string]any) func(func(string) bool) {
	return func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

// secretMarker stands for the forwarding secret in texts that leave the host.
const secretMarker = "<managed by CraftMatrix>"

func hideSecret(text, secret string) string {
	if secret == "" {
		return text
	}
	return strings.ReplaceAll(text, secret, secretMarker)
}

func putSecret(text, secret string) string { return strings.ReplaceAll(text, secretMarker, secret) }

var textTypes = []string{".yml", ".yaml", ".toml", ".json", ".json5", ".properties", ".conf", ".cfg", ".ini", ".txt", ".hocon"}

// notEditable are files that the list of settings files leaves out, because
// they are managed in another way or are not settings.
var notEditable = []string{"server.properties", velocityFile, secretFile, "eula.txt", "whitelist.json", "ops.json", "banned-players.json",
	"banned-ips.json", ".rcon-cli.env", ".rcon-cli.yaml", allowlistFile, permissionsFile, "usercache.json", "usernamecache.json", "version_history.json", "help.yml",
	"plugins/" + geyserExtensions + "/mcxboxbroadcast/cache.json"} // holds a Microsoft sign-in

// notSettings are folders without settings files.
var notSettings = []string{"logs", "libraries", "versions", "cache", "crash-reports", "bundler", "plugins/.paper-remapped", "debug"}

// bedrockFolders come with the server or with add-ons, or hold the world.
var bedrockFolders = []string{"behavior_packs", "resource_packs", "development_behavior_packs", "development_resource_packs", "definitions", "treatments",
	"structures", "world_templates", "minecraftpe", "premium_cache", "worlds", "data", "profile"}

// editable reports whether a file belongs in the list of settings files.
func editable(p string) bool {
	if slices.Contains(notEditable, p) || !slices.Contains(textTypes, strings.ToLower(path.Ext(p))) {
		return false
	}
	return !slices.ContainsFunc(strings.Split(p, "/"), func(s string) bool { return strings.HasPrefix(s, ".") })
}
