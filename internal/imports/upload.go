package imports

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"craftmatrix/internal/identity/audit"
	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
)

func (s *Service) create(q *httpapi.Request) (any, error) {
	var in struct {
		HostID     string  `json:"host_id"`
		Content    string  `json:"content"`
		Filename   *string `json:"filename"`
		Size       *int64  `json:"size_bytes"`
		FolderItem *string `json:"folder_item"`
		CurseForge *struct {
			ProjectID string `json:"project_id"`
			VersionID string `json:"version_id"`
		} `json:"curseforge"`
	}
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	ctx := q.Context()
	body := map[string]any{"content": in.Content}
	source, name := "upload", ""
	var project, version *string
	switch {
	case in.CurseForge != nil && in.FolderItem == nil && in.Filename == nil && in.Size == nil && in.Content == "world" && s.Worlds != nil:
		found, size, err := s.Worlds.FindWorld(ctx, in.CurseForge.ProjectID, in.CurseForge.VersionID)
		if err != nil {
			return nil, err
		}
		source, name, in.Size = "curseforge", found, &size
		project, version = &in.CurseForge.ProjectID, &in.CurseForge.VersionID
		body["filename"], body["size_bytes"] = name, size
	case in.CurseForge != nil:
		return nil, httpapi.Invalid("Give curseforge alone, for a world")
	case in.FolderItem != nil && in.Filename == nil && in.Size == nil:
		if source, name = "folder", *in.FolderItem; name == "." || name == ".." {
			return nil, httpapi.Invalid("That is not a name in the import folder")
		}
		body["folder_item"] = name
	case in.FolderItem == nil && in.Filename != nil && in.Size != nil:
		limit := int64(maxServer)
		if in.Content == "world" {
			limit = maxWorld
		}
		if *in.Size > limit {
			return nil, httpapi.Fail(http.StatusRequestEntityTooLarge, "too_large", fmt.Sprintf("The archive may have at most %d GB", limit>>30))
		}
		name = *in.Filename
		body["filename"], body["size_bytes"] = name, *in.Size
	default:
		return nil, httpapi.Invalid("Give filename and size_bytes, or folder_item")
	}
	if len(name) > 255 {
		return nil, httpapi.Invalid("The file name is too long")
	}

	if _, err := s.agent(ctx, in.HostID); err != nil {
		return nil, err
	}
	if strings.HasSuffix(name, ".mcworld") {
		if err := s.knowsBedrock(ctx, in.HostID); err != nil {
			return nil, err
		}
	}
	// The row comes first. If the control plane stops now, its expiry still
	// deletes what the agent has.
	var id string
	err := s.Pool.QueryRow(ctx, `INSERT INTO imports (host_id, content, source, filename, size_bytes, created_by, expires_at, project_id, version_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9) RETURNING id`,
		in.HostID, in.Content, source, name, in.Size, q.User.ID, time.Now().Add(lifetime), project, version).Scan(&id)
	if err != nil {
		return nil, err
	}
	if err := s.call(ctx, in.HostID, "PUT", "/uploads/"+id, body, nil); err != nil {
		// The answer may have been lost, so the agent is asked to delete it too.
		s.discard(context.WithoutCancel(ctx), id)
		return nil, err
	}
	if source == "folder" {
		// Not earlier, or Run could ask the agent for it too soon.
		if _, err := s.Pool.Exec(ctx, `UPDATE imports SET state = 'inspecting' WHERE id = $1 AND state = 'uploading'`, id); err != nil {
			return nil, err
		}
	}
	if err := audit.By(q, audit.Succeeded).On("import", id, name).With("content", in.Content).Write(ctx, s.Pool); err != nil {
		return nil, err
	}
	s.changed(id)
	return get(ctx, s.Pool, id, "")
}

// knowsBedrock refuses a host whose agent may be from before Bedrock worlds.
func (s *Service) knowsBedrock(ctx context.Context, hostID string) error {
	var version *string
	if err := s.Pool.QueryRow(ctx, `SELECT agent_version FROM hosts WHERE id = $1`, hostID).Scan(&version); err != nil {
		return err
	}
	if s.AgentOutdated != nil && s.AgentOutdated(version) {
		return httpapi.Conflict("agent_outdated", "The agent on this host has to be updated before it can import Bedrock worlds. Do that on the host's page")
	}
	return nil
}

// discard marks an import for deletion and tries that at once. If the host is
// offline, Run tries again.
func (s *Service) discard(ctx context.Context, id string) error {
	if _, err := s.Pool.Exec(ctx, `UPDATE imports SET state = 'expired', error_code = NULL, error_message = NULL WHERE id = $1 AND state <> 'consumed'`, id); err != nil {
		return err
	}
	s.changed(id)
	return s.cleanUp(ctx, id)
}

// cleanUp deletes an expired import on its host and then its row.
func (s *Service) cleanUp(ctx context.Context, id string) error {
	r, err := get(ctx, s.Pool, id, "")
	if err != nil || r.State != "expired" {
		return err
	}
	if err := s.call(ctx, r.HostID, "DELETE", "/uploads/"+id, nil, nil); err != nil && !hasCode(err, "not_found") {
		return err
	}
	_, err = s.Pool.Exec(ctx, `DELETE FROM imports WHERE id = $1 AND state = 'expired'`, id)
	return err
}

func (s *Service) cancel(q *httpapi.Request) (any, error) {
	ctx := q.Context()
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		r, err := get(ctx, tx, q.ID(), "FOR UPDATE")
		if err != nil {
			return err
		}
		if r.State == "consumed" {
			return httpapi.Conflict("wrong_state", "The import is already deployed")
		}
		if _, err := tx.Exec(ctx, `UPDATE imports SET state = 'expired', error_code = NULL, error_message = NULL WHERE id = $1`, r.ID); err != nil {
			return err
		}
		return audit.By(q, audit.Succeeded).On("import", r.ID, r.Filename).Write(ctx, tx)
	})
	if err != nil {
		return nil, err
	}
	s.stopFetch(q.ID())
	s.changed(q.ID()) // Run deletes the files
	return nil, nil
}

// view is the agent's Upload.
type view struct {
	Size       *int64          `json:"size_bytes"`
	Received   int64           `json:"received_bytes"`
	State      string          `json:"state"`
	Inspection json.RawMessage `json:"inspection"`
	Error      *problem        `json:"error"`
}

// sync reads what the agent has and stores it. The agent is always right.
func (s *Service) sync(ctx context.Context, r *row) (*row, error) {
	var v view
	err := s.call(ctx, r.HostID, "GET", "/uploads/"+r.ID, nil, &v)
	if hasCode(err, "not_found") {
		v = view{State: "rejected", Received: r.Received, Error: &problem{"not_found", "The host no longer has these files. Import them again"}}
	} else if err != nil {
		return nil, err
	}
	if v.State == r.State && v.Received == r.Received {
		return r, nil
	}
	var code, message *string
	if v.State == "rejected" && v.Error != nil {
		code, message = &v.Error.Code, &v.Error.Message
	}
	if string(v.Inspection) == "null" {
		v.Inspection = nil
	}
	tag, err := s.Pool.Exec(ctx, `UPDATE imports SET state = $2, received_bytes = $3, inspection = $4, error_code = $5, error_message = $6, expires_at = $7
		WHERE id = $1 AND state IN ('uploading', 'inspecting')`, r.ID, v.State, v.Received, v.Inspection, code, message, time.Now().Add(lifetime))
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() > 0 {
		s.Hub.Changed("import", r.ID)
	}
	return get(ctx, s.Pool, r.ID, "")
}

// upload returns an import that takes bytes.
func (s *Service) upload(q *httpapi.Request) (*row, error) {
	q.W.Header().Set("Tus-Resumable", "1.0.0")
	r, err := get(q.Context(), s.Pool, q.ID(), "")
	if err != nil {
		return nil, err
	}
	if r.Source != "upload" || r.State == "expired" || r.State == "rejected" {
		return nil, httpapi.NotFound("upload")
	}
	return r, nil
}

func (s *Service) offset(q *httpapi.Request) error {
	r, err := s.upload(q)
	if err != nil {
		return err
	}
	if r.State == "uploading" {
		if r, err = s.sync(q.Context(), r); err != nil {
			return err
		}
		if r.State == "rejected" {
			return httpapi.NotFound("upload")
		}
	}
	h := q.W.Header()
	h.Set("Upload-Offset", strconv.FormatInt(r.Received, 10))
	h.Set("Upload-Length", strconv.FormatInt(*r.Size, 10))
	q.W.WriteHeader(http.StatusOK)
	return nil
}

// chunk streams the body to the host. Nothing is kept here.
func (s *Service) chunk(q *httpapi.Request) error {
	r, err := s.upload(q)
	if err != nil {
		return err
	}
	at, err := strconv.ParseInt(q.Header.Get("Upload-Offset"), 10, 64)
	if err != nil {
		return httpapi.Invalid("Upload-Offset is not a number")
	}
	if r.State != "uploading" {
		return httpapi.Conflict("offset_mismatch", "The upload is already complete")
	}
	if q.ContentLength > *r.Size-at {
		return httpapi.Fail(http.StatusRequestEntityTooLarge, "too_large", "More bytes than announced")
	}
	ctx, cancel := context.WithCancel(q.Context())
	defer cancel()
	c, err := s.agent(ctx, r.HostID)
	if err != nil {
		return err
	}
	body := httpapi.NewPatient(q, s.Quiet)
	go s.keep(ctx, r.ID, body)
	res, err := c.Send(ctx, "PATCH", "/uploads/"+r.ID, body, http.Header{
		"Content-Type": {"application/offset+octet-stream"}, "Upload-Offset": {strconv.FormatInt(at, 10)}})
	if err != nil {
		return agentError(err)
	}
	res.Body.Close()
	at, err = strconv.ParseInt(res.Header.Get("Upload-Offset"), 10, 64)
	if err != nil || at > *r.Size {
		return httpapi.Fail(http.StatusBadGateway, "internal", "The host gave no valid answer")
	}
	// The bytes are stored, so the browser must hear that even if it is slow.
	if _, err := s.Pool.Exec(context.WithoutCancel(ctx), `UPDATE imports SET received_bytes = $2, expires_at = $3,
		state = CASE WHEN $2 = size_bytes THEN 'inspecting' ELSE state END WHERE id = $1 AND state = 'uploading'`,
		r.ID, at, time.Now().Add(lifetime)); err != nil {
		return err
	}
	s.changed(r.ID)
	q.W.Header().Set("Upload-Offset", strconv.FormatInt(at, 10))
	q.W.WriteHeader(http.StatusNoContent)
	return nil
}

// keep moves the expiry while one long request brings new bytes.
func (s *Service) keep(ctx context.Context, id string, p *httpapi.Patient) {
	t := time.NewTicker(10 * time.Minute)
	defer t.Stop()
	for last := int64(0); ; {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if n := p.Received(); n > last {
				last = n
				s.Pool.Exec(ctx, `UPDATE imports SET expires_at = $2 WHERE id = $1 AND state = 'uploading'`, id, time.Now().Add(lifetime))
			}
		}
	}
}
