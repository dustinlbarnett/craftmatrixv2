package unpack

import (
	"net"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
)

// ProxyInfo is ProxyFileInfo of the contract: what velocity.toml lists.
type ProxyInfo struct {
	Backends       []Backend    `json:"backends"`
	Landing        []string     `json:"landing"`
	ForcedHosts    []ForcedHost `json:"forced_hosts"`
	ForwardingMode string       `json:"forwarding_mode"`
}

type Backend struct {
	Alias   string `json:"alias"`
	Address string `json:"address"`
	Port    int    `json:"port"`
}

type ForcedHost struct {
	Domain  string   `json:"domain"`
	Aliases []string `json:"aliases"`
}

var (
	aliasRE  = regexp.MustCompile(`^[^\x00-\x1f\x7f"\\]{1,64}$`)
	domainRE = regexp.MustCompile(`^[A-Za-z0-9.*_-]{1,253}$`)
	hostRE   = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,253}$`)
)

// readVelocity reads a velocity.toml. secretFile is where the forwarding
// secret is, and secret is set instead when an old version has it inline.
func readVelocity(text string) (info *ProxyInfo, secretFile, secret string, warnings []string, err error) {
	var file struct {
		Mode        string                    `toml:"player-info-forwarding-mode"`
		SecretFile  *string                   `toml:"forwarding-secret-file"`
		Secret      string                    `toml:"forwarding-secret"`
		Servers     map[string]toml.Primitive `toml:"servers"`
		ForcedHosts map[string]toml.Primitive `toml:"forced-hosts"`
	}
	bad := func(format string, a ...any) (*ProxyInfo, string, string, []string, error) {
		return nil, "", "", nil, invalid("velocity.toml: "+format, a...)
	}
	meta, err := toml.Decode(text, &file)
	if err != nil {
		return bad("%v", err)
	}
	info = &ProxyInfo{Backends: []Backend{}, Landing: []string{}, ForcedHosts: []ForcedHost{}}
	switch m := strings.ToLower(file.Mode); m {
	case "modern", "legacy", "bungeeguard", "none":
		info.ForwardingMode = m
	case "":
		info.ForwardingMode = "none"
	default:
		return bad("unknown forwarding mode %q", short(file.Mode))
	}

	// Velocity ignores upper and lower case in server names.
	known := map[string]string{}
	var try []string
	// Keys keeps the order of the file, which a Go map does not.
	for _, k := range meta.Keys() {
		if len(k) > 2 && k[0] == "servers" {
			return bad("the server name %q needs quotes", short(strings.Join(k[1:], ".")))
		}
		if len(k) != 2 || k[0] != "servers" {
			continue
		}
		alias, value := k[1], file.Servers[k[1]]
		var address string
		if meta.PrimitiveDecode(value, &address) != nil {
			if alias == "try" && meta.PrimitiveDecode(value, &try) == nil {
				continue
			}
			return bad("server %q has no address", short(alias))
		}
		if !aliasRE.MatchString(alias) {
			return bad("the server name %q cannot be used", short(alias))
		}
		if known[strings.ToLower(alias)] != "" {
			return bad("the server name %q appears twice", alias)
		}
		host, port, ok := splitAddress(address)
		if !ok {
			return bad("server %q has the unusable address %q", alias, short(address))
		}
		known[strings.ToLower(alias)] = alias
		info.Backends = append(info.Backends, Backend{alias, host, port})
	}
	if len(info.Backends) > 200 {
		return bad("more than 200 servers")
	}

	resolve := func(list []string, where string) []string {
		out := []string{}
		for _, a := range list {
			if name := known[strings.ToLower(a)]; name == "" {
				warnings = append(warnings, "velocity.toml names the unknown server \""+short(a)+"\" in "+where+". It is left out.")
			} else if !slices.Contains(out, name) {
				out = append(out, name)
			}
		}
		return out
	}
	info.Landing = resolve(try, "the join order")
	for _, k := range meta.Keys() {
		if len(k) > 2 && k[0] == "forced-hosts" {
			warnings = append(warnings, "velocity.toml has the domain \""+short(strings.Join(k[1:], "."))+"\" without quotes. It is left out.")
			continue
		}
		if len(k) != 2 || k[0] != "forced-hosts" || meta.Type(k...) == "Hash" {
			continue
		}
		var list []string
		if one := ""; meta.PrimitiveDecode(file.ForcedHosts[k[1]], &one) == nil {
			list = []string{one}
		} else if meta.PrimitiveDecode(file.ForcedHosts[k[1]], &list) != nil {
			return bad("the forced host %q has no server list", short(k[1]))
		}
		if !domainRE.MatchString(k[1]) {
			warnings = append(warnings, "velocity.toml has the unusable domain \""+short(k[1])+"\". It is left out.")
		} else if aliases := resolve(list, "the forced host "+k[1]); len(aliases) > 0 {
			info.ForcedHosts = append(info.ForcedHosts, ForcedHost{k[1], aliases})
		}
	}
	secretFile = "forwarding.secret"
	if file.SecretFile != nil {
		secretFile = *file.SecretFile
	}
	return info, secretFile, file.Secret, warnings, nil
}

func splitAddress(s string) (string, int, bool) {
	host, p, err := net.SplitHostPort(s)
	if err != nil {
		host, p = strings.Trim(s, "[]"), "25565"
	}
	port, err := strconv.Atoi(p)
	return host, port, err == nil && port > 0 && port < 65536 && hostRE.MatchString(host)
}
