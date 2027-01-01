// Package properties holds the rules for entries of server.properties that
// people add by hand to a Java server. The control plane and the agent both use
// them, so that nothing is saved that the host then refuses.
package properties

import (
	"regexp"
	"slices"
	"strings"
)

var (
	valid = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)
	// ownField has a field of its own in InstanceSettings. The one for the
	// whitelist stands for both of its entries.
	ownField = []string{"motd", "max-players", "difficulty", "gamemode", "pvp", "hardcore", "white-list", "enforce-whitelist", "view-distance", "level-seed"}
	// platform is what the platform depends on.
	platform = []string{"online-mode", "server-ip", "server-port", "enable-status", "level-name", "enable-rcon"}
	prefixes = []string{"rcon.", "query.", "enable-query", "management-server-"}
)

// Valid reports whether a text can be the name of an entry.
func Valid(name string) bool { return valid.MatchString(name) }

// Locked says why an entry cannot be set by hand, or is empty.
func Locked(name string) string {
	name = strings.ToLower(name)
	switch {
	case slices.Contains(ownField, name):
		return "has its own field"
	case slices.Contains(platform, name) || slices.ContainsFunc(prefixes, func(p string) bool { return strings.HasPrefix(name, p) }):
		return "is controlled by the platform"
	}
	return ""
}
