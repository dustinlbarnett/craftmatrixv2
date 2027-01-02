package ops

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"time"

	"craftmatrix/internal/agent/core"
	"craftmatrix/internal/platform/s3"

	"golang.org/x/time/rate"
)

const (
	partTries = 6
	// copyChunk is how much is sent or read between two looks at the limit.
	copyChunk = 64 << 10
	// silent is how long a storage may take no data, or send none.
	silent = 2 * time.Minute
)

// download is where a restore gets a backup that is not on this host.
type download struct {
	URL    string          `json:"url"`
	Size   int64           `json:"size_bytes"`
	SHA256 string          `json:"sha256"`
	Info   json.RawMessage `json:"info"`
}

func (o *Ops) planUpload(in request) (*core.Plan, error) {
	if !core.ValidID(in.BackupID) {
		return nil, core.Refusef(400, "invalid_request", "backup_id must be a lower case UUID")
	}
	return &core.Plan{Action: "upload_backup", Steps: []string{"upload"}, Run: func(ctx context.Context, p *core.Progress) (result map[string]any, err error) {
		err = p.Step("upload", func() (string, error) {
			result, err = o.uploadBackup(ctx, in, func(s string) { p.Note("upload", s) })
			if err != nil {
				return "", err
			}
			return size(result["size_bytes"].(int64)), nil
		})
		return result, err
	}}, nil
}

func (o *Ops) uploadBackup(ctx context.Context, in request, note func(string)) (map[string]any, error) {
	missing := core.Failf("backup_missing", "The file of this backup is not on this host any more")
	var info json.RawMessage
	if err := core.ReadJSONFile(o.backupPath(in.BackupID, infoEnd), &info); errors.Is(err, fs.ErrNotExist) {
		return nil, missing
	} else if err != nil {
		return nil, err
	}
	f, err := os.Open(o.backupPath(in.BackupID, archiveEnd))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, missing
	} else if err != nil {
		return nil, err
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil {
		return nil, err
	}
	total := stat.Size()
	if want := (total + in.PartBytes - 1) / max(in.PartBytes, 1); want != int64(len(in.URLs)) {
		return nil, core.Failf("upload_failed", "The backup needs %d parts, and there are links for %d", want, len(in.URLs))
	}
	var limit *rate.Limiter
	if in.LimitMbit != nil {
		perSecond := *in.LimitMbit * 1_000_000 / 8
		limit = rate.NewLimiter(rate.Limit(perSecond), max(perSecond/4, copyChunk))
	}
	tags, sum := make([]string, len(in.URLs)), sha256.New()
	for i, link := range in.URLs {
		at := int64(i) * in.PartBytes
		part := func() *io.SectionReader { return io.NewSectionReader(f, at, min(in.PartBytes, total-at)) }
		if tags[i], err = sendPart(ctx, link, part, limit); err != nil {
			return nil, err
		}
		// It was just read, so this does not go to the disk again.
		if _, err := io.Copy(sum, part()); err != nil {
			return nil, err
		}
		note(size(min(at+in.PartBytes, total)) + " of " + size(total))
	}
	return map[string]any{"size_bytes": total, "sha256": hex.EncodeToString(sum.Sum(nil)), "parts": tags, "info": info}, nil
}

// sendPart returns what the storage calls the part. It tries again for a few
// minutes, because a line can be down for a moment.
func sendPart(ctx context.Context, link string, part func() *io.SectionReader, limit *rate.Limiter) (string, error) {
	for try := 1; ; try++ {
		tag, err := func() (string, error) {
			ctx, alive, stop := watched(ctx)
			defer stop()
			body := part()
			res, err := s3.Send(ctx, "PUT", link, &paced{ctx: ctx, in: body, limit: limit, alive: alive}, body.Size())
			if err != nil {
				return "", errors.Join(err, quiet(ctx))
			}
			res.Body.Close()
			if tag := res.Header.Get("ETag"); tag != "" {
				return tag, nil
			}
			return "", errors.New("the storage did not confirm a part")
		}()
		if err == nil {
			return tag, nil
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if s3.Refused(err) || try == partTries {
			return "", core.Failf("upload_failed", "The copy could not be sent: %v", err)
		}
		if err := pause(ctx, try); err != nil {
			return "", err
		}
	}
}

func pause(ctx context.Context, try int) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(time.Second << try):
		return nil
	}
}

var errSilent = errors.New("no data went through for a while")

// watched returns a context that ends when alive is not called for too long.
func watched(ctx context.Context) (_ context.Context, alive, stop func()) {
	ctx, cancel := context.WithCancelCause(ctx)
	t := time.AfterFunc(silent, func() { cancel(errSilent) })
	return ctx, func() { t.Reset(silent) }, func() { t.Stop(); cancel(nil) }
}

func quiet(ctx context.Context) error {
	if errors.Is(context.Cause(ctx), errSilent) {
		return errSilent
	}
	return nil
}

// paced reads no faster than the limit, which may be nil.
type paced struct {
	ctx   context.Context
	in    io.Reader
	limit *rate.Limiter
	alive func()
}

func (p *paced) Read(b []byte) (int, error) {
	b = b[:min(len(b), copyChunk)]
	n, err := p.in.Read(b)
	if p.limit != nil && n > 0 {
		if e := p.limit.WaitN(p.ctx, n); e != nil {
			return n, e
		}
	}
	p.alive()
	return n, err
}

// fetchBackup downloads a backup into a file that only this restore uses. The
// restore deletes it, and so does the next start of the agent.
func (a *attempt) fetchBackup(ctx context.Context, note func(string)) (string, error) {
	d := a.change.in.Download
	if err := json.Unmarshal(d.Info, &a.backup); err != nil {
		return "", core.Failf("archive_invalid", "What is known about this backup cannot be read: %v", err)
	}
	if err := a.roomFor(ctx, a.backup.Size+d.Size); err != nil {
		return "", err
	}
	f, err := os.OpenFile(a.fetched(), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if err := fetch(ctx, d, f, note); err != nil {
		return "", err
	}
	return size(d.Size), f.Sync()
}

// fetch writes a copy to a file. After an interruption it goes on where it was.
func fetch(ctx context.Context, d *download, f io.Writer, note func(string)) error {
	sum, n := sha256.New(), int64(0)
	for try := 1; ; try++ {
		some, err := fetchFrom(ctx, d, n, io.MultiWriter(f, sum), note)
		if err == nil {
			break
		}
		if n += some; some > 0 {
			try = 1
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if s3.Refused(err) || try == partTries {
			return core.Failf("download_failed", "The copy could not be downloaded: %v", err)
		}
		if err := pause(ctx, try); err != nil {
			return err
		}
	}
	if hex.EncodeToString(sum.Sum(nil)) != d.SHA256 {
		return core.Failf("archive_invalid", "The copy in the storage is not the file that was sent there")
	}
	return nil
}

// fetchFrom writes what follows the first n bytes, and returns how much it was.
func fetchFrom(ctx context.Context, d *download, n int64, to io.Writer, note func(string)) (done int64, err error) {
	ctx, alive, stop := watched(ctx)
	defer stop()
	in, err := s3.Fetch(ctx, d.URL, n)
	if err != nil {
		return 0, errors.Join(err, quiet(ctx))
	}
	defer in.Close()
	last := time.Now()
	for n+done < d.Size {
		some, err := io.CopyN(to, in, min(copyChunk, d.Size-n-done))
		done += some
		if err != nil {
			return done, errors.Join(err, quiet(ctx))
		}
		alive()
		if time.Since(last) > 5*time.Second {
			last = time.Now()
			note(size(n+done) + " of " + size(d.Size))
		}
	}
	return done, nil
}

func (a *attempt) fetched() string {
	return a.backupPath(fmt.Sprintf("%s-%s", a.change.in.BackupID, a.rec.ID), partialEnd)
}
