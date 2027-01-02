package ops

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"

	"craftmatrix/internal/agent/core"
)

// Record is what the agent remembers about an instance. It lets the agent
// start servers after a reboot and undo a change, both without the control plane.
type Record struct {
	ID      string       `json:"id"`
	Spec    Spec         `json:"spec"`
	Desired string       `json:"desired"` // running or stopped
	Proxy   *ProxyConfig `json:"proxy,omitempty"`
	Staged  *Staged      `json:"staged,omitempty"`
	// Deploying is set until the first health check passes. An interrupted
	// deployment is removed when the agent starts.
	Deploying     bool   `json:"deploying,omitempty"`
	VolumeCreated bool   `json:"volume_created,omitempty"` // by this deployment
	Trial         *Trial `json:"trial,omitempty"`
	// SavesPaused is set while a backup copies a running server.
	SavesPaused bool `json:"saves_paused,omitempty"`
	// Replaced is set while the volume still has the files from before a
	// restore or a new world that worked.
	Replaced bool `json:"replaced,omitempty"`
}

// Trial describes a change that has not passed its health check yet, with
// everything needed to undo it.
type Trial struct {
	Start    bool         `json:"start"`    // the action ends with a running server
	Stopping bool         `json:"stopping"` // the old server was asked to end
	Stopped  bool         `json:"stopped"`  // the old server has ended
	Started  bool         `json:"started"`  // the server may have run with the change
	Replaced bool         `json:"replaced"` // the old container was renamed
	Files    []Undo       `json:"files,omitempty"`
	Plugins  *PluginState `json:"plugins,omitempty"` // the list before the change
	Texts    []string     `json:"texts,omitempty"`   // waiting files that were written
	Restore  *Restore     `json:"restore,omitempty"` // a backup was at least partly unpacked
	World    bool         `json:"world,omitempty"`   // the same for a new world
	Part     bool         `json:"part,omitempty"`    // and for some files of a backup
	Pack     bool         `json:"pack,omitempty"`    // and for the files of a modpack
}

// Undo is the content of a file before a change, or nil if it did not exist.
type Undo struct {
	Path string  `json:"path"`
	Text *string `json:"text"`
}

func (t *Trial) changed() bool {
	return t.Replaced || len(t.Files) > 0 || t.Plugins != nil || t.aside()
}

// aside reports whether files from before the change may still be in the volume.
func (t *Trial) aside() bool { return t.replaces() || t.Pack }

// replaces reports whether undoing the change also brings files back that it
// moved aside.
func (t *Trial) replaces() bool { return t.Restore != nil || t.World || t.Part }

// PluginState is kept by volume, because it stays true when the instance is
// removed and its volume is used again.
type PluginState struct {
	Revision int          `json:"revision"`
	Files    []PluginFile `json:"files"`
}

type PluginFile struct {
	FileName string `json:"file_name"`
	SHA256   string `json:"sha256"`
	Enabled  bool   `json:"enabled"`
	Folder   string `json:"folder,omitempty"` // inside pluginDir, empty for that folder itself
}

// geyserExtensions is where Geyser loads its own plugins from, in pluginDir.
const geyserExtensions = "Geyser-Velocity/extensions"

// file is the path in pluginDir while the plugin is on.
func (p PluginFile) file() string { return path.Join(p.Folder, p.FileName) }

func (p PluginFile) onDisk() string {
	if p.Enabled {
		return p.file()
	}
	return p.file() + ".disabled"
}

// Staged is a plugin list that waits for the next start.
type Staged struct {
	Revision int          `json:"revision"`
	Plugins  []PluginFile `json:"plugins"`
}

// texts are the versions of a settings file that are kept on the host.
type texts struct {
	Waiting  *string `json:"waiting,omitempty"`
	Previous *string `json:"previous,omitempty"`
	Failed   *string `json:"failed,omitempty"`
}

// versions names the texts that exist, in a fixed order.
func (t texts) versions() []string {
	out := []string{}
	for _, v := range []struct {
		name string
		text *string
	}{{"failed", t.Failed}, {"previous", t.Previous}, {"waiting", t.Waiting}} {
		if v.text != nil {
			out = append(out, v.name)
		}
	}
	return out
}

// store keeps all records in the agent's state folder.
type store struct {
	dir     string
	mu      sync.Mutex
	records map[string]Record
}

func openStore(dir string) (*store, error) {
	s := &store{dir: dir, records: map[string]Record{}}
	for _, d := range []string{"instances", "volumes", "texts", "plugins"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o700); err != nil {
			return nil, err
		}
	}
	files, err := filepath.Glob(filepath.Join(dir, "instances", "*.json"))
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		var r Record
		// Carrying on without a record could lose track of a server.
		if err := core.ReadJSONFile(f, &r); err != nil {
			return nil, err
		}
		s.records[r.ID] = r
	}
	return s, nil
}

func (s *store) get(id string) (Record, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.records[id]
	return r, ok
}

func (s *store) all() []Record {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Record, 0, len(s.records))
	for _, r := range s.records {
		out = append(out, r)
	}
	return out
}

func (s *store) put(r Record) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := core.WriteJSONFile(filepath.Join(s.dir, "instances", r.ID+".json"), r); err != nil {
		return err
	}
	s.records[r.ID] = r
	return nil
}

// setPaused changes only this field, because it also runs next to operations.
func (s *store) setPaused(id string, paused bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.records[id]
	if !ok || r.SavesPaused == paused {
		return nil
	}
	r.SavesPaused = paused
	if err := core.WriteJSONFile(filepath.Join(s.dir, "instances", id+".json"), r); err != nil {
		return err
	}
	s.records[id] = r
	return nil
}

func (s *store) remove(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	os.Remove(filepath.Join(s.dir, "texts", id+".json"))
	if err := os.Remove(filepath.Join(s.dir, "instances", id+".json")); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	delete(s.records, id)
	return nil
}

func (s *store) plugins(volume string) (p PluginState, err error) {
	err = core.ReadJSONFile(filepath.Join(s.dir, "volumes", volume+".json"), &p)
	if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	return p, err
}

func (s *store) setPlugins(volume string, p PluginState) error {
	return core.WriteJSONFile(filepath.Join(s.dir, "volumes", volume+".json"), p)
}

func (s *store) forgetVolume(volume string) {
	os.Remove(filepath.Join(s.dir, "volumes", volume+".json"))
}

// pluginStates returns the lists of all volumes, also detached ones.
func (s *store) pluginStates() (out []PluginState, err error) {
	files, err := filepath.Glob(filepath.Join(s.dir, "volumes", "*.json"))
	for _, f := range files {
		p, e := s.plugins(strings.TrimSuffix(filepath.Base(f), ".json"))
		if e != nil {
			return nil, e
		}
		out = append(out, p)
	}
	return out, err
}

func (s *store) texts(id string) (map[string]texts, error) {
	t := map[string]texts{}
	err := core.ReadJSONFile(filepath.Join(s.dir, "texts", id+".json"), &t)
	if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	return t, err
}

func (s *store) setTexts(id string, t map[string]texts) error {
	for k, v := range t {
		if v == (texts{}) {
			delete(t, k)
		}
	}
	return core.WriteJSONFile(filepath.Join(s.dir, "texts", id+".json"), t)
}
