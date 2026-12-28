package mocklog

import (
	"errors"
	"io"
	"os"
	"slices"
	"strings"

	"craftmatrix/internal/agent/ops/addon"
)

// Addons are the add-ons of a mock Bedrock server. The files are read as the
// real agent does it, but only their description is kept.
type Addons struct {
	items []map[string]any
	beta  string
	stale bool // the running server does not have the last change
}

func (a *Addons) View() map[string]any {
	items := slices.Clone(a.items)
	slices.SortFunc(items, func(x, y map[string]any) int { return strings.Compare(x["name"].(string), y["name"].(string)) })
	if items == nil {
		items = []map[string]any{}
	}
	beta := a.beta
	if beta == "" {
		beta = "off"
	}
	return map[string]any{"items": items, "beta_apis": beta, "restart_needed": a.stale}
}

// Started is called when the server starts.
func (a *Addons) Started() {
	a.stale = false
	if a.beta == "waiting" {
		a.beta = "on"
	}
}

func (a *Addons) TurnOnBeta(running bool) {
	if a.beta == "" {
		a.beta, a.stale = "waiting", running
	}
}

// Add reads an uploaded file. The error is an addon.Invalid if it is no add-on.
func (a *Addons) Add(name string, body io.Reader, running bool) error {
	f, err := os.CreateTemp("", "mock-addon-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = io.Copy(f, body)
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	in, err := addon.Open(f.Name(), "")
	if err != nil {
		return err
	}
	defer in.Close()
	main, packs, beta := in.Packs[0], []map[string]any{}, false
	for _, p := range in.Packs {
		if p.Kind == addon.Behavior && main.Kind != addon.Behavior {
			main = p
		}
		beta = beta || p.Beta
		packs = append(packs, map[string]any{"id": p.ID, "name": p.Name, "type": p.Kind, "version": addon.VersionText(p.Version)})
	}
	item := map[string]any{"id": in.Packs[0].ID, "name": main.Name, "description": main.Description, "version": addon.VersionText(main.Version), "file_name": name,
		"enabled": true, "packs": packs, "needs_beta_apis": beta, "missing_packs": 0}
	if old := a.find(item["id"].(string)); old != nil {
		item["enabled"] = old["enabled"]
		a.Remove(item["id"].(string), running)
	}
	a.items, a.stale = append(a.items, item), running
	return nil
}

func (a *Addons) find(id string) map[string]any {
	for _, i := range a.items {
		if i["id"] == id {
			return i
		}
	}
	return nil
}

func (a *Addons) Turn(id string, on, running bool) (found bool) {
	i := a.find(id)
	if i == nil {
		return false
	}
	i["enabled"], a.stale = on, running
	return true
}

func (a *Addons) Remove(id string, running bool) (found bool) {
	n := len(a.items)
	a.items = slices.DeleteFunc(a.items, func(i map[string]any) bool { return i["id"] == id })
	if len(a.items) == n {
		return false
	}
	a.stale = running
	return true
}
