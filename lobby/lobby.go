// Package lobby has the plugin that puts portals to the other servers behind a
// proxy into a lobby. See README.md.
package lobby

import (
	_ "embed"
	"strings"
)

// Jar is what build.sh made from src.
//
//go:embed craftmatrix-lobby.jar
var Jar []byte

//go:embed VERSION
var version string

// Version is the one that the plugin calls itself.
var Version = strings.TrimSpace(version)

const (
	// Source and Project are how the plugin is listed among the plugins of a server.
	Source  = "craftmatrix"
	Project = "lobby"

	// MinecraftVersion is the oldest that the plugin runs on.
	MinecraftVersion = "1.20"

	// ServersFile is read by the plugin, and StatusFile written by it.
	ServersFile = "plugins/CraftMatrixLobby/servers.json"
	StatusFile  = "plugins/CraftMatrixLobby/status.json"
)
