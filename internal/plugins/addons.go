package plugins

import (
	"context"
	"net/url"
	"path"
	"strings"

	"craftmatrix/internal/lifecycle"
	"craftmatrix/internal/platform/httpapi"
)

// Add-ons for Bedrock servers are on CurseForge too, where Bedrock is a game of
// its own. This module finds and downloads them. M3 sends them to the server.
const (
	curseBedrock = "78022"
	curseAddons  = 4984 // a class of that game
)

// addonProblem says why the file cannot be used here.
func addonProblem(r worldRelease) *string {
	switch strings.ToLower(path.Ext(r.FileName)) {
	case ".mcaddon", ".mcpack", ".zip":
	default:
		return new("not_an_addon")
	}
	if r.Size > lifecycle.MaxAddon {
		return new("too_large")
	}
	return nil
}

func (s *Service) searchAddons(q *httpapi.Request) (any, error) {
	return s.searchClass(q, curseAddons, url.Values{"gameId": {curseBedrock}})
}

func (s *Service) listAddonVersions(q *httpapi.Request) (any, error) {
	key, err := s.curseKey(q.Context())
	if err != nil {
		return nil, err
	}
	list, err := s.curseforge.filesOf(q.Context(), key, curseAddons, *q.Query("project_id"))
	if err != nil {
		return nil, err
	}
	return viewFiles(list, addonProblem), nil
}

// FetchAddon downloads a file for M3, which deletes it.
func (s *Service) FetchAddon(ctx context.Context, projectID, versionID string) (file, name string, err error) {
	key, err := s.curseKey(ctx)
	if err != nil {
		return "", "", err
	}
	r, err := s.curseforge.fileOf(ctx, key, curseAddons, projectID, versionID)
	if err != nil {
		return "", "", err
	}
	switch why := addonProblem(r); {
	case why != nil && *why == "too_large":
		return "", "", tooLarge(lifecycle.MaxAddon)
	case why != nil:
		return "", "", httpapi.Conflict("archive_invalid", "This file is neither a .mcaddon nor a .mcpack nor a .zip")
	case r.ManualURL != "":
		return "", "", httpapi.Conflict("plugin_manual_download", "The author of this add-on only allows downloads on CurseForge. Download it there, and then upload the file")
	}
	got, err := s.files.download(ctx, s.packFiles["curseforge"], key, r.release, lifecycle.MaxAddon)
	return got.path, r.FileName, err
}
