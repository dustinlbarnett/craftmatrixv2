// Package protect has the plugin that lets only operators change the worlds of a
// server. See README.md.
package protect

import (
	_ "embed"
	"strings"
)

// Jar is what build.sh made from src.
//
//go:embed craftmatrix-protect.jar
var Jar []byte

//go:embed VERSION
var version string

// Version is the one that the plugin calls itself.
var Version = strings.TrimSpace(version)

const (
	// Project is how the plugin is listed among the plugins of a server. Its
	// source is the same as that of the lobby.
	Project  = "protect"
	FileName = "craftmatrix-protect.jar"

	// MinecraftVersion is the oldest that the plugin runs on.
	MinecraftVersion = "1.20"
)
