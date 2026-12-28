package imports

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"time"

	"craftmatrix/internal/platform/httpapi"
)

// Worlds finds worlds on CurseForge. Module M9 implements it.
type Worlds interface {
	// FindWorld fails if the file cannot be downloaded or used.
	FindWorld(ctx context.Context, projectID, versionID string) (fileName string, size int64, err error)
	// FetchWorld downloads and checks the file, which the caller deletes.
	FetchWorld(ctx context.Context, projectID, versionID string) (path string, err error)
}

const (
	fetches   = 2        // downloads at a time
	partBytes = 32 << 20 // of a file on its way to the host
	giveUp    = 15 * time.Minute
)

// startFetches begins or continues every download that is not running yet, also
// after a restart of the control plane. The file then starts over, but the host
// keeps what it has.
func (s *Service) startFetches(ctx context.Context) error {
	if s.Worlds == nil {
		return nil
	}
	due, err := query(ctx, s.Pool, `WHERE state = 'uploading' AND source = 'curseforge' ORDER BY created_at`)
	for _, r := range due {
		s.mu.Lock()
		if s.fetching[r.ID] != nil || len(s.fetching) >= fetches {
			s.mu.Unlock()
			continue
		}
		c, cancel := context.WithCancel(ctx)
		s.fetching[r.ID] = cancel
		s.mu.Unlock()
		s.work.Go(func() {
			err := s.fetch(c, r)
			stopped := c.Err() != nil
			cancel()
			if err != nil && !stopped {
				s.reject(ctx, r.ID, err)
			}
			s.mu.Lock()
			delete(s.fetching, r.ID)
			s.mu.Unlock()
			s.changed(r.ID)
		})
	}
	return err
}

// stopFetch ends a download that nobody wants any more.
func (s *Service) stopFetch(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cancel := s.fetching[id]; cancel != nil {
		cancel()
	}
}

// reject keeps the reason, and lets go of what the host has. It deletes that
// itself if it cannot be reached now.
func (s *Service) reject(ctx context.Context, id string, why error) {
	p := problem{"internal", "The world could not be brought to the host"}
	if e := (*httpapi.Error)(nil); errors.As(why, &e) {
		p = problem{e.Code, e.Message}
	} else {
		slog.Error("fetching a world", "import", id, "error", why)
	}
	r, err := get(ctx, s.Pool, id, "")
	if err == nil {
		_, err = s.Pool.Exec(ctx, `UPDATE imports SET state = 'rejected', error_code = $2, error_message = $3, expires_at = $4 WHERE id = $1 AND state = 'uploading'`,
			id, p.Code, p.Message, time.Now().Add(lifetime))
	}
	if err != nil {
		if ctx.Err() == nil {
			slog.Error("rejecting an import", "import", id, "error", err)
		}
		return
	}
	_ = s.call(ctx, r.HostID, "DELETE", "/uploads/"+id, nil, nil) // or when the import expires
}

// fetch downloads a world and sends it to the host in parts, so that people see
// how far it is.
func (s *Service) fetch(ctx context.Context, r *row) error {
	path, err := s.Worlds.FetchWorld(ctx, *r.projectID, *r.versionID)
	if err != nil {
		return err
	}
	defer os.Remove(path)
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil {
		return err
	} else if info.Size() != *r.Size {
		return httpapi.Conflict("download_mismatch", "CurseForge has changed this file. Try again")
	}
	var failing time.Time // since when
	for {
		err := s.sendPart(ctx, r, f)
		if err == errSent {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err == nil {
			failing = time.Time{}
			continue
		}
		if failing.IsZero() {
			failing = time.Now()
		}
		if !hasCode(err, "host_offline") && !hasCode(err, "agent_unreachable") && !hasCode(err, "offset_mismatch") || time.Since(failing) > giveUp {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * s.PollEvery):
		}
	}
}

// errSent says that the host has everything, or that the import is over.
var errSent = errors.New("sent")

// sendPart continues where the host is.
func (s *Service) sendPart(ctx context.Context, r *row, f *os.File) error {
	now, err := get(ctx, s.Pool, r.ID, "")
	if hasCode(err, "not_found") {
		return errSent
	}
	if err != nil {
		return err
	}
	if now.State == "uploading" {
		if now, err = s.sync(ctx, now); err != nil {
			return err
		}
	}
	if now.State != "uploading" {
		return errSent
	}
	at := now.Received
	part := io.NewSectionReader(f, at, min(partBytes, *r.Size-at))
	c, err := s.agent(ctx, r.HostID)
	if err != nil {
		return err
	}
	res, err := c.Send(ctx, "PATCH", "/uploads/"+r.ID, part, http.Header{
		"Content-Type": {"application/offset+octet-stream"}, "Upload-Offset": {strconv.FormatInt(at, 10)}})
	if err != nil {
		return agentError(err)
	}
	res.Body.Close()
	return nil // the next call asks the host how much it has
}
