package plugins

import (
	"craftmatrix/internal/lifecycle"
	"craftmatrix/internal/platform/httpapi"
	"craftmatrix/lobby"
	"craftmatrix/protect"
)

// A protected server has our plugin that lets only operators change its worlds.

func (s *Service) getProtection(q *httpapi.Request) (any, error) {
	x, err := getServer(q.Context(), s.Pool, q.ID())
	if err != nil {
		return nil, err
	}
	r, err := load(q.Context(), s.Pool, *x.VolumeID)
	if err != nil {
		return nil, err
	}
	return obj{"supported": includedPlugins[protect.Project].fits(x.target()), "protected": protects(r.Active), "after_restart": protects(r.base())}, nil
}

func protects(list []item) bool {
	at := find(list, lobby.Source, protect.Project)
	return at >= 0 && list[at].Enabled
}

func (s *Service) updateProtection(q *httpapi.Request) (any, error) {
	var in struct {
		Protected bool `json:"protected"`
		Restart   bool `json:"restart"`
		Warning   *int `json:"warning_seconds"`
	}
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	ctx := q.Context()
	x, err := getServer(ctx, s.Pool, q.ID())
	if err != nil {
		return nil, err
	}
	if err := x.available(); err != nil {
		return nil, err
	}
	r, err := load(ctx, s.Pool, *x.VolumeID)
	if err != nil {
		return nil, err
	}
	own, base := includedPlugins[protect.Project], r.base()
	at := find(base, lobby.Source, protect.Project)
	c := lifecycle.PluginChange{Action: "remove", Source: lobby.Source, ProjectID: protect.Project}
	switch {
	case in.Protected && !own.fits(x.target()):
		return nil, httpapi.Conflict("plugin_incompatible", "Only servers with Paper for Minecraft "+own.oldest+" or newer can be protected")
	case in.Protected && protects(base):
		return nil, httpapi.Conflict("wrong_state", "The server is protected already, or will be after the next restart")
	case in.Protected && at >= 0: // somebody disabled the plugin
		c.Action = "enable"
	case in.Protected:
		c.Action, c.VersionID = "install", own.release.ID
	case at < 0:
		return nil, httpapi.Conflict("wrong_state", "The server is not protected, or will not be after the next restart")
	}
	return s.apply(q, x, r, changeBody{Changes: []lifecycle.PluginChange{c}, Restart: in.Restart, Warning: in.Warning}, false)
}
