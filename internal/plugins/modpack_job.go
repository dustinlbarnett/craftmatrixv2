package plugins

import (
	"archive/zip"
	"context"
	"encoding/hex"
	"errors"
	"hash"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"craftmatrix/internal/jobs"
	"craftmatrix/internal/lifecycle"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
)

var _ lifecycle.Modpacks = (*Service)(nil)

// packDownloads is how many files of a pack are on their way at once.
const packDownloads = 4

// Prepare sends everything of a modpack to the host.
func (s *Service) Prepare(ctx context.Context, j jobs.Job, note func(string)) error {
	x, err := loadPack(ctx, s.Pool, *j.VolumeID)
	if err != nil || x == nil || x.Files != nil {
		return err
	}
	note("Reading the modpack")
	return diskError(s.prepare(ctx, j, x, note))
}

func diskError(err error) error {
	var disk *os.PathError
	if errors.As(err, &disk) {
		return httpapi.Conflict("insufficient_capacity", "The control plane could not store a file of the modpack: "+disk.Err.Error())
	}
	return err
}

// sendBundle sends the pack's own files to a host, and returns their hash.
func (s *Service) sendBundle(ctx context.Context, hostID, source string, p *pack) (string, error) {
	key, err := s.packKey(ctx, source)
	if err != nil {
		return "", err
	}
	extra := map[string]string{}
	defer func() {
		for _, path := range extra {
			os.Remove(path)
		}
	}()
	for name, r := range p.extra {
		if err := patiently(ctx, func() error {
			got, err := s.files.download(ctx, s.packFiles[source], key, r, maxPackMod)
			if err == nil {
				extra[name] = got.path
			}
			return err
		}); err != nil {
			return "", err
		}
	}
	files, err := p.bundle(s.files, extra)
	if err != nil {
		return "", err
	}
	defer files.drop()
	return files.sha256, patiently(ctx, func() error { return s.sendTo(ctx, hostID, "/pack-files/"+files.sha256, files.path) })
}

// packKey is the key for the site of a pack. An upload has everything inside.
func (s *Service) packKey(ctx context.Context, source string) (string, error) {
	if source == uploaded {
		return "", nil
	}
	all, err := s.access(ctx, s.Pool)
	if err != nil {
		return "", err
	}
	return s.open(all[source])
}

// deliverPack sends the chosen mods and the other files of a pack to a host. It
// returns the mods, and the hash of the files. before is what the server has of
// the pack already.
func (s *Service) deliverPack(ctx context.Context, hostID string, x *installed, before []item, note func(string)) ([]item, string, error) {
	var p *pack
	err := patiently(ctx, func() (err error) {
		p, err = s.readPack(ctx, x.Source, x.ProjectID, x.VersionID, x.Choices.Target)
		return err
	})
	if err != nil {
		return nil, "", err
	}
	defer p.drop()
	p.keep(before)
	key, err := s.packKey(ctx, x.Source)
	if err != nil {
		return nil, "", err
	}
	w := s.packFiles[x.Source]
	// This goes first, because an old agent does not know it.
	files, err := s.sendBundle(ctx, hostID, x.Source, p)
	if err != nil {
		return nil, "", err
	}

	mods := slices.DeleteFunc(p.mods, func(m packMod) bool { return !slices.Contains(x.Choices.Mods, m.ref()) })
	if len(mods) != len(x.Choices.Mods) {
		return nil, "", httpapi.Conflict("conflict", "The source now describes this pack differently. Look at it again and start over")
	}
	z, err := zip.OpenReader(p.path)
	if err != nil {
		return nil, "", err
	}
	defer z.Close()
	work, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	var wg sync.WaitGroup
	next, done := make(chan int), make(chan struct{}, len(mods))
	for range packDownloads {
		wg.Go(func() {
			for n := range next {
				if err := patiently(work, func() error { return s.sendPackMod(work, hostID, w, key, &z.Reader, &mods[n], x.Choices.Uploads) }); err != nil {
					stop(err)
					return
				}
				done <- struct{}{}
			}
		})
	}
	wg.Go(func() {
		defer close(next)
		for n := range mods {
			select {
			case next <- n:
			case <-work.Done():
				return
			}
		}
	})
	note(countText(0, len(mods), "mods"))
	for n, told := 0, time.Now(); n < len(mods) && work.Err() == nil; {
		select {
		case <-done:
			if n++; n == len(mods) || time.Since(told) > time.Second {
				note(countText(n, len(mods), "mods"))
				told = time.Now()
			}
		case <-work.Done():
		}
	}
	wg.Wait()
	if err := context.Cause(work); err != nil {
		return nil, "", err
	}

	list := []item{}
	now := time.Now().UTC().Truncate(time.Microsecond)
	for _, m := range mods {
		if !m.kept {
			m.InstalledBy, m.InstalledAt = x.By, now
		}
		list = append(list, m.item)
	}
	return list, files, nil
}

func (s *Service) prepare(ctx context.Context, j jobs.Job, x *installed, note func(string)) error {
	list, files, err := s.deliverPack(ctx, j.HostID, x, nil, note)
	if err != nil {
		return err
	}
	return s.write(ctx, func(tx pgx.Tx) error {
		r, err := load(ctx, tx, *j.VolumeID)
		if err != nil {
			return err
		}
		var software string
		if err := tx.QueryRow(ctx, `SELECT software FROM instances WHERE id = $1`, j.InstanceID).Scan(&software); err != nil {
			return err
		}
		r.Staged, r.State, r.Applied = withForwarding(list, r.Staged, forwardingMods[software]), "staged", r.Revision
		if err := r.store(ctx, tx, *j.VolumeID); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE volume_modpacks SET files_sha256 = $2 WHERE volume_id = $1`, *j.VolumeID, files)
		return err
	})
}

// withForwarding adds what the platform needs behind a proxy to the mods of a
// pack. What the pack has already, such as Fabric API, stays as it is.
func withForwarding(list, added []item, project string) []item {
	at := find(added, "modrinth", project)
	if at < 0 {
		return list
	}
	have, mods := newKnown(list, nil), []item{added[at]}
	for _, i := range added {
		if i.ProjectID != project && !have.has(i.Source, i.ProjectID, i.name()) {
			mods = append(mods, i)
		}
	}
	list, _ = withMod(list, mods)
	return list
}

// sendPackMod sends one mod to the host and fills in its hash.
func (s *Service) sendPackMod(ctx context.Context, hostID string, w *web, key string, z *zip.Reader, m *packMod, uploads map[string]string) error {
	var path string
	switch {
	case m.kept:
		return nil
	case m.inside != "":
		f, err := z.Open(strings.ReplaceAll(m.inside, `\`, "/"))
		if err != nil {
			return damaged(m.FileName + " is damaged")
		}
		got, err := s.files.receive(f, nil, maxPackMod)
		f.Close()
		if err != nil {
			return err
		}
		defer got.drop()
		path, m.SHA256, m.Size = got.path, got.sha256, got.size
	case m.from.ManualURL != "":
		sha := uploads[m.ref()]
		path = s.files.mod(sha)
		info, err := os.Stat(path)
		if err != nil {
			return httpapi.Fail(404, "not_found", "The uploaded file for "+m.label()+" is gone. Uploads are kept for 24 hours")
		}
		m.SHA256, m.Size = sha, info.Size()
	default:
		got, err := s.files.download(ctx, w, key, m.from, maxPackMod)
		if err != nil {
			return err
		}
		defer got.drop()
		path, m.SHA256, m.Size = got.path, got.sha256, got.size
	}
	if m.Source == "manual" {
		m.VersionID = m.SHA256
	}
	return s.send(ctx, hostID, m.SHA256, path)
}

// patiently tries again when a site or the host has a bad moment. With
// hundreds of files, that is likely to happen once.
func patiently(ctx context.Context, f func() error) error {
	for try := 1; ; try++ {
		err := f()
		var e *httpapi.Error
		if err == nil || try == 4 || !errors.As(err, &e) {
			return err
		}
		wait := time.Duration(try*try) * retryAfter
		switch e.Code {
		case "rate_limited":
			wait = min(max(wait, e.RetryAfter), 2*time.Minute)
		case "source_unavailable", "host_offline":
		default:
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
}

// retryAfter is the first pause. Tests make it shorter.
var retryAfter = 2 * time.Second

// Files is the archive that Prepare has sent to the host.
func (s *Service) Files(ctx context.Context, q db.Querier, volumeID string) (string, error) {
	x, err := loadPack(ctx, q, volumeID)
	if err != nil || x == nil {
		return "", err
	}
	if x.Files == nil {
		return "", errors.New("the files of the modpack were not sent")
	}
	return *x.Files, nil
}

func sameHash(h hash.Hash, want string) bool {
	return strings.EqualFold(hex.EncodeToString(h.Sum(nil)), want)
}
