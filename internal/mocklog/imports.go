package mocklog

import (
	"strings"
	"time"
)

var folder = map[string]string{"old-proxy": "directory", "old-survival": "directory", "world.zip": "archive"}

func InFolder(name string) bool { return folder[name] != "" }

// ImportFolder lists what the mock hosts have in their import folder.
func ImportFolder() obj {
	items := []obj{}
	for _, n := range []string{"old-proxy", "old-survival", "world.zip"} {
		items = append(items, obj{"name": n, "kind": folder[n], "modified_at": time.Now().UTC().Format(time.RFC3339)})
	}
	return obj{"path": "/var/lib/craftmatrix/import", "items": items}
}

// BedrockWorld is the version of every Bedrock world.
const BedrockWorld = "1.26.60"

// Inspection is what the agent finds in any upload or folder item.
func Inspection(content, name string, size int64) obj {
	out := obj{"unpacked_bytes": size * 2, "warnings": []string{}, "worlds": []obj{}, "proxy": nil}
	if strings.HasSuffix(name, ".mcworld") {
		out["worlds"] = []obj{{"path": ".", "edition": "bedrock", "minecraft_version": BedrockWorld}}
		return out
	}
	if content != "proxy" {
		out["worlds"] = []obj{{"path": "world", "edition": "java", "minecraft_version": "1.20.4"}}
		return out
	}
	out["proxy"] = obj{
		"backends": []obj{
			{"alias": "Old Lobby", "address": "localhost", "port": 25566},
			{"alias": "skyblock", "address": "192.0.2.11", "port": 25567},
			{"alias": "minigames", "address": "198.51.100.7", "port": 25565},
			{"alias": "vanilla", "address": "192.0.2.11", "port": 25568},
		},
		"landing":         []string{"Old Lobby", "skyblock"},
		"forced_hosts":    []obj{{"domain": "sky.example.com", "aliases": []string{"skyblock"}}},
		"forwarding_mode": "legacy",
	}
	return out
}
