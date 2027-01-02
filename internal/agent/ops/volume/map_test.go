package volume

import (
	"archive/zip"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMap(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("the tool gives files to another user, so this needs root")
	}
	const settings = "plugins/BlueMap"
	run := func(dir, op string) error {
		_, err := Perform(dir, "", Request{Op: op, Dir: settings, File: "blue.jar", Names: []string{"my world"}})
		return err
	}
	// BlueMap 5.11 and newer have masks.
	jar := func(dir, class string) {
		f, err := os.Create(filepath.Join(dir, "blue.jar"))
		if err != nil {
			t.Fatal(err)
		}
		z := zip.NewWriter(f)
		_, err = z.Create("de/bluecolored/bluemap/common/config/" + class)
		if err := errors.Join(err, z.Close(), f.Close()); err != nil {
			t.Fatal(err)
		}
	}
	text := func(dir, p string) string {
		b, _ := os.ReadFile(filepath.Join(dir, p))
		return string(b)
	}
	for _, c := range []struct {
		name, worlds string
		folders      []string
	}{
		{"before the first start", `[{"id":"overworld","dimension":"minecraft:overworld"}]`, nil},
		{"Paper before 26.1", `[{"id":"overworld","dimension":"minecraft:overworld"},{"id":"the_nether","dimension":"minecraft:the_nether"},{"id":"the_end","dimension":"minecraft:the_end"}]`,
			[]string{"my world/region", "my world_nether/DIM-1/region", "my world_the_end/DIM1/region"}},
		{"mods", `[{"id":"overworld","dimension":"minecraft:overworld"},{"id":"the_nether","dimension":"minecraft:the_nether"},{"id":"twilight_twilight_forest","dimension":"twilight:twilight_forest"},{"id":"x_a_b","dimension":"x:a/b"}]`,
			[]string{"my world/region", "my world/DIM-1/data", "my world/dimensions/twilight/twilight_forest/region", "my world/dimensions/x/a/b/region", "my world/dimensions/x/empty/data"}},
		{"since 26.1", `[{"id":"overworld","dimension":"minecraft:overworld"},{"id":"the_nether","dimension":"minecraft:the_nether"}]`,
			[]string{"my world/dimensions/minecraft/overworld/region", "my world/dimensions/minecraft/the_nether/region"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			jar(dir, "mask/BoxMaskConfig.class")
			for _, f := range append(c.folders, settings+"/maps") {
				if err := os.MkdirAll(filepath.Join(dir, f), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			old := filepath.Join(dir, settings, "maps/old.conf")
			if err := os.WriteFile(old, nil, 0o644); err != nil {
				t.Fatal(err)
			}
			if err := run(dir, "map"); err != nil {
				t.Fatal(err)
			}
			if got := text(dir, MapList); got != c.worlds {
				t.Errorf("worlds\n%s\nwant\n%s", got, c.worlds)
			}
			if _, err := os.Stat(old); err == nil {
				t.Error("the settings of a world that is gone are still there")
			}
			for p, want := range map[string]string{"core.conf": "accept-download: true", "webserver.conf": "enabled: false", "maps/overworld.conf": "enable-hires: false"} {
				if !strings.Contains(text(dir, settings+"/"+p), want) {
					t.Errorf("%s lacks %s", p, want)
				}
			}
			if c.name == "Paper before 26.1" && !strings.Contains(text(dir, settings+"/maps/the_nether.conf"), `world: "my world_nether"`) {
				t.Error("the Nether is looked for in the wrong folder")
			}
			if nether := "/maps/the_nether.conf"; strings.Contains(c.worlds, "the_nether") {
				if s := text(dir, settings+nether); !strings.Contains(s, "render-mask:") || strings.Contains(s, "\nmax-y") {
					t.Error("with masks", s)
				}
				jar(dir, "MapConfig.class")
				if err := run(dir, "map"); err != nil {
					t.Fatal(err)
				}
				if s := text(dir, settings+nether); strings.Contains(s, "render-mask:") || !strings.Contains(s, "\nmax-y: 89") {
					t.Error("without masks", s)
				}
			}
			if err := run(dir, "unmap"); err != nil {
				t.Fatal(err)
			}
			for _, p := range []string{MapDir, settings} {
				if _, err := os.Stat(filepath.Join(dir, p)); err == nil {
					t.Error(p + " is still there")
				}
			}
		})
	}

	dir, outside := t.TempDir(), t.TempDir()
	jar(dir, "MapConfig.class")
	if err := os.WriteFile(outside+"/keep", nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, dir+"/plugins"); err != nil {
		t.Fatal(err)
	}
	if run(dir, "map") == nil {
		t.Error("wrote settings through a link")
	}
	if err := os.Symlink(outside, dir+"/"+MapDir); err != nil {
		t.Fatal(err)
	}
	_ = run(dir, "unmap")
	if _, err := os.Stat(outside + "/keep"); err != nil {
		t.Error("deleted what a link leads to")
	}
}
