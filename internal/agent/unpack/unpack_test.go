package unpack

import (
	"archive/tar"
	"archive/zip"
	gobytes "bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"craftmatrix/contracts"
	"craftmatrix/internal/speccheck"
)

const testID = "11111111-2222-3333-4444-555555555555"

type files map[string]string

// level builds a level.dat with some other values before the version.
func level(version string) string {
	var b gobytes.Buffer
	tag := func(t byte, name string) {
		b.WriteByte(t)
		binary.Write(&b, binary.BigEndian, uint16(len(name)))
		b.WriteString(name)
	}
	tag(10, "")
	tag(10, "Data")
	tag(3, "DataVersion")
	b.Write([]byte{0, 0, 1, 2})
	tag(9, "ServerBrands")
	b.Write([]byte{8, 0, 0, 0, 1, 0, 5})
	b.WriteString("Paper")
	tag(12, "Longs")
	b.Write(append([]byte{0, 0, 0, 1}, make([]byte, 8)...))
	if version != "" {
		tag(10, "Version")
		tag(8, "Name")
		binary.Write(&b, binary.BigEndian, uint16(len(version)))
		b.WriteString(version)
		b.WriteByte(0)
	}
	b.Write([]byte{0, 0})
	var z gobytes.Buffer
	w := gzip.NewWriter(&z)
	w.Write(b.Bytes())
	w.Close()
	return z.String()
}

func zipOf(t *testing.T, in files) []byte {
	t.Helper()
	var b gobytes.Buffer
	z := zip.NewWriter(&b)
	for _, name := range slices.Sorted(maps.Keys(in)) {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		io.WriteString(w, in[name])
	}
	z.Close()
	return b.Bytes()
}

func tarOf(t *testing.T, headers ...tar.Header) []byte {
	t.Helper()
	var b gobytes.Buffer
	gz := gzip.NewWriter(&b)
	w := tar.NewWriter(gz)
	for _, h := range headers {
		body := h.Uname // a handy place for the content
		h.Uname, h.Size, h.Mode = "", int64(len(body)), 0o4777
		if err := w.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		io.WriteString(w, body)
	}
	w.Close()
	gz.Close()
	return b.Bytes()
}

func tarFiles(t *testing.T, in files) []byte {
	var h []tar.Header
	for _, name := range slices.Sorted(maps.Keys(in)) {
		h = append(h, tar.Header{Typeflag: tar.TypeReg, Name: name, Uname: in[name]})
	}
	return tarOf(t, h...)
}

type agent struct {
	*testing.T
	*Store
	url string
}

// newAgent serves the store behind the check of the agent contract.
func newAgent(t *testing.T, change func(*Config)) *agent {
	t.Helper()
	c := Config{StateDir: t.TempDir(), ImportDir: t.TempDir()}
	if change != nil {
		change(&c)
	}
	a := &agent{T: t}
	a.open(c)
	return a
}

func (a *agent) open(c Config) {
	a.Helper()
	s, err := Open(c)
	if err != nil {
		a.Fatal(err)
	}
	spec, err := speccheck.New(contracts.Agent)
	if err != nil {
		a.Fatal(err)
	}
	mux := http.NewServeMux()
	s.Register(mux)
	srv := httptest.NewServer(spec.Wrap(mux))
	a.Cleanup(func() { srv.Close(); s.Close() })
	a.Store, a.url = s, srv.URL
}

func (a *agent) call(method, path string, body io.Reader, header map[string]string) (int, map[string]any, http.Header) {
	a.Helper()
	r, _ := http.NewRequest(method, a.url+path, body)
	for k, v := range header {
		r.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		a.Fatal(err)
	}
	defer res.Body.Close()
	out := map[string]any{}
	json.NewDecoder(res.Body).Decode(&out)
	return res.StatusCode, out, res.Header
}

func (a *agent) create(in map[string]any) (int, map[string]any) {
	a.Helper()
	b, _ := json.Marshal(in)
	status, out, _ := a.call("PUT", "/v1/uploads/"+testID, gobytes.NewReader(b), map[string]string{"Content-Type": "application/json"})
	return status, out
}

func (a *agent) patch(offset int, b []byte) (int, map[string]any, http.Header) {
	a.Helper()
	return a.call("PATCH", "/v1/uploads/"+testID, gobytes.NewReader(b),
		map[string]string{"Content-Type": "application/offset+octet-stream", "Upload-Offset": fmt.Sprint(offset)})
}

func (a *agent) wait() view {
	a.Helper()
	for range 500 {
		a.mu.Lock()
		v := a.uploads[testID].view()
		a.mu.Unlock()
		if v.State != "inspecting" {
			if status, out, _ := a.call("GET", "/v1/uploads/"+testID, nil, nil); status != 200 {
				a.Fatalf("getUpload: %d %v", status, out)
			}
			return v
		}
		time.Sleep(10 * time.Millisecond)
	}
	a.Fatal("the inspection does not end")
	return view{}
}

func (a *agent) upload(content, name string, b []byte) view {
	a.Helper()
	if status, out := a.create(map[string]any{"content": content, "filename": name, "size_bytes": len(b)}); status != 201 {
		a.Fatalf("createUpload: %d %v", status, out)
	}
	if status, out, _ := a.patch(0, b); status != 204 {
		a.Fatalf("writeUploadChunk: %d %v", status, out)
	}
	return a.wait()
}

// unpack returns the files of the tar stream and checks what is true for all.
func (a *agent) unpack(world *string, software string) files {
	a.Helper()
	return a.unpackTo(Request{UploadID: testID, World: world, Software: software})
}

func (a *agent) unpackTo(r Request) files {
	a.Helper()
	var b gobytes.Buffer
	if err := a.WriteTar(context.Background(), r, &b); err != nil {
		a.Fatal(err)
	}
	out, dirs := files{}, map[string]bool{}
	in := tar.NewReader(&b)
	for {
		h, err := in.Next()
		if err == io.EOF {
			return out
		}
		if err != nil {
			a.Fatal(err)
		}
		if h.Uid != 1000 || h.Gid != 1000 || h.Mode&^0o755 != 0 || !filepath.IsLocal(h.Name) {
			a.Errorf("bad entry %+v", h)
		}
		if parent := filepath.Dir(strings.TrimSuffix(h.Name, "/")); parent != "." && !dirs[parent] {
			a.Errorf("%s comes before its directory", h.Name)
		}
		if h.Typeflag == tar.TypeDir {
			dirs[strings.TrimSuffix(h.Name, "/")] = true
			continue
		}
		if h.Typeflag != tar.TypeReg || out[h.Name] != "" {
			a.Errorf("bad or repeated entry %s", h.Name)
		}
		body, _ := io.ReadAll(in)
		out[h.Name] = string(body)
	}
}

func same(t *testing.T, got, want files) {
	t.Helper()
	for k := range got {
		if _, ok := want[k]; !ok {
			t.Errorf("unexpected file %s", k)
		}
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
}

func TestResume(t *testing.T) {
	a := newAgent(t, nil)
	b := zipOf(t, files{"world/level.dat": level("1.20.4"), "world/region/r.0.0.mca": strings.Repeat("x", 5000)})
	in := map[string]any{"content": "world", "filename": "w.zip", "size_bytes": len(b)}
	for range 2 { // repeating it is safe
		if status, out := a.create(in); status != 201 || out["state"] != "uploading" {
			t.Fatal(status, out)
		}
	}
	if status, _ := a.create(map[string]any{"content": "server", "filename": "w.zip", "size_bytes": len(b)}); status != 409 {
		t.Error("other values accepted for the same id:", status)
	}
	if status, _, h := a.patch(0, b[:100]); status != 204 || h.Get("Upload-Offset") != "100" {
		t.Fatal(status, h)
	}
	if status, out, _ := a.patch(50, b[50:]); status != 409 || out["code"] != "offset_mismatch" {
		t.Error("wrong offset:", status, out)
	}
	if status, out, _ := a.patch(100, append(slices.Clone(b[100:]), 1)); status != 413 || out["code"] != "too_large" {
		t.Error("too many bytes:", status, out)
	}

	// The connection breaks in the middle of a part.
	pr, pw := io.Pipe()
	r, _ := http.NewRequest("PATCH", a.url+"/v1/uploads/"+testID, pr)
	r.Header.Set("Content-Type", "application/offset+octet-stream")
	r.Header.Set("Upload-Offset", "100")
	go func() { pw.Write(b[100:200]); time.Sleep(50 * time.Millisecond); pw.CloseWithError(errors.New("lost")) }()
	if _, err := http.DefaultClient.Do(r); err == nil {
		t.Error("the broken request succeeded")
	}
	// Then the agent restarts.
	for range 100 {
		if a.mu.Lock(); !a.uploads[testID].writing {
			a.mu.Unlock()
			break
		}
		a.mu.Unlock()
		time.Sleep(10 * time.Millisecond)
	}
	a.Close()
	a.open(a.Config)
	_, out, _ := a.call("GET", "/v1/uploads/"+testID, nil, nil)
	at := int(out["received_bytes"].(float64))
	if at != 200 {
		t.Errorf("continues at %d, want 200", at)
	}
	if status, out, _ := a.patch(at, b[at:]); status != 204 {
		t.Fatal(status, out)
	}
	v := a.wait()
	if v.State != "ready" || *v.Inspection.Worlds[0].Version != "1.20.4" || v.Inspection.UnpackedBytes < 5000 {
		t.Fatalf("%+v %+v", v, v.Error)
	}
	// The result survives a restart too.
	a.Close()
	a.open(a.Config)
	if v := a.wait(); v.State != "ready" {
		t.Error(v)
	}
	if len(a.unpack(nil, "paper")) != 3 {
		t.Error("wrong files")
	}
	if status, _, _ := a.call("DELETE", "/v1/uploads/"+testID, nil, nil); status != 204 {
		t.Error(status)
	}
	if left, _ := os.ReadDir(a.dir); len(left) != 0 {
		t.Error("files are left", left)
	}
}

func TestInspectionContinuesAfterRestart(t *testing.T) {
	a := newAgent(t, nil)
	b := zipOf(t, files{"world/level.dat": level("1.21")})
	a.create(map[string]any{"content": "world", "filename": "w.zip", "size_bytes": len(b)})
	a.Close() // the agent stops just as the last byte arrives
	if err := os.WriteFile(a.uploads[testID].data(), b, 0o600); err != nil {
		t.Fatal(err)
	}
	a.open(a.Config)
	if v := a.wait(); v.State != "ready" {
		t.Errorf("%+v", v)
	}
}

func TestUnsafeArchives(t *testing.T) {
	ok := tar.Header{Typeflag: tar.TypeReg, Name: "world/level.dat", Uname: level("1.21")}
	entry := func(kind byte, name, target string) []byte {
		return tarOf(t, ok, tar.Header{Typeflag: kind, Name: name, Linkname: target})
	}
	both := func(name string) map[string][]byte {
		return map[string][]byte{"w.zip": zipOf(t, files{"world/level.dat": level("1.21"), name: "x"}), "w.tar.gz": entry(tar.TypeReg, name, "")}
	}
	symlink := func() []byte {
		var b gobytes.Buffer
		z := zip.NewWriter(&b)
		h := &zip.FileHeader{Name: "world/link"}
		h.SetMode(os.ModeSymlink | 0o777)
		w, _ := z.CreateHeader(h)
		io.WriteString(w, "/etc/passwd")
		z.Close()
		return b.Bytes()
	}
	twice := func() []byte {
		var b gobytes.Buffer
		z := zip.NewWriter(&b)
		for range 2 {
			w, _ := z.Create("world/level.dat")
			io.WriteString(w, level("1.21"))
		}
		z.Close()
		return b.Bytes()
	}
	good := zipOf(t, files{"world/level.dat": level("1.21"), "world/a": strings.Repeat("abc", 1000)})
	flipped := tarFiles(t, files{"world/level.dat": level("1.21"), "world/a": strings.Repeat("abc", 1000)})
	flipped[len(flipped)-6] ^= 0xff // in the checksum
	locked := slices.Clone(good)
	for i := range len(locked) - 4 { // the encrypted flag, in both kinds of headers
		if string(locked[i:i+4]) == "PK\x03\x04" {
			locked[i+6] |= 1
		} else if string(locked[i:i+4]) == "PK\x01\x02" {
			locked[i+8] |= 1
		}
	}

	cases := map[string]map[string][]byte{
		"parent":           both("../../etc/cron.d/x"),
		"parent inside":    both("world/../../x"),
		"absolute":         both("/etc/passwd"),
		"backslash":        both(`..\..\x`),
		"drive":            both(`C:\Windows\x`),
		"control":          both("world/a\nb"),
		"long name":        both("world/" + strings.Repeat("a", 300)),
		"deep":             both(strings.Repeat("a/", 100) + "x"),
		"file as dir":      both("world/level.dat/x"),
		"symlink":          {"w.tar.gz": entry(tar.TypeSymlink, "world/link", "/etc/passwd"), "w.zip": symlink()},
		"inner symlink":    {"w.tar.gz": entry(tar.TypeSymlink, "world/link", "level.dat")},
		"hard link":        {"w.tar.gz": entry(tar.TypeLink, "world/link", "/etc/passwd")},
		"device":           {"w.tar.gz": entry(tar.TypeChar, "world/null", "")},
		"pipe":             {"w.tar.gz": entry(tar.TypeFifo, "world/pipe", "")},
		"twice":            {"w.zip": twice(), "w.tar.gz": tarOf(t, ok, ok)},
		"no world":         {"w.zip": zipOf(t, files{"a": "b"})},
		"empty":            {"w.zip": zipOf(t, nil), "w.tar.gz": tarOf(t)},
		"garbage":          {"w.zip": []byte("hello"), "w.tar.gz": []byte("hello")},
		"wrong ending":     {"w.tar.gz": good},
		"cut off":          {"w.zip": good[:len(good)/2], "w.tar.gz": flipped[:len(flipped)/2]},
		"damaged checksum": {"w.tar.gz": flipped},
		"password":         {"w.zip": locked},
	}
	for name, archives := range cases {
		for file, b := range archives {
			t.Run(name+" "+file, func(t *testing.T) {
				a := newAgent(t, nil)
				v := a.upload("world", file, b)
				if v.State != "rejected" || v.Error.Code != "archive_invalid" || v.Error.Message == "" {
					t.Fatalf("%+v %+v", v, v.Error)
				}
				t.Log(v.Error.Message)
				if _, err := os.Stat(a.uploads[testID].data()); err == nil {
					t.Error("the rejected archive still takes space")
				}
				if err := a.WriteTar(context.Background(), Request{UploadID: testID, World: nil, Software: "paper"}, io.Discard); err == nil {
					t.Error("a rejected archive was unpacked")
				}
			})
		}
	}
}

func TestOversized(t *testing.T) {
	bomb := func(n int) files {
		return files{"world/level.dat": level("1.21"), "world/zeros": strings.Repeat("\x00", n)}
	}
	small := func(c *Config) { c.MaxUnpacked = 1 << 20 }
	full := func(c *Config) { c.VolumeFree = func() (int64, error) { return reserve + 1<<20, nil } }
	for _, tt := range []struct {
		name, code string
		change     func(*Config)
	}{{"limit", "too_large", small}, {"disk", "not_enough_disk", full}} {
		for file, b := range map[string][]byte{"w.zip": zipOf(t, bomb(2<<20)), "w.tar.gz": tarFiles(t, bomb(2<<20))} {
			t.Run(tt.name+" "+file, func(t *testing.T) {
				if v := newAgent(t, tt.change).upload("world", file, b); v.State != "rejected" || v.Error.Code != tt.code {
					t.Errorf("%+v %+v", v, v.Error)
				}
			})
		}
	}

	t.Run("zip that lies about its size", func(t *testing.T) {
		b := zipOf(t, bomb(2<<20))
		for i := range len(b) - 46 { // the uncompressed size in the file list
			if string(b[i:i+4]) == "PK\x01\x02" && binary.LittleEndian.Uint32(b[i+24:]) == 2<<20 {
				binary.LittleEndian.PutUint32(b[i+24:], 10)
			}
		}
		if v := newAgent(t, small).upload("world", "w.zip", b); v.State != "rejected" || v.Error.Code != "archive_invalid" {
			t.Errorf("%+v %+v", v, v.Error)
		}
	})
	t.Run("zeros after the end of the tar", func(t *testing.T) {
		var plain, b gobytes.Buffer
		r, _ := gzip.NewReader(gobytes.NewReader(tarFiles(t, bomb(1))))
		io.Copy(&plain, r)
		w := gzip.NewWriter(&b)
		w.Write(plain.Bytes())
		w.Write(make([]byte, 4<<20))
		w.Close()
		src := func(max int64) source {
			f, _ := os.CreateTemp(t.TempDir(), "")
			f.Write(b.Bytes())
			return &tarSource{f, max}
		}
		_, err := inspect(context.Background(), src(1<<20), "world", limits{bytes: 1 << 20})
		if e := (*Error)(nil); !errors.As(err, &e) || e.Code != "too_large" {
			t.Error(err)
		}
		if _, err = inspect(context.Background(), src(8<<20), "world", limits{bytes: 1 << 20}); err != nil {
			t.Error(err)
		}
	})
	t.Run("too many entries", func(t *testing.T) {
		_, _, err := walk(context.Background(), endless{}, limits{bytes: 1}, false, func(entry, io.Reader) error { return nil })
		if e := (*Error)(nil); !errors.As(err, &e) || e.Code != "too_large" {
			t.Error(err)
		}
	})
	t.Run("larger than the disk", func(t *testing.T) {
		status, out := newAgent(t, nil).create(map[string]any{"content": "world", "filename": "w.zip", "size_bytes": int64(1) << 60})
		if status != 507 || out["code"] != "not_enough_disk" {
			t.Error(status, out)
		}
	})
}

// endless is an archive with more and more directories.
type endless struct{}

func (endless) Close() error { return nil }
func (endless) each(_ context.Context, f func(entry, func() (io.ReadCloser, error)) error) error {
	for i := 0; ; i++ {
		if err := f(entry{name: fmt.Sprint(i), dir: true}, nil); err != nil {
			return err
		}
	}
}

// Only the world, for a server that has everything else.
func TestWorldForServer(t *testing.T) {
	lv := level("1.20.4")
	in := files{"s/server.properties": "level-name=main\n", "s/ops.json": "[]", "s/plugins/a.jar": "a", "s/main/level.dat": lv, "s/main/region/a": "o",
		"s/main_nether/DIM-1/region/a": "n", "s/main_nether/level.dat": lv, "s/other/level.dat": lv}
	for content, in := range map[string]files{"server": in, "world": in} {
		t.Run(content, func(t *testing.T) {
			a := newAgent(t, nil)
			v := a.upload(content, "s.zip", zipOf(t, in))
			if v.State != "ready" {
				t.Fatalf("%+v", v.Error)
			}
			world := "main"
			if content == "world" {
				world = "s/main"
			}
			r := Request{UploadID: testID, World: &world, Software: "paper", Folder: "new/survival"}
			same(t, a.unpackTo(r), files{"new/survival/level.dat": lv, "new/survival/region/a": "o",
				"new/survival_nether/level.dat": lv, "new/survival_nether/DIM-1/region/a": "n"})
			r.Software = "fabric"
			same(t, a.unpackTo(r), files{"new/survival/level.dat": lv, "new/survival/region/a": "o", "new/survival/DIM-1/region/a": "n"})
		})
	}
	a := newAgent(t, nil)
	a.upload("server", "s.zip", zipOf(t, files{"server.properties": "a=b\n", "ops.json": "[]"}))
	if err := a.WriteTar(context.Background(), Request{UploadID: testID, Software: "paper", Folder: "new/world"}, io.Discard); err == nil {
		t.Error("files without a world were accepted")
	}
	if got := LevelName("motd=a\nlevel-name = My\\u0020World\n") + LevelName("motd=a"); got != "My Worldworld" {
		t.Error(got)
	}
}

func TestWorldLayouts(t *testing.T) {
	lv := level("1.20.4")
	const props = "level-name=world\n"
	bukkit := files{"up/w/level.dat": lv, "up/w/session.lock": "☃", "up/w/region/a": "o", "up/w/uid.dat": "u",
		"up/w_nether/level.dat": lv, "up/w_nether/DIM-1/region/a": "n", "up/w_the_end/level.dat": lv, "up/w_the_end/DIM1/region/a": "e", "up/readme": "x"}
	vanilla := files{"level.dat": lv, "region/a": "o", "DIM-1/region/a": "n", "DIM1/region/a": "e", "playerdata/ü.dat": "p"}
	modern := files{"w/level.dat": lv, "w/dimensions/minecraft/overworld/region/a": "o",
		"w/dimensions/minecraft/overworld/data/minecraft/weather.dat": "rain", "w/dimensions/minecraft/overworld/data/minecraft/raids.dat": "r"}
	for _, tt := range []struct {
		name, software string
		in, want       files
	}{
		{"bukkit to paper", "paper", bukkit, files{"server.properties": props, "world/level.dat": lv, "world/region/a": "o", "world/uid.dat": "u",
			"world_nether/level.dat": lv, "world_nether/DIM-1/region/a": "n", "world_the_end/level.dat": lv, "world_the_end/DIM1/region/a": "e"}},
		{"bukkit to fabric", "fabric", bukkit, files{"server.properties": props, "world/level.dat": lv, "world/region/a": "o", "world/uid.dat": "u",
			"world/DIM-1/region/a": "n", "world/DIM1/region/a": "e"}},
		// Paper moves the dimensions of a vanilla world itself.
		{"vanilla to paper", "paper", vanilla, files{"server.properties": props, "world/level.dat": lv, "world/region/a": "o",
			"world/DIM-1/region/a": "n", "world/DIM1/region/a": "e", "world/playerdata/ü.dat": "p"}},
		{"paper 26.1 to forge", "forge", modern, files{"server.properties": props, "world/level.dat": lv, "world/dimensions/minecraft/overworld/region/a": "o",
			"world/data/minecraft/weather.dat": "rain", "world/dimensions/minecraft/overworld/data/minecraft/raids.dat": "r"}},
	} {
		for file, b := range map[string][]byte{"w.zip": zipOf(t, tt.in), "w.tar.gz": tarFiles(t, tt.in)} {
			t.Run(tt.name+" "+file, func(t *testing.T) {
				a := newAgent(t, nil)
				if v := a.upload("world", file, b); v.State != "ready" || len(v.Inspection.Worlds) != 1 {
					t.Fatalf("%+v %+v", v, v.Error)
				}
				same(t, a.unpack(nil, tt.software), tt.want)
			})
		}
	}

	t.Run("pick one of several", func(t *testing.T) {
		a := newAgent(t, nil)
		v := a.upload("world", "w.zip", zipOf(t, files{"a/level.dat": lv, "b/level.dat": level(""), "b/x": "b"}))
		if len(v.Inspection.Worlds) != 2 || v.Inspection.Worlds[1].Version != nil {
			t.Fatalf("%+v", v.Inspection)
		}
		b, c := "b", "c"
		same(t, a.unpack(&b, "paper"), files{"server.properties": props, "world/level.dat": level(""), "world/x": "b"})
		if err := a.WriteTar(context.Background(), Request{UploadID: testID, World: &c, Software: "paper"}, io.Discard); err == nil {
			t.Error("unknown world accepted")
		}
	})
}

func TestServer(t *testing.T) {
	lv := level("1.20.4")
	a := newAgent(t, nil)
	v := a.upload("server", "s.tar.gz", tarFiles(t, files{
		"./srv/server.properties": "#Minecraft\nmotd=Hi \\\n  there\nrcon.password=old\nrcon\\.port=1\nenable-rcon=true\nserver-port=25570\nonline\\u002dmode=false\n" +
			"query.port=3\nserver-ip = 1.2.3.4\nlevel-name=main\ndifficulty: hard",
		"./srv/main/level.dat": lv, "./srv/main/session.lock": "", "./srv/main_nether/level.dat": lv, "./srv/main_nether/DIM-1/region/a": "n",
		"./srv/arena/level.dat": lv, "./srv/arena_nether/x": "keep", "./srv/plugins/Backup/old/level.dat": lv,
		"./srv/plugins/A.jar": "jar", "./srv/paper-1.20.4.jar": "server", "./srv/libraries/x.jar": "lib", "./srv/versions/1/x.jar": "v", "./srv/cache/x": "c",
		"./srv/eula.txt": "eula=true", "./srv/user_jvm_args.txt": "-Xmx99G", "./srv/.rcon-cli.env": "password=old", "./srv/ops.json": "[]", "./notes.txt": "n",
	}))
	if v.State != "ready" {
		t.Fatalf("%+v", v.Error)
	}
	if w := v.Inspection.Worlds; len(w) != 2 || w[0].Path != "main" || w[1].Path != "arena" {
		t.Fatalf("%+v", w)
	}
	want := files{"server.properties": "#Minecraft\nmotd=Hi \\\n  there\ndifficulty: hard\nlevel-name=main\n",
		"main/level.dat": lv, "main_nether/level.dat": lv, "main_nether/DIM-1/region/a": "n", "arena/level.dat": lv, "arena_nether/x": "keep",
		"plugins/Backup/old/level.dat": lv, "plugins/A.jar": "jar", "ops.json": "[]"}
	same(t, a.unpack(nil, "paper"), want)
	arena := "arena"
	if got := a.unpack(&arena, "fabric"); !strings.HasSuffix(got["server.properties"], "\nlevel-name=arena\n") || got["arena_nether/x"] != "keep" {
		t.Errorf("%q", got)
	}
	if err := a.WriteTar(context.Background(), Request{UploadID: testID, World: nil, Software: "velocity"}, io.Discard); err == nil {
		t.Error("a server became a proxy")
	}
	fail := errors.New("volume is full")
	if err := a.WriteTar(context.Background(), Request{UploadID: testID, World: nil, Software: "paper"}, writerFunc(func([]byte) (int, error) { return 0, fail })); err != fail {
		t.Error("the archive is blamed for a failed write:", err)
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

func TestServerShapes(t *testing.T) {
	lv := level("1.20.4")
	for _, tt := range []struct {
		name, state, warning string
		in                   files
	}{
		{"no properties", "ready", "default settings", files{"s/world/level.dat": lv, "s/world_nether/level.dat": lv}},
		{"no world", "ready", "creates a new one", files{"server.properties": "motd=x"}},
		{"world missing", "ready", "is missing", files{"server.properties": "level-name=x", "y/level.dat": lv}},
		{"world elsewhere", "ready", "outside its directory", files{"server.properties": "level-name=/srv/world"}},
		{"two servers", "rejected", "more than one server", files{"a/server.properties": "", "b/server.properties": ""}},
		{"only a world", "rejected", "single world", files{"level.dat": lv}},
		{"nothing", "rejected", "not a server", files{"photo.jpg": "x"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			v := newAgent(t, nil).upload("server", "s.zip", zipOf(t, tt.in))
			text := ""
			if v.Error != nil {
				text = v.Error.Message
			} else {
				text = strings.Join(v.Inspection.Warnings, "\n")
			}
			if v.State != tt.state || !strings.Contains(text, tt.warning) {
				t.Errorf("%s: %s", v.State, text)
			}
		})
	}
}

const velocityToml = `
bind = "0.0.0.0:25577"
player-info-forwarding-mode = "MODERN"
forwarding-secret-file = "secrets/fwd.txt"
[servers]
  "Old Lobby" = "localhost:25566"
  skyblock = "192.0.2.11:25567"
  mini = "[2001:db8::1]:25565"
  try = ["skyblock", "old lobby", "gone"]
[forced-hosts]
  "sky.example.com" = ["skyblock"]
  "gone.example.com" = ["gone"]
[advanced]
  compression-threshold = 256
`

func TestProxy(t *testing.T) {
	a := newAgent(t, nil)
	v := a.upload("proxy", "p.zip", zipOf(t, files{"p/velocity.toml": velocityToml, "p/secrets/fwd.txt": "abcdefghijkl\n",
		"p/velocity.jar": "jar", "p/plugins/x.jar": "plugin", "p/server-icon.png": "png"}))
	if v.State != "ready" {
		t.Fatalf("%+v", v.Error)
	}
	got, _ := json.Marshal(v.Inspection.Proxy)
	want := `{"backends":[{"alias":"Old Lobby","address":"localhost","port":25566},{"alias":"skyblock","address":"192.0.2.11","port":25567},` +
		`{"alias":"mini","address":"2001:db8::1","port":25565}],"landing":["skyblock","Old Lobby"],` +
		`"forced_hosts":[{"domain":"sky.example.com","aliases":["skyblock"]}],"forwarding_mode":"modern"}`
	if string(got) != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if len(v.Inspection.Warnings) != 2 {
		t.Error(v.Inspection.Warnings)
	}
	if status, out, _ := a.call("GET", "/v1/uploads/"+testID+"/forwarding-secret", nil, nil); status != 200 || out["secret"] != "abcdefghijkl" {
		t.Error(status, out)
	}
	if _, out, _ := a.call("GET", "/v1/uploads/"+testID, nil, nil); strings.Contains(fmt.Sprint(out), "abcdefghijkl") {
		t.Error("the inspection shows the secret")
	}
	same(t, a.unpack(nil, "velocity"), files{"velocity.toml": velocityToml, "plugins/x.jar": "plugin", "server-icon.png": "png"})

	for name, text := range map[string]string{
		"syntax": "[servers", "mode": `player-info-forwarding-mode = "x"`, "name": "[servers]\n\"a\\nb\" = \"x:1\"", "case": "[servers]\na = \"x:1\"\nA = \"x:2\"",
		"address": "[servers]\na = \"x y:1\"", "port": "[servers]\na = \"x:99999\"", "unquoted": "[servers]\na.b = \"x:1\"",
	} {
		if _, _, _, _, err := readVelocity(text); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	b := newAgent(t, nil)
	v = b.upload("proxy", "p.zip", zipOf(t, files{"velocity.toml": "[servers]\na=\"x:1\"", "forwarding.secret": "s"}))
	if v.State != "ready" || v.Inspection.Proxy.ForwardingMode != "none" {
		t.Errorf("%+v %+v", v, v.Error)
	}
	if status, _, _ := b.call("GET", "/v1/uploads/"+testID+"/forwarding-secret", nil, nil); status != 404 {
		t.Error("a secret without modern forwarding:", status)
	}
}

func TestImportFolder(t *testing.T) {
	lv := level("1.21")
	setup := func(t *testing.T) (*agent, string) {
		a := newAgent(t, nil)
		dir := filepath.Join(a.ImportDir, "srv")
		for name, text := range (files{"server.properties": "", "world/level.dat": lv, "world/session.lock": "x", "world/a": "a"}) {
			os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755)
			os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644)
		}
		return a, dir
	}
	pick := func(a *agent, name string) view {
		a.Helper()
		if status, out := a.create(map[string]any{"content": "server", "folder_item": name}); status != 201 {
			a.Fatal(status, out)
		}
		return a.wait()
	}

	t.Run("copy", func(t *testing.T) {
		a, dir := setup(t)
		os.Symlink("world/a", filepath.Join(dir, "inside")) // stays in the directory
		os.WriteFile(filepath.Join(a.ImportDir, "x.zip"), zipOf(t, files{"server.properties": ""}), 0o644)
		os.WriteFile(filepath.Join(a.ImportDir, "x.txt"), nil, 0o644)
		os.Symlink("/etc", filepath.Join(a.ImportDir, "etc"))
		if _, out, _ := a.call("GET", "/v1/import-folder", nil, nil); len(out["items"].([]any)) != 2 {
			t.Error(out)
		}
		if v := pick(a, "srv"); v.State != "ready" || v.Size != nil {
			t.Fatalf("%+v %+v", v, v.Error)
		}
		want := files{"server.properties": "level-name=world\n", "world/level.dat": lv, "world/a": "a", "inside": "a"}
		same(t, a.unpack(nil, "paper"), want)
		if err := a.Delete(testID); err != nil {
			t.Error(err)
		}
		if _, err := os.Stat(filepath.Join(dir, "world/session.lock")); err != nil {
			t.Error("the import folder was changed:", err)
		}
		if v := pick(a, "x.zip"); v.State != "ready" {
			t.Errorf("%+v", v.Error)
		}
	})
	for name, target := range map[string]string{"link out": "/etc/passwd", "relative link out": "../../../../etc/passwd", "link to a directory": "world", "broken link": "gone"} {
		t.Run(name, func(t *testing.T) {
			a, dir := setup(t)
			os.Symlink(target, filepath.Join(dir, "link"))
			if v := pick(a, "srv"); v.State != "rejected" || v.Error.Code != "archive_invalid" {
				t.Errorf("%+v", v)
			}
		})
	}
	t.Run("pipe", func(t *testing.T) {
		a, dir := setup(t)
		syscall.Mkfifo(filepath.Join(dir, "pipe"), 0o644)
		if v := pick(a, "srv"); v.State != "rejected" {
			t.Errorf("%+v", v)
		}
	})
	t.Run("link added after the inspection", func(t *testing.T) {
		a, dir := setup(t)
		pick(a, "srv")
		os.Remove(filepath.Join(dir, "world/a"))
		os.Symlink("/etc/passwd", filepath.Join(dir, "world/a"))
		var b gobytes.Buffer
		if err := a.WriteTar(context.Background(), Request{UploadID: testID, World: nil, Software: "paper"}, &b); err == nil || strings.Contains(b.String(), "root:") {
			t.Error("followed a link out of the folder:", err)
		}
	})
	t.Run("names", func(t *testing.T) {
		a, _ := setup(t)
		os.Symlink("/etc", filepath.Join(a.ImportDir, "etc"))
		for _, name := range []string{"..", ".", "../srv", "etc", "nothing", "/etc"} {
			if status, _ := a.create(map[string]any{"content": "server", "folder_item": name}); status != 400 && status != 404 {
				t.Errorf("%q: %d", name, status)
			}
		}
	})
	t.Run("server still runs", func(t *testing.T) {
		a, dir := setup(t)
		// A lock of the own process would not count, so another one takes it.
		stop := lockElsewhere(t, filepath.Join(dir, "world/session.lock"))
		defer stop()
		v := pick(a, "srv")
		if v.State != "ready" || !strings.Contains(strings.Join(v.Inspection.Warnings, ""), "still seems to run") {
			t.Fatalf("%+v %+v", v, v.Inspection)
		}
		if err := a.WriteTar(context.Background(), Request{UploadID: testID, World: nil, Software: "paper"}, io.Discard); err == nil {
			t.Error("copied a running world")
		}
		stop()
		if err := a.WriteTar(context.Background(), Request{UploadID: testID, World: nil, Software: "paper"}, io.Discard); err != nil {
			t.Error(err)
		}
	})
}

// FuzzInspect feeds damaged archives to the readers. No input may crash them
// or produce an unsafe path.
func FuzzInspect(f *testing.F) {
	t := &testing.T{}
	in := files{"s/server.properties": "level-name=w", "s/w/level.dat": level("1.21"), "s/w_nether/DIM-1/a": "x", "s/velocity.toml": velocityToml}
	f.Add(zipOf(t, in), true)
	f.Add(tarFiles(t, in), false)
	f.Fuzz(func(t *testing.T, b []byte, isZip bool) {
		file, err := os.CreateTemp(t.TempDir(), "")
		if err != nil {
			t.Fatal(err)
		}
		file.Write(b)
		var src source = &tarSource{file, 1 << 22}
		if isZip {
			if src, err = openZip(file, maxDirectory); err != nil {
				return
			}
		}
		defer src.Close()
		for _, content := range []string{"world", "server", "proxy"} {
			got, err := inspect(context.Background(), src, content, limits{1 << 20, invalid("too large")})
			if err != nil {
				continue
			}
			for _, w := range got.inspection.Worlds {
				m := mapping{plan: got.plan, content: content, from: w.Path, to: "world"}
				walk(context.Background(), src, limits{1 << 20, invalid("too large")}, false, func(e entry, _ io.Reader) error {
					if to := m.dest(e.name); to != "" && !filepath.IsLocal(to) {
						t.Errorf("%q goes to %q", e.name, to)
					}
					return nil
				})
			}
		}
	})
}

// lockElsewhere locks a file in a child process, like a running Java server.
func lockElsewhere(t *testing.T, name string) (stop func()) {
	t.Helper()
	c := exec.Command(os.Args[0], "-test.run=^TestLockHelper$")
	c.Env = append(os.Environ(), "LOCK_FILE="+name)
	in, _ := c.StdinPipe()
	out, _ := c.StdoutPipe()
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(out, make([]byte, 6)); err != nil {
		t.Fatal(err)
	}
	return sync.OnceFunc(func() { in.Close(); c.Wait() })
}

func TestLockHelper(t *testing.T) {
	name := os.Getenv("LOCK_FILE")
	if name == "" {
		t.Skip("used by lockElsewhere")
	}
	f, err := os.OpenFile(name, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.FcntlFlock(f.Fd(), syscall.F_SETLK, &syscall.Flock_t{Type: syscall.F_WRLCK}); err != nil {
		t.Fatal(err)
	}
	defer f.Close() // also keeps the garbage collector from closing it, which would unlock it
	fmt.Print("locked")
	io.Copy(io.Discard, os.Stdin)
}
