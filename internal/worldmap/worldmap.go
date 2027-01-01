// Package worldmap holds what the control plane and the agent both have to know
// about the live map of a Java server. BlueMap draws it, as a plugin or mod in
// the server. The agent writes its settings and reads what it has drawn.
package worldmap

import "regexp"

const (
	// Project is how BlueMap is listed among the plugins of a server when it is
	// there for the map. Its source is the same as that of the lobby.
	Project = "map"
	// FileName tells the agent that this plugin is the one for the map.
	FileName = "craftmatrix-map.jar"
	// OldestMajor and OldestMinor are the first version of BlueMap that can leave out its 3D models,
	// which take far more space than the flat map.
	OldestMajor, OldestMinor = 5, 5
)

// A tile is a picture with a row and a column more than its TileSize, which
// repeat the next tile. Below the colors, it has the heights in the same size.
// Each level shows LevelFactor times as much as the one before. On the first,
// a pixel is a block.
const (
	TileSize    = 500
	Levels      = 3
	LevelFactor = 5
	// MaxTile is beyond the border of the largest world.
	MaxTile = 60_000
	// MaxTileBytes is more than a tile of random pixels would need.
	MaxTileBytes = 5 << 20
)

// ID is the form of the ids of maps, which are also names of folders.
var ID = regexp.MustCompile(`^[a-z0-9_-]{1,100}$`)
