// Package licenses holds the notices of the open source software that
// CraftMatrix passes on. See README.md.
package licenses

import _ "embed"

// Go is about the modules inside the API and the agent.
//
//go:embed go.txt
var Go string
