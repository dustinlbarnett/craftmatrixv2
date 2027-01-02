package plugins

import (
	"errors"
	"slices"
)

// What players need in their own game before they can join a server that has
// something, or before they see it.
const (
	needNothing  = "nothing"
	needOptional = "optional" // it works without, but they get more with it
	needRequired = "required"
	needUnknown  = "unknown" // the source does not say
)

// players says what they have to install. Loaders are the names of programs
// that load it into the game, if the source tells.
type players struct {
	Needs   string
	Loaders []string
}

// errNoPlayers says that a source cannot tell what players need.
var errNoPlayers = errors.New("the source does not say what players need")

// usual is what holds for a kind of content if a source does not say more.
func usual(kind string) string {
	switch kind {
	case anyMod:
		return needUnknown
	case "modpack", "server", shader, "customization", "mod_addon":
		return needRequired
	}
	return needNothing
}

func (p project) players(kind string) obj {
	needs, loaders := p.Players.Needs, p.Players.Loaders
	if needs == "" {
		needs = usual(kind)
	}
	if loaders == nil || needs == needNothing {
		loaders = []string{}
	}
	return obj{"needs": needs, "loaders": loaders}
}

// matches reports whether a result is what a search for certain needs wants.
// Where nothing is known, players may have to install it.
func (p project) matches(kind, wanted string) bool {
	needs := p.players(kind)["needs"]
	free := needs == needNothing || needs == needOptional
	return wanted == "" || (wanted == needNothing) == free
}

// The environments of Modrinth, by whether players need the project too.
// Projects can have several, because a mod can change with its versions.
var (
	forServer = []string{"server_only", "dedicated_server_only", "client_or_server", "server_only_client_optional", "client_or_server_prefers_both"}
	forBoth   = []string{"client_and_server", "client_only_server_optional", "client_only"}
	loaderTag = [][2]string{{"fabric", "Fabric"}, {"forge", "Forge"}, {"neoforge", "NeoForge"}}
	shaderTag = [][2]string{{"iris", "Iris"}, {"optifine", "OptiFine"}, {"canvas", "Canvas"}}
)

// playersOf reads what Modrinth knows about a project. Its tags hold both
// loaders and categories.
func playersOf(kind string, environments, tags []string) players {
	has := func(all []string) bool {
		return slices.ContainsFunc(environments, func(e string) bool { return slices.Contains(all, e) })
	}
	named := func(all [][2]string) (out []string) {
		for _, l := range all {
			if slices.Contains(tags, l[0]) {
				out = append(out, l[1])
			}
		}
		return out
	}
	free := func() string {
		if has(forServer[3:]) {
			return needOptional
		}
		return needNothing
	}
	switch kind {
	case anyMod, "modpack":
		p := players{needUnknown, named(loaderTag)}
		if has(forBoth) {
			p.Needs = needRequired
		} else if has(forServer) {
			p.Needs = free()
		}
		return p
	case anyPlugin:
		// The same project is often a mod for other servers. There it can be
		// different, so what works without the players counts.
		if has(forServer) || !has(forBoth) {
			return players{Needs: free()}
		}
		return players{Needs: needRequired, Loaders: named(loaderTag)}
	case resourcePack:
		if slices.Contains(tags, "modded") {
			return players{Needs: needOptional}
		}
	case shader:
		p := players{needRequired, named(shaderTag)}
		if len(p.Loaders) == 0 && slices.Contains(tags, "vanilla") {
			p.Needs = needNothing
		}
		return p
	}
	return players{}
}

// playersFacets narrow a search of Modrinth down.
func playersFacets(wanted string) (out [][]string) {
	any := func(list ...string) (f []string) {
		for _, e := range list {
			f = append(f, "environment:"+e)
		}
		return f
	}
	switch wanted {
	case needNothing:
		out = append(out, any(forServer...))
		for _, e := range forBoth {
			out = append(out, []string{"environment!=" + e})
		}
	case needRequired:
		out = append(out, any(append(slices.Clone(forBoth), "unknown")...))
	}
	return out
}
