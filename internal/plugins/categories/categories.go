// Package categories knows every kind of content that Hangar, Modrinth and
// CurseForge have for Minecraft, and the categories of each kind. Categories
// that mean the same on several sites are one here.
//
// The lists are part of the program, because CurseForge only gives its own to
// whoever has a key and does not allow saving the answer. TestLiveCategories
// tells when Hangar or Modrinth has a new one.
package categories

import (
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// Category is one choice of a filter.
type Category struct {
	ID, Name string
	Group    string // empty for most
	slugs    map[string][]string
}

// Slugs are what a site calls it. There are none if the site has nothing like it.
func (c Category) Slugs(source string) []string { return c.slugs[source] }

// Sources are the sites that have it.
func (c Category) Sources() []string {
	return slices.DeleteFunc([]string{"hangar", "modrinth", "curseforge"}, func(s string) bool { return len(c.slugs[s]) == 0 })
}

// Class is what CurseForge calls a kind of content.
type Class struct {
	Bedrock bool // which is a game of its own there
	Slug    string
}

// kind is a kind of content. Each line of list is "name | Hangar | Modrinth |
// CurseForge", or the name of a group for the lines after it.
type kind struct {
	class Class
	list  string
	all   []Category
}

var notInID = regexp.MustCompile(`[^a-z0-9]+`)

func init() {
	for _, k := range kinds {
		group := ""
		for line := range strings.Lines(k.list) {
			part := strings.Split(line, "|")
			name := strings.TrimSpace(part[0])
			if len(part) == 1 {
				if name != "" {
					group = name
				}
				continue
			}
			c := Category{ID: strings.Trim(notInID.ReplaceAllString(strings.ToLower(name), "-"), "-"), Name: name, Group: group, slugs: map[string][]string{}}
			for i, source := range []string{"hangar", "modrinth", "curseforge"} {
				c.slugs[source] = strings.Fields(part[i+1])
			}
			k.all = append(k.all, c)
		}
	}
}

// Of returns the categories of a kind of content, in the order to show them.
func Of(name string) []Category {
	if k := kinds[name]; k != nil {
		return k.all
	}
	return nil
}

// Find returns one category of a kind.
func Find(name, id string) (Category, bool) {
	all := Of(name)
	i := slices.IndexFunc(all, func(c Category) bool { return c.ID == id })
	if i < 0 {
		return Category{}, false
	}
	return all[i], true
}

// ClassOf returns where CurseForge has a kind. It has no servers.
func ClassOf(name string) (Class, bool) {
	k := kinds[name]
	if k == nil || k.class.Slug == "" {
		return Class{}, false
	}
	return k.class, true
}

// CurseForgeURL is the page on CurseForge with a category, or empty if there is none.
func (c Category) CurseForgeURL(name string) string {
	class, ok := ClassOf(name)
	slugs := c.Slugs("curseforge")
	if !ok || len(slugs) == 0 {
		return ""
	}
	game := "minecraft"
	if class.Bedrock {
		game = "minecraft-bedrock"
	}
	return "https://www.curseforge.com/" + game + "/search?" + url.Values{"class": {class.Slug}, "categories": slugs[:1]}.Encode()
}

// mcpedl is where MCPEDL has the kinds for Bedrock. It belongs to the owner of
// CurseForge, gets its new projects from there, and has the same categories
// under the same names, except for lacking. It has no API, and its terms forbid
// programs to read it, so the console only links to it.
var mcpedl = map[string]struct {
	path    string
	lacking []string
}{
	"addon":                 {"addons", []string{"minecraft-addon-maker"}},
	"bedrock_world":         {"maps", nil},
	"bedrock_resource_pack": {"texture-packs", []string{"l-3d-packs", "enhanced-visuals", "gui", "performance", "utility"}},
	"bedrock_script":        {"scripts", nil},
	"bedrock_skin":          {"skins", nil},
}

// MCPEDLURL is the page on MCPEDL with a category, or empty if there is none.
func (c Category) MCPEDLURL(name string) string {
	site, ok := mcpedl[name]
	slugs := c.Slugs("curseforge")
	if !ok || len(slugs) == 0 || slices.Contains(site.lacking, slugs[0]) {
		return ""
	}
	path := site.path
	if name == "addon" && c.Group != "" { // these belong to another category there
		path += "/" + strings.ReplaceAll(strings.ToLower(c.Group), " ", "-")
	}
	return "https://mcpedl.com/" + path + "/" + slugs[0] + "/"
}
