package lifecycle

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"craftmatrix/internal/hosts/agentapi"
	"craftmatrix/internal/identity/audit"
	"craftmatrix/internal/jobs"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
)

// A person can look into a backup and bring back only some files, or what one
// player had. The host knows what is in a backup. Its list is stored here once
// somebody has looked, because it never changes.

const (
	// contentsTime is how long a host may read an older backup for its list.
	contentsTime = 10 * time.Minute
	maxContents  = 128 << 20
	maxListed    = 5000

	// From this version on, a world has its dimensions and players elsewhere.
	newWorldLayout = "26.1"
)

// contents is the BackupContents schema of the agent.
type contents struct {
	Files []struct {
		Path     string    `json:"path"`
		Type     string    `json:"type"`
		Size     int64     `json:"size_bytes"`
		Modified time.Time `json:"modified_at"`
	} `json:"files"`
	Names []struct {
		UUID string `json:"uuid"`
		Name string `json:"name"`
	} `json:"names"`
	Level string `json:"level_name"`
}

// take is a file or folder that comes back, and where it belongs now.
type take struct {
	Path string `json:"path"`
	To   string `json:"to"`
}

// contents returns what is in a backup.
func (s *Service) contents(ctx context.Context, b backup) (*contents, error) {
	var packed []byte
	if err := s.Pool.QueryRow(ctx, `SELECT contents FROM backups WHERE id = $1`, b.ID).Scan(&packed); db.NotFound(err) {
		return nil, httpapi.NotFound("backup")
	} else if err != nil {
		return nil, err
	}
	var text []byte
	var err error
	if packed == nil {
		text, err = s.fetchContents(ctx, b)
	} else {
		var z *gzip.Reader
		if z, err = gzip.NewReader(bytes.NewReader(packed)); err == nil {
			text, err = io.ReadAll(z)
		}
	}
	if err != nil {
		return nil, err
	}
	out := &contents{}
	return out, json.Unmarshal(text, out)
}

// fetchContents asks the host and stores the answer.
func (s *Service) fetchContents(ctx context.Context, b backup) ([]byte, error) {
	if !b.OnHost {
		return nil, httpapi.Conflict("wrong_state", "This backup is only in "+b.Copy.StorageName+", and it was made before CraftMatrix kept a list of the files in it. You can still restore all of it, or download it")
	}
	if err := s.requireAgent(ctx, s.Pool, b.HostID, "look into a backup"); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, contentsTime)
	defer cancel()
	c, err := s.client(ctx, b.HostID)
	if err != nil {
		return nil, err
	}
	res, err := c.Send(ctx, "GET", "/backups/"+b.ID+"/files", nil, nil)
	if agentapi.HasCode(err, "too_large") {
		return nil, httpapi.Conflict("wrong_state", "This backup has too many files to show them. You can still restore all of it, or download it")
	} else if err != nil {
		return nil, agentError(err)
	}
	defer res.Body.Close()
	text, err := io.ReadAll(io.LimitReader(res.Body, maxContents))
	if err != nil {
		return nil, agentError(err)
	}
	if !json.Valid(text) {
		return nil, errors.New("the list of files in a backup is not complete")
	}
	var packed bytes.Buffer
	z := gzip.NewWriter(&packed)
	_, err = z.Write(text)
	if err = errors.Join(err, z.Close()); err != nil {
		return nil, err
	}
	_, err = s.Pool.Exec(ctx, `UPDATE backups SET contents = $2 WHERE id = $1`, b.ID, packed.Bytes())
	return text, err
}

// keepContents stores the list while the host still has the backup. Without it,
// the backup can only be restored as a whole later.
func (s *Service) keepContents(ctx context.Context, id string) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	b, err := one[backup](ctx, s.Pool, "backup", selectBackups+` WHERE b.id = $1 AND b.on_host AND b.contents IS NULL`, id)
	if err == nil {
		_, err = s.fetchContents(ctx, b)
	} else if isNotFound(err) {
		return
	}
	if err != nil {
		slog.Info("what is in a backup could not be stored", "backup", id, "error", err)
	}
}

func isNotFound(err error) bool {
	var e *httpapi.Error
	return errors.As(err, &e) && e.Code == "not_found"
}

// worlds returns the folders of worlds in a backup.
func (c *contents) worlds() (out []string) {
	for _, f := range c.Files {
		if path.Base(f.Path) == "level.dat" && f.Type == "file" {
			out = append(out, path.Dir(f.Path))
		}
	}
	return out
}

// within reports whether p is the folder dir or in it.
func within(p, dir string) bool { return p == dir || strings.HasPrefix(p, dir+"/") }

// inWorld reports whether a path is part of a world, or has one in it.
func inWorld(worlds []string, p string) bool {
	return slices.ContainsFunc(worlds, func(w string) bool { return within(p, w) || within(w, p) })
}

type backupEntry struct {
	Name     string     `json:"name"`
	Type     string     `json:"type"`
	Size     int64      `json:"size_bytes"`
	Modified *time.Time `json:"modified_at"`
	World    bool       `json:"world"`
}

// folder lists one folder, or returns nil if there is none.
func (c *contents) folder(dir string) []*backupEntry {
	out, byName, there, worlds := []*backupEntry{}, map[string]*backupEntry{}, dir == "", c.worlds()
	for _, f := range c.Files {
		rest := f.Path
		if dir != "" {
			if f.Path == dir {
				there = f.Type == "folder"
				continue
			}
			var inside bool
			if rest, inside = strings.CutPrefix(f.Path, dir+"/"); !inside {
				continue
			}
			there = true
		}
		name, _, deeper := strings.Cut(rest, "/")
		e := byName[name]
		if e == nil {
			e = &backupEntry{Name: name, Type: "folder", World: inWorld(worlds, path.Join(dir, name))}
			byName[name], out = e, append(out, e)
		}
		e.Size += f.Size
		if !deeper {
			e.Type, e.Modified = f.Type, &f.Modified
		}
	}
	if !there {
		return nil
	}
	slices.SortFunc(out, func(a, b *backupEntry) int { return cmp.Compare(a.Name, b.Name) })
	return out
}

// playerFiles are the folders in a world with a file for each player, and what
// these end in. The first one is the inventory and everything that goes with it.
var playerFiles = struct{ old, new [3]string }{
	[3]string{"playerdata", "advancements", "stats"},
	[3]string{"players/data", "players/advancements", "players/stats"},
}

var playerFile = regexp.MustCompile(`^([0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12})\.(dat|json)$`)

// playerFolders returns where a server of this version has them.
func playerFolders(version *string) [3]string {
	if version != nil && CompareVersions(*version, newWorldLayout) >= 0 {
		return playerFiles.new
	}
	return playerFiles.old
}

type backupPlayer struct {
	UUID  string    `json:"uuid"`
	Name  *string   `json:"name"`
	Saved time.Time `json:"saved_at"`
}

// playerFolders returns where this backup has them.
func (c *contents) playerFolders() [3]string {
	if c.has(path.Join(c.Level, playerFiles.new[0])) {
		return playerFiles.new
	}
	return playerFiles.old
}

func (c *contents) players() []backupPlayer {
	out, dir := []backupPlayer{}, path.Join(c.Level, c.playerFolders()[0])
	for _, f := range c.Files {
		if m := playerFile.FindStringSubmatch(path.Base(f.Path)); m == nil || m[2] != "dat" || f.Type != "file" || path.Dir(f.Path) != dir {
			continue
		} else {
			p := backupPlayer{UUID: m[1], Saved: f.Modified}
			for _, n := range c.Names {
				if n.UUID == p.UUID {
					p.Name = &n.Name
				}
			}
			out = append(out, p)
		}
	}
	slices.SortFunc(out, func(a, b backupPlayer) int { return cmp.Or(b.Saved.Compare(a.Saved), cmp.Compare(a.UUID, b.UUID)) })
	return out
}

// player returns the files of one player, and where a server of this version
// keeps them.
func (c *contents) player(id string, version *string) (out []take) {
	old, now := c.playerFolders(), playerFolders(version)
	for i := range old {
		name := id + ".json"
		if i == 0 {
			name = id + ".dat"
		}
		p := path.Join(c.Level, old[i], name)
		if c.has(p) {
			out = append(out, take{p, path.Join(c.Level, now[i], name)})
		} else if i == 0 {
			return nil
		}
	}
	return out
}

func (c *contents) has(p string) bool {
	for _, f := range c.Files {
		if within(f.Path, p) {
			return true
		}
	}
	return false
}

// size is how much the files take up once they are unpacked.
func (c *contents) size(list []take) (n int64) {
	for _, f := range c.Files {
		if slices.ContainsFunc(list, func(t take) bool { return within(f.Path, t.Path) }) {
			n += f.Size
		}
	}
	return n
}

// lookInto returns a backup and what is in it.
func (s *Service) lookInto(ctx context.Context, id string, players bool) (b backup, c *contents, err error) {
	b, err = one[backup](ctx, s.Pool, "backup", selectBackups+` WHERE b.id = $1`, id)
	if err != nil {
		return b, nil, err
	}
	if b.State != "ready" {
		return b, nil, httpapi.Conflict("wrong_state", "This backup is not ready")
	}
	if players && (b.Kind != "server" || b.Software == "bedrock") {
		return b, nil, httpapi.Conflict("unsupported_software", "Only Java servers keep a file for each player")
	}
	c, err = s.contents(ctx, b)
	return b, c, err
}

func (s *Service) listBackupFiles(q *httpapi.Request) (any, error) {
	dir := ""
	if p := q.Query("path"); p != nil && *p != "" {
		if dir = *p; checkPath(dir) != nil {
			return nil, checkPath(dir)
		}
	}
	_, c, err := s.lookInto(q.Context(), q.ID(), false)
	if err != nil {
		return nil, err
	}
	list := c.folder(dir)
	if list == nil {
		return nil, httpapi.NotFound("folder in this backup")
	}
	return obj{"path": dir, "items": list[:min(len(list), maxListed)], "truncated": len(list) > maxListed}, nil
}

func (s *Service) listBackupPlayers(q *httpapi.Request) (any, error) {
	_, c, err := s.lookInto(q.Context(), q.ID(), true)
	if err != nil {
		return nil, err
	}
	return obj{"items": c.players()}, nil
}

// choose checks what a person wants back from a backup.
func (c *contents) choose(paths []string, b backup, i instance, restart bool) (out []take, err error) {
	worlds, newer := c.worlds(), false
	if b.Version != nil && i.Version != nil {
		newer = CompareVersions(*b.Version, *i.Version) > 0
	}
	slices.Sort(paths) // a folder comes before what is in it
	for _, p := range paths {
		if err := checkPath(p); err != nil {
			return nil, err
		}
		if slices.ContainsFunc(out, func(t take) bool { return within(p, t.Path) }) {
			continue
		}
		if !c.has(p) {
			return nil, httpapi.NotFound("file " + p + " in this backup")
		}
		if inWorld(worlds, p) {
			switch {
			case newer:
				return nil, newerBackup(b, i)
			case playerFolders(b.Version) != playerFolders(i.Version) && b.Software != "bedrock":
				return nil, httpapi.Conflict("wrong_state", "Minecraft "+newWorldLayout+" and newer keep worlds in other folders, so parts of a world from "+*b.Version+" do not fit into the one of "+i.Name+". Restore the whole backup instead. What a player had can come back alone")
			case !restart && !i.stopped():
				return nil, httpapi.Conflict("wrong_state", p+" belongs to a world. A running server would write over it, so this needs a restart")
			}
		}
		out = append(out, take{p, p})
	}
	return out, nil
}

func newerBackup(b backup, i instance) error {
	return httpapi.Conflict("world_downgrade", "The backup was made with Minecraft "+*b.Version+", which is newer than "+i.Name)
}

func (s *Service) restoreBackupFiles(q *httpapi.Request) (any, error) {
	in := struct {
		Paths          []string `json:"paths"`
		Player         string   `json:"player"`
		BackupFirst    bool     `json:"backup_first"`
		Restart        bool     `json:"restart"`
		WarningSeconds int      `json:"warning_seconds"`
		Message        *string  `json:"message"`
	}{BackupFirst: true, Restart: true, WarningSeconds: defaultWarning}
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	if (len(in.Paths) > 0) == (in.Player != "") {
		return nil, httpapi.Invalid("Choose either files or a player")
	}
	if in.Player = strings.ToLower(in.Player); in.Player != "" && !playerFile.MatchString(in.Player+".dat") {
		return nil, httpapi.Invalid("The player is not a UUID")
	}
	ctx := q.Context()
	// This can take long, so it comes before anything is locked.
	b, c, err := s.lookInto(ctx, q.ID(), in.Player != "")
	if err != nil {
		return nil, err
	}
	var out jobs.BatchView
	err = s.write(ctx, func(tx pgx.Tx) error {
		i, err := lockInstance(ctx, tx, b.InstanceID)
		if err != nil {
			return err
		}
		if b, err = lockBackup(ctx, tx, b.ID); err != nil {
			return err
		}
		if !b.stored() && !b.OnHost {
			return httpapi.Conflict("wrong_state", "The host no longer has this backup")
		}
		if err := i.available(); err != nil {
			return err
		}
		if err := i.fits("restore_files"); err != nil {
			return err
		}
		if err := s.requireAgent(ctx, tx, i.HostID, "restore only a part of a backup"); err != nil {
			return err
		}
		if !b.stored() && b.HostID != i.HostID {
			if err := s.canCarry(ctx, tx, b.HostID, i.HostID); err != nil {
				return err
			}
		}
		p := params{BackupID: b.ID, Restart: in.Restart, WarningSeconds: in.WarningSeconds, Message: in.Message}
		entry := audit.By(q, audit.Accepted).On("instance", i.ID, i.Name).With("backup_id", b.ID).With("backup_created_at", b.CreatedAt.UTC())
		if in.Player != "" {
			p.Player, p.Restart = in.Player, false
			if b.Version != nil && i.Version != nil && CompareVersions(*b.Version, *i.Version) > 0 {
				return newerBackup(b, i)
			}
			if p.Files = c.player(p.Player, i.Version); p.Files == nil {
				return httpapi.NotFound("player in this backup")
			}
			name := p.Player
			for _, n := range c.Names {
				if n.UUID == p.Player {
					name = n.Name
				}
			}
			entry = entry.With("player", name)
		} else {
			if p.Files, err = c.choose(in.Paths, b, i, in.Restart); err != nil {
				return err
			}
			entry = entry.With("files", firstFiles(p.Files))
		}
		p.FileBytes = c.size(p.Files)
		by, list := jobs.ByUser(q), []jobs.NewJob{}
		if in.BackupFirst {
			first, err := newBackup(ctx, tx, i.ID, "before_restore", nil, copyTo{}, by)
			if err != nil {
				return err
			}
			list = append(list, first)
		}
		list = append(list, jobs.NewJob{Type: "restore_files", HostID: i.HostID, InstanceID: i.ID, VolumeID: *i.VolumeID, Params: p})
		batch, err := s.Runner.StartBatch(ctx, tx, jobs.NewBatch{Kind: jobs.RestoreBackup, Label: i.Name, Jobs: list}, by)
		if err != nil {
			return err
		}
		if err := entry.With("batch_id", batch.ID).Write(ctx, tx); err != nil {
			return err
		}
		out, err = s.Runner.BatchView(ctx, tx, batch.ID)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.changed(b.InstanceID)
	return out, nil
}

// firstFiles lists files for the audit log, which does not need all of many.
func firstFiles(list []take) string {
	const most = 10
	var out []string
	for _, t := range list[:min(len(list), most)] {
		out = append(out, t.Path)
	}
	if len(list) > most {
		out = append(out, "...")
	}
	return strings.Join(out, ", ")
}

func (s *Service) requestFiles(ctx context.Context, q db.Querier, j jobs.Job, p params) (any, error) {
	body := obj{"action": j.Type, "instance_id": j.InstanceID, "backup_id": p.BackupID, "files": p.Files, "files_bytes": p.FileBytes,
		"restart": p.Restart, "warning_seconds": p.WarningSeconds}
	if p.Message != nil {
		body["message"] = p.Message
	}
	if p.Player != "" {
		body["player"] = p.Player
	}
	return body, s.addDownload(ctx, q, j, p, body)
}
