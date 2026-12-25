package observe

import (
	"archive/tar"
	"context"
	"errors"
	"io"
	"log/slog"
	"path"
	"strings"
	"time"

	"craftmatrix/internal/observe/logstore"
)

const (
	crashDir  = "/data/crash-reports"
	crashMark = "crash:"    // plus the file name: already stored
	dirMark   = "crashdir"  // when the folder last changed
	sinceMark = "firstseen" // older reports came with an import
	maxCrash  = 2 << 20
)

// crashes copies new crash reports into the log.
func (c *capture) crashes(ctx context.Context, instance, id string, running bool) {
	if err := c.copyCrashes(ctx, instance, id, running); err != nil && ctx.Err() == nil && !errors.Is(err, logstore.ErrPaused) {
		slog.Warn("crash reports could not be read", "instance", instance, "error", err)
	}
}

func (c *capture) copyCrashes(ctx context.Context, instance, id string, running bool) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	set := c.store.Set(instance)
	since, err := time.Parse(time.RFC3339, set.Mark(sinceMark))
	if err != nil {
		d, err := c.engine.inspect(ctx, id)
		if errors.Is(err, errNotFound) {
			return nil
		} else if err != nil {
			return err
		}
		since = d.Created.Truncate(time.Second)
		set.SetMarks(map[string]string{sinceMark: since.UTC().Format(time.RFC3339)})
	}
	changed, err := c.engine.modified(ctx, id, crashDir)
	if errors.Is(err, errNotFound) {
		return nil // no crash yet, or a proxy
	}
	if err != nil || changed == set.Mark(dirMark) {
		return err
	}
	body, err := c.engine.archive(ctx, id, crashDir)
	if err != nil {
		return err
	}
	defer body.Close()
	here, complete := map[string]bool{}, true
	in := tar.NewReader(body)
	for {
		h, err := in.Next()
		if err == io.EOF {
			break
		} else if err != nil {
			return err
		}
		name := path.Base(h.Name)
		if h.Typeflag != tar.TypeReg || path.Ext(name) != ".txt" || h.ModTime.Before(since) {
			continue
		}
		here[crashMark+name] = true
		if set.Mark(crashMark+name) != "" {
			continue
		}
		if running && time.Since(h.ModTime) < 3*time.Second {
			complete = false // it may still be written
			continue
		}
		b, err := io.ReadAll(io.LimitReader(in, maxCrash))
		if err != nil {
			return err
		}
		lines := []logstore.Line{{Time: h.ModTime, Stream: logstore.CrashReport, Text: "Crash report " + name}}
		for text := range strings.Lines(string(b)) {
			lines = append(lines, logstore.Line{Time: h.ModTime, Stream: logstore.CrashReport, Text: strings.TrimRight(text, "\r\n")})
		}
		if h.Size > maxCrash {
			lines = append(lines, logstore.Line{Time: h.ModTime, Stream: logstore.CrashReport, Text: "The rest of this report is only in its file, because it is very long"})
		}
		if err := set.Append(lines, map[string]string{crashMark + name: "1"}); err != nil {
			return err
		}
	}
	marks := map[string]string{}
	for k := range set.Marks(crashMark) {
		if !here[k] {
			marks[k] = "" // the file was deleted
		}
	}
	if complete {
		marks[dirMark] = changed
	}
	set.SetMarks(marks)
	return nil
}
