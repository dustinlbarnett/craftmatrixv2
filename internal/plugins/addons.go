package plugins

import (
	"context"
	"errors"
	"net/url"
	"os"
	"path"
	"strings"
	"time"

	"craftmatrix/internal/agent/ops/addon"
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
	return s.searchKind(q, "addon", url.Values{})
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
func (s *Service) FetchAddon(ctx context.Context, from lifecycle.AddonDownload) (file, name string, err error) {
	got, name, err := s.fetchFrom(ctx, from)
	return got.path, name, err
}

func (s *Service) fetchFrom(ctx context.Context, from lifecycle.AddonDownload) (received, string, error) {
	if from.URL != "" {
		return s.fetchLink(ctx, from.URL)
	}
	return s.fetchAddon(ctx, from.ProjectID, from.VersionID)
}

func (s *Service) fetchAddon(ctx context.Context, projectID, versionID string) (got received, name string, err error) {
	key, err := s.curseKey(ctx)
	if err != nil {
		return got, "", err
	}
	r, err := s.curseforge.fileOf(ctx, key, curseAddons, projectID, versionID)
	if err != nil {
		return got, "", err
	}
	switch why := addonProblem(r); {
	case why != nil && *why == "too_large":
		return got, "", tooLarge(lifecycle.MaxAddon)
	case why != nil:
		return got, "", httpapi.Conflict("archive_invalid", "This file is neither a .mcaddon nor a .mcpack nor a .zip")
	case r.ManualURL != "":
		return got, "", httpapi.Conflict("plugin_manual_download", "The author of this add-on only allows downloads on CurseForge. Download it there, and then upload the file")
	}
	got, err = s.files.download(ctx, s.packFiles["curseforge"], key, r.release, lifecycle.MaxAddon)
	return got, r.FileName, err
}

func (s *Service) uploadAddonFile(q *httpapi.Request) (any, error) {
	got, err := s.files.uploaded(q.Body, nil, lifecycle.MaxAddon)
	if err != nil {
		return nil, err
	}
	return s.keepAddon(got, *q.Query("file_name"))
}

func (s *Service) fetchAddonFile(q *httpapi.Request) (any, error) {
	var in lifecycle.AddonDownload
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	got, name, err := s.fetchFrom(q.Context(), in)
	if err != nil {
		return nil, err
	}
	return s.keepAddon(got, name)
}

// keepAddon reads a file for a new server, so that a wrong one is refused
// before there is a server. It takes the file over.
func (s *Service) keepAddon(got received, name string) (any, error) {
	defer got.drop()
	a, err := addon.Open(got.path, s.files.dir) // /tmp is in memory
	if e := addon.Invalid(""); errors.As(err, &e) {
		return nil, httpapi.Conflict("archive_invalid", string(e))
	}
	if err != nil {
		return nil, err
	}
	defer a.Close()
	main := a.Main()
	if err := os.Rename(got.path, s.files.addon(got.sha256)); err != nil {
		return nil, err
	}
	title := main.Name
	if title == "" {
		title = strings.TrimSuffix(name, path.Ext(name))
	}
	return obj{"sha256": got.sha256, "file_name": name, "size_bytes": got.size, "name": title, "version": addon.VersionText(main.Version), "needs_beta_apis": a.NeedsBeta()}, nil
}

// CheckAddons makes sure that the files are there, and keeps them another day.
func (s *Service) CheckAddons(files []lifecycle.AddonFile) error {
	now := time.Now()
	for _, f := range files {
		if err := os.Chtimes(s.files.addon(f.SHA256), now, now); err != nil {
			return httpapi.Conflict("wrong_state", f.FileName+" is no longer here, because files are only kept for a day. Choose it again")
		}
	}
	return nil
}

func (s *Service) SendAddons(ctx context.Context, hostID string, files []lifecycle.AddonFile) error {
	for _, f := range files {
		if err := patiently(ctx, func() error { return s.sendTo(ctx, hostID, "/addon-files/"+f.SHA256, s.files.addon(f.SHA256)) }); err != nil {
			return err
		}
	}
	return nil
}
