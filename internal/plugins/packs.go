package plugins

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"craftmatrix/internal/hosts/agentapi"
	"craftmatrix/internal/identity/audit"
	"craftmatrix/internal/lifecycle"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/httpapi"

	"github.com/jackc/pgx/v5"
)

// maxGamePack is the largest resource pack that the game downloads. Data packs
// have no limit of their own.
const maxGamePack = 250 << 20

// packTarget is what a pack for this server has to fit.
func (x server) packTarget(kind string) (target, error) {
	if x.Software == "velocity" {
		return target{}, httpapi.Conflict("wrong_state", "Only servers have packs. Add them to the servers behind this proxy")
	}
	return target{Software: kind, Version: x.target().Version}, nil
}

// packItems returns the packs of a kind that were added here.
func (s *Service) packItems(ctx context.Context, x server, kind string) ([]item, error) {
	if kind == dataPack {
		return loadDataPacks(ctx, s.Pool, *x.VolumeID)
	}
	p, err := s.Settings.Properties(ctx, x.ID)
	if err != nil {
		return nil, err
	}
	var out []item
	for _, set := range []map[string]string{p.Active, p.Waiting} {
		i, _, err := s.resourcePackAt(ctx, set["resource-pack"])
		if err != nil {
			return nil, err
		}
		if i != nil {
			out = append(out, *i)
		}
	}
	return out, nil
}

// checkPack refuses a .zip file that the game would not take as this kind of
// pack. It would ignore the file without telling anybody.
func checkPack(file, kind string) error {
	z, err := zip.OpenReader(file)
	if err != nil {
		return httpapi.Invalid("This is not a .zip file")
	}
	defer z.Close()
	var meta, deeper, data, assets bool
	for _, f := range z.File {
		meta = meta || f.Name == "pack.mcmeta"
		deeper = deeper || strings.HasSuffix(f.Name, "/pack.mcmeta")
		data = data || strings.HasPrefix(f.Name, "data/")
		assets = assets || strings.HasPrefix(f.Name, "assets/")
	}
	switch {
	case !meta && deeper:
		return httpapi.Invalid("The pack is inside a folder of the .zip file. Its pack.mcmeta has to be at the top, so zip the content of that folder instead")
	case !meta:
		return httpapi.Invalid("This is not a pack, because it has no pack.mcmeta")
	case kind == dataPack && assets && !data:
		return httpapi.Invalid("This is a resource pack, not a data pack")
	case kind == resourcePack && data && !assets:
		return httpapi.Invalid("This is a data pack, not a resource pack")
	}
	return nil
}

// ---------------------------------------------------------- data packs

// off is the ending of a pack that is turned off. The game only looks at .zip
// files and folders.
const off = ".disabled"

func loadDataPacks(ctx context.Context, q db.Querier, volumeID string) ([]item, error) {
	rows, err := q.Query(ctx, `SELECT source, project_id, version_id, project_name, version_name, project_url, file_name, size_bytes, installed_at
		FROM data_packs WHERE volume_id = $1`, volumeID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (i item, err error) {
		i.Enabled = true
		return i, row.Scan(&i.Source, &i.ProjectID, &i.VersionID, &i.ProjectName, &i.VersionName, &i.URL, &i.FileName, &i.Size, &i.InstalledAt)
	})
}

// packOnHost is an entry of the datapacks folder.
type packOnHost struct {
	Name     string // without the ending of a pack that is off
	Folder   bool
	Enabled  bool
	Size     int64
	Modified time.Time
	from     *item // nil if it was not added here, or has changed since
}

func (p packOnHost) path(folder string) string {
	if !p.Enabled {
		return path.Join(folder, p.Name+off)
	}
	return path.Join(folder, p.Name)
}

// packFolder is the datapacks folder of a server's world and what is in it.
type packFolder struct {
	client *agentapi.Client
	server server
	path   string
	packs  []packOnHost
}

func (f packFolder) at(name string) int {
	return slices.IndexFunc(f.packs, func(p packOnHost) bool { return p.Name == name })
}

// hostProperties reads server.properties. The file is missing until the server
// starts for the first time.
func hostProperties(ctx context.Context, c *agentapi.Client, instanceID string) (map[string]string, error) {
	var in struct {
		Content string `json:"content"`
	}
	err := c.Call(ctx, "GET", "/instances/"+instanceID+"/config-files/content?path=server.properties", nil, &in)
	if agentapi.HasCode(err, "not_found") {
		return map[string]string{}, nil
	}
	return parseProperties(in.Content), err
}

// parseProperties reads the format of Java's Properties, except for lines that
// continue on the next one, which the game never writes.
func parseProperties(text string) map[string]string {
	out := map[string]string{}
	for line := range strings.Lines(text) {
		line = strings.TrimLeft(strings.TrimRight(line, "\r\n"), " \t\f")
		if line == "" || line[0] == '#' || line[0] == '!' {
			continue
		}
		end := len(line)
		for i := 0; i < len(line); i++ {
			if line[i] == '\\' {
				i++
			} else if strings.IndexByte("=: \t\f", line[i]) >= 0 {
				end = i
				break
			}
		}
		value := strings.TrimLeft(line[end:], " \t\f")
		if value != "" && (value[0] == '=' || value[0] == ':') {
			value = strings.TrimLeft(value[1:], " \t\f")
		}
		out[unescape(line[:end])] = unescape(value)
	}
	return out
}

func unescape(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var out []uint16 // \u stands for half a character if it is a rare one
	r := []rune(s)
	for i := 0; i < len(r); i++ {
		if r[i] != '\\' || i+1 == len(r) {
			out = utf16.AppendRune(out, r[i])
			continue
		}
		i++
		switch r[i] {
		case 't':
			out = append(out, '\t')
		case 'n':
			out = append(out, '\n')
		case 'r':
			out = append(out, '\r')
		case 'f':
			out = append(out, '\f')
		case 'u':
			if i+4 < len(r) {
				if n, err := strconv.ParseUint(string(r[i+1:i+5]), 16, 16); err == nil {
					out = append(out, uint16(n))
					i += 4
				}
			}
		default:
			out = utf16.AppendRune(out, r[i])
		}
	}
	return string(utf16.Decode(out))
}

// openPacks reads the data packs of a server from its host.
func (s *Service) openPacks(ctx context.Context, x server) (packFolder, error) {
	f := packFolder{server: x, packs: []packOnHost{}}
	if _, err := x.packTarget(dataPack); err != nil {
		return f, err
	}
	if !x.Online {
		return f, httpapi.Conflict("host_offline", "The host of "+x.Name+" is not reachable")
	}
	var err error
	if f.client, err = s.Agents.Client(ctx, x.HostID); err != nil {
		return f, hostError(err)
	}
	ctx, cancel := context.WithTimeout(ctx, apiTimeout)
	defer cancel()
	set, err := hostProperties(ctx, f.client, x.ID)
	if err != nil {
		return f, lifecycle.AgentError(err)
	}
	world := set["level-name"]
	if world == "" || path.Clean("/"+world) != "/"+world {
		world = "world"
	}
	f.path = world + "/datapacks"
	var in struct {
		Items []struct {
			Name     string    `json:"name"`
			Type     string    `json:"type"`
			Size     *int64    `json:"size_bytes"`
			Modified time.Time `json:"modified_at"`
		} `json:"items"`
	}
	err = f.client.Call(ctx, "GET", "/instances/"+x.ID+"/files?"+url.Values{"path": {f.path}}.Encode(), nil, &in)
	if err = lifecycle.AgentError(err); err != nil {
		var e *httpapi.Error
		if errors.As(err, &e) && e.Code == "not_found" {
			return f, nil // the world has no packs yet, or there is no world
		}
		return f, err
	}
	known, err := loadDataPacks(ctx, s.Pool, *x.VolumeID)
	if err != nil {
		return f, err
	}
	for _, e := range in.Items {
		p := packOnHost{Name: e.Name, Enabled: true, Modified: e.Modified}
		if e.Size != nil {
			p.Size = *e.Size
		}
		switch name, isOff := strings.CutSuffix(e.Name, off); {
		case e.Type == "folder" && e.Name != "bukkit": // Paper makes that one for itself
			p.Folder = true
		case e.Type != "file" || !strings.HasSuffix(name, ".zip"):
			continue
		default:
			p.Name, p.Enabled = name, !isOff
			if at := slices.IndexFunc(known, func(i item) bool { return i.FileName == name && i.Size == p.Size }); at >= 0 {
				p.from = &known[at]
			}
		}
		if at := f.at(p.Name); at >= 0 {
			if !p.Enabled {
				continue // a file that is off, next to one that is on
			}
			f.packs = slices.Delete(f.packs, at, at+1)
		}
		f.packs = append(f.packs, p)
	}
	return f, nil
}

func (s *Service) viewPacks(ctx context.Context, f packFolder) (any, error) {
	all, err := s.access(ctx, s.Pool)
	if err != nil {
		return nil, err
	}
	var known []item
	for _, p := range f.packs {
		if p.from != nil {
			known = append(known, *p.from)
		}
	}
	t, err := f.server.packTarget(dataPack)
	if err != nil {
		return nil, err
	}
	limited, cancel := context.WithTimeout(ctx, newsTimeout)
	defer cancel()
	found, _ := s.news(limited, t, all, [][]item{known})
	items := []obj{}
	for _, p := range f.packs {
		o := obj{"file_name": p.Name, "type": "file", "size_bytes": p.Size, "enabled": p.Enabled, "added_at": p.Modified.UTC()}
		if p.Folder {
			o["type"], o["size_bytes"] = "folder", nil
		}
		describe(o, p.Name, p.from, found[0])
		if p.from != nil {
			o["added_at"] = p.from.InstalledAt.UTC()
		}
		items = append(items, o)
	}
	slices.SortStableFunc(items, func(a, b obj) int {
		return strings.Compare(strings.ToLower(a["name"].(string)), strings.ToLower(b["name"].(string)))
	})
	return obj{"folder": f.path, "items": items}, nil
}

// describe fills in where a pack is from. from can be nil.
func describe(o obj, fallback string, from *item, found map[string]news) {
	o["name"] = fallback
	for _, k := range []string{"source", "project_id", "url", "version_id", "version_name", "update"} {
		o[k] = nil
	}
	if from == nil {
		return
	}
	n := found[from.ref()]
	o["source"], o["project_id"], o["version_id"], o["update"] = from.Source, from.ProjectID, from.VersionID, n.Update
	o["name"], o["url"], o["version_name"] = from.name(), from.URL, from.VersionName
	if n.Name != "" {
		o["name"] = n.Name
	}
	if from.URL == nil {
		o["url"] = null(n.URL)
	}
	if from.VersionName == nil {
		o["version_name"] = null(n.VersionName)
	}
}

func (s *Service) listDataPacks(q *httpapi.Request) (any, error) {
	x, err := getServer(q.Context(), s.Pool, q.ID())
	if err != nil {
		return nil, err
	}
	f, err := s.openPacks(q.Context(), x)
	if err != nil {
		return nil, err
	}
	return s.viewPacks(q.Context(), f)
}

// packsToChange is openPacks for a request that will change them.
func (s *Service) packsToChange(q *httpapi.Request) (packFolder, error) {
	x, err := getServer(q.Context(), s.Pool, q.ID())
	if err == nil {
		err = x.available()
	}
	if err != nil {
		return packFolder{}, err
	}
	return s.openPacks(q.Context(), x)
}

// packVersion is the PackVersion schema.
type packVersion struct {
	Source    string `json:"source"`
	ProjectID string `json:"project_id"`
	VersionID string `json:"version_id"`
}

// publishedPack looks up a version. The file name in the item is safe to use.
func (s *Service) publishedPack(ctx context.Context, x server, kind string, v packVersion) (item, fetch, error) {
	t, err := x.packTarget(kind)
	if err != nil {
		return item{}, fetch{}, err
	}
	all, err := s.access(ctx, s.Pool)
	if err != nil {
		return item{}, fetch{}, err
	}
	i, f, err := s.publishedFor(ctx, x, t, all[v.Source], v.ProjectID, v.VersionID, map[string]string{})
	if err == nil && f.release.Size > maxGamePack {
		err = errTooLarge(maxGamePack)
	}
	return i, f, err
}

func (s *Service) installDataPack(q *httpapi.Request) (any, error) {
	var in packVersion
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	ctx := q.Context()
	f, err := s.packsToChange(q)
	if err != nil {
		return nil, err
	}
	i, get, err := s.publishedPack(ctx, f.server, dataPack, in)
	if err != nil {
		return nil, err
	}
	got, err := s.files.download(ctx, get.source.site(), get.key, get.release, maxGamePack)
	if err != nil {
		return nil, err
	}
	defer got.drop()
	i.Size = got.size
	return s.placePack(q, f, i, got.path)
}

func (s *Service) uploadDataPack(q *httpapi.Request) (any, error) {
	f, err := s.packsToChange(q) // before the upload, which can take long
	if err != nil {
		return nil, err
	}
	got, err := s.files.uploaded(q.Body, nil, maxGamePack)
	if err != nil {
		return nil, err
	}
	defer got.drop()
	name := *q.Query("file_name") // matches the pattern in the contract
	return s.placePack(q, f, item{Source: "manual", ProjectID: name, VersionID: got.sha256, FileName: name, Size: got.size}, got.path)
}

// placePack puts a file into the world, in place of another version of it.
func (s *Service) placePack(q *httpapi.Request, f packFolder, i item, file string) (any, error) {
	if err := checkPack(file, dataPack); err != nil {
		return nil, err
	}
	next := packOnHost{Name: i.FileName, Enabled: true, Size: i.Size}
	old := slices.IndexFunc(f.packs, func(p packOnHost) bool { return p.from != nil && p.from.ref() == i.ref() })
	same := f.at(i.FileName)
	if i.Source == "manual" && old < 0 {
		old = same // a new upload replaces whatever has its name
	}
	if same >= 0 && (same != old || f.packs[same].Folder) {
		return nil, httpapi.Conflict("name_taken", "There is already a data pack with the name "+i.FileName+". Remove it first")
	}
	if old >= 0 {
		next.Enabled = f.packs[old].Enabled
	}

	// Half a change would be worse than one that nobody waits for any more.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(q.Context()), 10*time.Minute)
	defer cancel()
	b, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer b.Close()
	to := url.Values{"path": {next.path(f.path)}, "size_bytes": {strconv.FormatInt(i.Size, 10)}}
	if same >= 0 {
		to.Set("replace", "true")
	}
	res, err := f.client.Send(ctx, "PUT", "/instances/"+f.server.ID+"/files/content?"+to.Encode(), b, http.Header{"Content-Type": {"application/octet-stream"}})
	if err != nil {
		return nil, lifecycle.AgentError(err)
	}
	res.Body.Close()
	var gone []string
	if old >= 0 && old != same {
		// The server would load both.
		if err := f.change(ctx, obj{"action": "delete", "path": f.packs[old].path(f.path)}); err != nil {
			return nil, err
		}
		gone = append(gone, f.packs[old].Name)
	}
	return s.packsChanged(q, f, obj{"source": i.Source, "project_id": i.ProjectID, "version_id": i.VersionID, "file_name": i.FileName}, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM data_packs WHERE volume_id = $1 AND (file_name = ANY($2) OR source = $3 AND project_id = $4)`,
			f.server.VolumeID, append(gone, i.FileName), i.Source, i.ProjectID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO data_packs (volume_id, file_name, source, project_id, version_id, project_name, version_name, project_url, size_bytes, installed_by)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`, f.server.VolumeID, i.FileName, i.Source, i.ProjectID, i.VersionID, i.ProjectName, i.VersionName, i.URL, i.Size, q.User.ID)
		return err
	})
}

func (f packFolder) change(ctx context.Context, changes ...obj) error {
	return lifecycle.AgentError(f.client.Call(ctx, "POST", "/instances/"+f.server.ID+"/files", obj{"changes": changes}, nil))
}

// packsChanged records a change that the host has made, and answers with the
// new list.
func (s *Service) packsChanged(q *httpapi.Request, f packFolder, details obj, store func(tx pgx.Tx) error) (any, error) {
	ctx := context.WithoutCancel(q.Context())
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		if err := store(tx); err != nil {
			return err
		}
		e := audit.By(q, audit.Succeeded).On("instance", f.server.ID, f.server.Name)
		e.Details = details
		return e.Write(ctx, tx)
	})
	if err != nil {
		return nil, err
	}
	s.Hub.Changed("instance", f.server.ID)
	if f, err = s.openPacks(q.Context(), f.server); err != nil {
		return nil, err
	}
	return s.viewPacks(q.Context(), f)
}

func (s *Service) findPack(q *httpapi.Request, name string) (packFolder, packOnHost, error) {
	f, err := s.packsToChange(q)
	if err != nil {
		return f, packOnHost{}, err
	}
	at := f.at(name)
	if at < 0 {
		return f, packOnHost{}, httpapi.NotFound("data pack")
	}
	return f, f.packs[at], nil
}

func (s *Service) updateDataPack(q *httpapi.Request) (any, error) {
	var in struct {
		FileName string `json:"file_name"`
		Enabled  bool   `json:"enabled"`
	}
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	f, p, err := s.findPack(q, in.FileName)
	if err != nil {
		return nil, err
	}
	if p.Folder {
		return nil, httpapi.Conflict("wrong_state", "A data pack that is a folder cannot be turned off. Remove it, or upload it as a .zip file")
	}
	if p.Enabled == in.Enabled {
		return s.viewPacks(q.Context(), f)
	}
	to := p
	to.Enabled = in.Enabled
	if err := f.change(q.Context(), obj{"action": "move", "path": p.path(f.path), "to": to.path(f.path)}); err != nil {
		return nil, err
	}
	return s.packsChanged(q, f, obj{"file_name": p.Name, "enabled": in.Enabled}, func(pgx.Tx) error { return nil })
}

func (s *Service) removeDataPack(q *httpapi.Request) (any, error) {
	f, p, err := s.findPack(q, *q.Query("file_name"))
	if err != nil {
		return nil, err
	}
	if err := f.change(q.Context(), obj{"action": "delete", "path": p.path(f.path)}); err != nil {
		return nil, err
	}
	return s.packsChanged(q, f, obj{"file_name": p.Name}, func(tx pgx.Tx) error {
		_, err := tx.Exec(q.Context(), `DELETE FROM data_packs WHERE volume_id = $1 AND file_name = $2`, f.server.VolumeID, p.Name)
		return err
	})
}

// promptText reads the text of a resource-pack-prompt, which is JSON.
func promptText(raw string) string {
	var text string
	var in struct {
		Text string `json:"text"`
	}
	switch {
	case json.Unmarshal([]byte(raw), &text) == nil:
		return text
	case json.Unmarshal([]byte(raw), &in) == nil && in.Text != "":
		return in.Text
	}
	return raw
}
