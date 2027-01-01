package lifecycle

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"sync/atomic"
	"time"

	"craftmatrix/internal/hosts/agentapi"
	"craftmatrix/internal/jobs"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/httpapi"
)

// The hosts of a server that moves do not know each other's agents, and may not
// even reach each other. So the control plane reads a backup from one agent and
// writes it to the other at the same time, without keeping any of it.

const (
	// sendTries is how often a transfer may break off in a row without a
	// single byte having arrived.
	sendTries = 10
	// sendStalls is how long a connection may bring nothing before it counts as
	// broken. The host may have to write a lot to its disk in between.
	sendStalls = 2 * time.Minute
)

// stored reports whether any host can get the backup from a storage.
func (b backup) stored() bool { return b.Copy != nil && b.Copy.State == "ready" }

// canCarry refuses a transfer that cannot work.
func (s *Service) canCarry(ctx context.Context, q db.Querier, from, to string) error {
	var online bool
	if err := q.QueryRow(ctx, `SELECT status = 'online' AND removed_at IS NULL FROM hosts WHERE id = $1`, from).Scan(&online); err != nil {
		return err
	}
	if !online {
		return httpapi.Conflict("host_offline", "The host that has the files is not reachable")
	}
	if err := s.requireAgent(ctx, q, from, "send a server to another host"); err != nil {
		return err
	}
	return s.requireAgent(ctx, q, to, "receive a server from another host")
}

func (s *Service) prepareRestore(ctx context.Context, j jobs.Job, note func(string)) error {
	p, err := decode[params](j.Params)
	if err != nil {
		return err
	}
	b, err := one[backup](ctx, s.Pool, "backup", selectBackups+` WHERE b.id = $1`, p.BackupID)
	if err != nil || b.stored() {
		return err // a host gets it from the storage by itself
	}
	return s.bringBackup(ctx, b.ID, j.HostID, note)
}

// bringBackup makes sure that a host has the file of a backup. It goes on where
// an earlier call stopped.
func (s *Service) bringBackup(ctx context.Context, id, to string, note func(string)) error {
	var from string
	var onHost bool
	err := s.Pool.QueryRow(ctx, `SELECT host_id, on_host FROM backups WHERE id = $1`, id).Scan(&from, &onHost)
	if db.NotFound(err) {
		return httpapi.NotFound("backup")
	}
	if err != nil || from == to {
		return err
	}
	if !onHost {
		return httpapi.Conflict("backup_missing", "The host no longer has this backup")
	}
	var at int64
	wait := s.SendAgain
	for tries := 0; ; tries++ {
		now, done, err := s.sendBackup(ctx, id, from, to, note)
		if done || ctx.Err() != nil {
			return ctx.Err()
		}
		if refused := final(err); refused != nil {
			return refused
		}
		if now > at {
			at, tries, wait = now, 0, s.SendAgain
		}
		if tries >= sendTries {
			s.forgetSent(ctx, id, to)
			return httpapi.Conflict("download_failed", fmt.Sprintf("The files could not be sent to the other host: %v", err))
		}
		slog.Warn("sending a backup to another host broke off. The next try follows", "backup", id, "at", now, "error", err)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
		wait = min(2*wait, time.Minute)
	}
}

// final is the refusal that another try does not change, if err is one.
func final(err error) error {
	var refused *agentapi.Error
	if !errors.As(err, &refused) {
		return nil
	}
	code := map[string]string{"not_enough_disk": "not_enough_disk", "not_found": "backup_missing", "invalid_request": "download_failed", "too_large": "download_failed"}[refused.Code]
	if code == "" {
		return nil
	}
	return httpapi.Conflict(code, refused.Message)
}

// forgetSent frees the space of a transfer that is given up. If the host cannot
// do it now, its agent does so later by itself.
func (s *Service) forgetSent(ctx context.Context, id, to string) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if c, err := s.client(ctx, to); err == nil {
		_ = c.Call(ctx, "DELETE", "/backups/"+id, nil, nil)
	}
}

// moved counts what has passed.
type moved struct {
	io.Reader
	n atomic.Int64
}

func (m *moved) Read(p []byte) (int, error) {
	n, err := m.Reader.Read(p)
	m.n.Add(int64(n))
	return n, err
}

// sendBackup sends what the other host does not have yet over one connection.
// at is how much it had before.
func (s *Service) sendBackup(ctx context.Context, id, from, to string, note func(string)) (at int64, done bool, err error) {
	source, err := s.client(ctx, from)
	if err != nil {
		return 0, false, err
	}
	target, err := s.client(ctx, to)
	if err != nil {
		return 0, false, err
	}
	var file struct {
		Size int64           `json:"size_bytes"`
		Info json.RawMessage `json:"info"`
	}
	var received struct {
		Bytes int64 `json:"received_bytes"`
	}
	path := "/backups/" + id
	ask, cancelAsk := context.WithTimeout(ctx, 30*time.Second)
	defer cancelAsk()
	if err := source.Call(ask, "GET", path, nil, &file); err != nil {
		return 0, false, err
	}
	if err := target.Call(ask, "PUT", path, file, &received); err != nil {
		return 0, false, err
	}
	at = received.Bytes
	progress := func(n int64) { note(amount(n) + " of " + amount(file.Size)) }
	progress(at)
	if at >= file.Size {
		return at, true, nil
	}

	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	res, err := source.Send(ctx, "GET", path+"/content", nil, http.Header{"Range": {fmt.Sprintf("bytes=%d-", at)}})
	if err != nil {
		return at, false, err
	}
	defer res.Body.Close()
	if at > 0 && res.StatusCode != http.StatusPartialContent {
		if _, err := io.CopyN(io.Discard, res.Body, at); err != nil {
			return at, false, err
		}
	}
	body := &moved{Reader: res.Body}
	watched := make(chan struct{})
	defer close(watched)
	go func() {
		t := time.NewTicker(3 * time.Second)
		defer t.Stop()
		last, since := int64(0), time.Now()
		for {
			select {
			case <-watched:
				return
			case <-t.C:
			}
			if n := body.n.Load(); n != last {
				last, since = n, time.Now()
				progress(at + n)
			} else if time.Since(since) > sendStalls {
				cancel(errors.New("nothing has arrived for some time"))
				return
			}
		}
	}()
	sent, err := target.Send(ctx, "PATCH", path+"/content", body, http.Header{
		"Content-Type": {"application/offset+octet-stream"}, "Upload-Offset": {strconv.FormatInt(at, 10)}})
	if err != nil {
		if why := context.Cause(ctx); why != nil {
			err = why
		}
		return at, false, err
	}
	sent.Body.Close()
	if sent.Header.Get("Upload-Offset") != strconv.FormatInt(file.Size, 10) {
		return at, false, errors.New("the end of the file is missing")
	}
	progress(file.Size)
	return at, true, nil
}

func amount(bytes int64) string {
	if bytes < 1<<30 {
		return fmt.Sprintf("%d MB", (bytes+1<<20-1)>>20)
	}
	return fmt.Sprintf("%.1f GB", float64(bytes)/(1<<30))
}
