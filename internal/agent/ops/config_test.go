package ops

import (
	"slices"
	"strings"
	"testing"
)

const testSecret = "0123456789abcdef"

func ptr[T any](v T) *T { return &v }

func changed(t *testing.T, edits []edit, name string) string {
	t.Helper()
	for _, e := range edits {
		if e.Path == name && e.Text != nil {
			return *e.Text
		}
	}
	t.Fatalf("%s is not changed", name)
	return ""
}

func TestRefusedPlayerChanges(t *testing.T) {
	ban := playerChange{Action: "ban", Name: "Steve", Reason: "Used an unknown exploit"}
	for _, x := range []struct {
		out  string
		c    playerChange
		want bool
	}{
		{"Banned Steve: Used an unknown exploit", ban, false},
		{"Added Terror123 to the whitelist", playerChange{Action: "whitelist_add", Name: "terror123"}, false},
		{"That player does not exist", ban, true},
		{"That player does not exist", playerChange{Action: "ban", Name: "Terror123", Reason: "error"}, true},
		{"Unknown or incomplete command, see below for error\nban Steve<--[HERE]", ban, true},
	} {
		if got := refused(x.out, x.c); got != x.want {
			t.Errorf("%q for %+v: %v", x.out, x.c, got)
		}
	}
}

func has(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(text, p) {
			t.Errorf("no %q in:\n%s", p, text)
		}
	}
}

func TestChangesSaving(t *testing.T) {
	for line, want := range map[string]bool{"save-on": true, "/minecraft:save-all flush": true, "SAVE resume": true, "say save-on": false, "savefile": false, "list": false} {
		if changesSaving(line) != want {
			t.Errorf("%q: want %v", line, want)
		}
	}
}

func TestServerConfig(t *testing.T) {
	behind := Spec{Kind: "server", Software: "paper", MinecraftVersion: ptr("1.21.4"), ForwardingSecret: ptr(testSecret)}
	alone := behind
	alone.ForwardingSecret = nil

	// Comments and settings of others stay.
	files := map[string]string{"config/paper-global.yml": "# mine\nproxies:\n  velocity:\n    enabled: false # off\n    secret: ''\n  bungee-cord:\n    online-mode: true\nother: 1\n",
		"spigot.yml": "settings:\n  bungeecord: true\n"}
	e, err := serverConfig(behind, files)
	if err != nil {
		t.Fatal(err)
	}
	text := changed(t, e, "config/paper-global.yml")
	has(t, text, "# mine", "enabled: true", "secret: "+testSecret, "bungee-cord", "other: 1")
	has(t, changed(t, e, "spigot.yml"), "bungeecord: false")
	files["config/paper-global.yml"], files["spigot.yml"] = text, changed(t, e, "spigot.yml")
	if e, err := serverConfig(behind, files); err != nil || len(e) != 0 {
		t.Error("a second pass changes something:", e, err)
	}
	e, err = serverConfig(alone, files)
	if err != nil {
		t.Fatal(err)
	}
	text = changed(t, e, "config/paper-global.yml")
	has(t, text, "enabled: false")
	if strings.Contains(text, testSecret) {
		t.Error("the secret stays after the server left the proxy")
	}

	behind.MinecraftVersion = ptr("1.18.2")
	e, _ = serverConfig(behind, map[string]string{})
	has(t, changed(t, e, "paper.yml"), "velocity-support", "enabled: true")
	behind.Software, behind.MinecraftVersion = "fabric", ptr("1.21.4")
	e, _ = serverConfig(behind, map[string]string{})
	has(t, changed(t, e, "config/FabricProxy-Lite.toml"), "hackOnlineMode = true", testSecret)
	behind.Software = "forge"
	e, _ = serverConfig(behind, map[string]string{})
	has(t, changed(t, e, "config/proxy-compatible-forge.toml"), "enabled = true", testSecret)
	behind.Software = "neoforge"
	e, _ = serverConfig(behind, map[string]string{})
	has(t, changed(t, e, "config/proxy-compatible-forge.toml"), "enabled = true", testSecret)

	if _, err := serverConfig(Spec{Kind: "server", Software: "paper", ForwardingSecret: ptr(testSecret)}, map[string]string{"config/paper-global.yml": "a: [1"}); err == nil {
		t.Error("a damaged file was overwritten")
	}
}

func TestProxyConfig(t *testing.T) {
	s := Spec{Kind: "proxy", Software: "velocity", ForwardingSecret: ptr(testSecret), Settings: Settings{MOTD: ptr(`a "b" \ c`)}}
	c := &ProxyConfig{ForwardingSecret: "new-secret-123456", Backends: []Backend{{Alias: "b.c", Address: "fd00::1", Port: 25600, DefaultOrder: ptr(2)},
		{Alias: "a", Address: "cm-x", Port: 25565, DefaultOrder: ptr(1)}, {Alias: "hidden", Address: "cm-y", Port: 25565}}}
	e, err := proxyConfig(s, c, map[string]string{velocityFile: "config-version = \"2.7\"\nonline-mode = false\nforwarding-secret = \"old\"\n[servers]\nold = \"1.2.3.4:1\"\ntry = [\"old\"]\n[advanced]\ncompression-level = 5\n"})
	if err != nil {
		t.Fatal(err)
	}
	text := changed(t, e, velocityFile)
	has(t, text, `online-mode = true`, `"b.c" = "[fd00::1]:25600"`, `try = ["a", "b.c"]`, "compression-level = 5", `hidden = "cm-y:25565"`)
	if strings.Contains(text, "old") {
		t.Error("old entries stay:", text)
	}
	if got := changed(t, e, secretFile); got != "new-secret-123456" {
		t.Error("secret:", got)
	}
	for _, bad := range []Backend{{Alias: "TRY", Address: "x"}, {Alias: "A", Address: "x"}, {Alias: "n", Address: "x\" y"}, {Alias: "n"}} {
		if checkProxyConfig(ProxyConfig{Backends: []Backend{{Alias: "a", Address: "x"}, bad}}) == nil {
			t.Errorf("%+v was accepted", bad)
		}
	}
}

func TestGeyserConfig(t *testing.T) {
	s := Spec{Kind: "proxy", Software: "velocity", ForwardingSecret: ptr(testSecret)}
	files := map[string]string{geyserFile: "# mine\nbedrock:\n  port: 1\n  transport: both\n  signaling:\n    advertise-addresses: []\nmotd:\n  primary-motd: Hi\n"}
	if slices.Contains(managedFiles(s), geyserFile) {
		t.Error("a proxy without Bedrock players has settings of Geyser")
	}
	s.Network.Bedrock = &BedrockAccess{Port: 19140, Addresses: []string{"play.example.com", "192.168.1.5"}}
	if !slices.Contains(managedFiles(s), geyserFile) || slices.Contains(forwardingFiles["velocity"], geyserFile) {
		t.Error("the settings of Geyser are not read")
	}
	for name, before := range map[string]map[string]string{"old": files, "new": {}} {
		e, err := proxyConfig(s, nil, before)
		if err != nil {
			t.Fatal(err)
		}
		text := changed(t, e, geyserFile)
		has(t, text, "port: 19140", "transport: nethernet", "- play.example.com", "- 192.168.1.5", "auth-type: floodgate")
		if name == "old" {
			has(t, text, "# mine", "primary-motd: Hi")
		}
		if again, err := geyserConfig(text, *s.Network.Bedrock); err != nil || again != text {
			t.Error("a second pass changes something:", err, again)
		}
	}
}

func TestBedrockAccess(t *testing.T) {
	s := portSpec("velocity", "a", 25565)
	s.Kind, s.Image, s.Network.Bedrock = "proxy", "docker.io/itzg/mc-proxy:java25", &BedrockAccess{Port: 19132, Addresses: []string{"play.example.com"}}
	if err := s.validate(); err != nil {
		t.Error(err)
	}
	if want := []port{{25565, 25565, false}, {19132, 19132, true}}; !slices.Equal(s.ports(), want) {
		t.Error(s.ports())
	}
	for name, change := range map[string]func(*Spec){
		"a server":          func(s *Spec) { s.Kind, s.Software = "server", "paper" },
		"the Java port":     func(s *Spec) { s.Network.Bedrock.Port = 25565 },
		"no address":        func(s *Spec) { s.Network.Bedrock.Addresses = nil },
		"a bad address":     func(s *Spec) { s.Network.Bedrock.Addresses = []string{"a\nb"} },
		"a proxy in hiding": func(s *Spec) { s.Network.Bind = "none" },
	} {
		x := s
		b := *s.Network.Bedrock
		x.Network.Bedrock = &b
		change(&x)
		if x.validate() == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestEditable(t *testing.T) {
	for p, want := range map[string]bool{"bukkit.yml": true, "config/paper-global.yml": true, "plugins/A/lang/en.yml": true, "server.properties": false, "velocity.toml": false,
		"forwarding.secret": false, "ops.json": false, ".rcon-cli.yaml": false, "plugins/.hidden/a.yml": false, "plugins/a.jar": false, "world/level.dat": false} {
		if editable(p) != want {
			t.Errorf("%s: %v", p, !want)
		}
	}
	if s := putSecret(hideSecret("secret: "+testSecret, testSecret), testSecret); s != "secret: "+testSecret {
		t.Error(s)
	}
	if strings.Contains(hideSecret("secret: "+testSecret, testSecret), testSecret) {
		t.Error("the secret is visible")
	}
}

func TestMiniMessage(t *testing.T) {
	for in, want := range map[string]string{
		"Welcome <red>all":     "Welcome <red>all",
		"§aHi §lyou§r there":   "<reset><green>Hi <bold>you<reset> there",
		"§x§F§f§0§0§1§1Hot§C!": "<reset><#Ff0011>Hot<reset><red>!",
		"a§zb§":                "ab",
	} {
		if got := miniMessage(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

func TestSpec(t *testing.T) {
	good := func() Spec {
		s := Spec{Kind: "server", Software: "paper", Image: "docker.io/itzg/minecraft-server:java21@sha256:" + strings.Repeat("a", 64), VolumeName: "cm-lobby", MemoryMB: 2048}
		s.Network.Bind, s.Network.HostPort = "public", ptr(25565)
		return s
	}
	if err := good().validate(); err != nil {
		t.Error(err)
	}
	for name, change := range map[string]func(*Spec){
		"a folder as volume":  func(s *Spec) { s.VolumeName = "/etc" },
		"options in the name": func(s *Spec) { s.VolumeName = "a:ro" },
		"velocity server":     func(s *Spec) { s.Software = "velocity" },
		"an image option":     func(s *Spec) { s.Image = "--privileged" },
		"no port":             func(s *Spec) { s.Network.HostPort = nil },
		"a short secret":      func(s *Spec) { s.ForwardingSecret = ptr("short") },
		"two lines":           func(s *Spec) { s.Settings.MOTD = ptr("a\nonline-mode=false") },
		"account checks":      func(s *Spec) { s.Settings.Properties = map[string]string{"Online-Mode": "false"} },
		"a second whitelist":  func(s *Spec) { s.Settings.Properties = map[string]string{"enforce-whitelist": "true"} },
		"a smuggled entry":    func(s *Spec) { s.Settings.Properties = map[string]string{"pvp": "true\nonline-mode=false"} },
		"a loader for Paper":  func(s *Spec) { s.LoaderVersion = "0.16.9" },
		"options as a loader": func(s *Spec) { s.Software, s.LoaderVersion = "fabric", "1 --help" },
	} {
		s := good()
		change(&s)
		if s.validate() == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	for software, want := range map[string]string{"fabric": "FABRIC_LOADER_VERSION=47.4.10", "forge": "FORGE_VERSION=47.4.10", "neoforge": "NEOFORGE_VERSION=47.4.10"} {
		s := good()
		s.Software, s.LoaderVersion = software, "47.4.10"
		if err := s.validate(); err != nil || !slices.Contains(s.env(), want) || !slices.Contains(s.env(), "TYPE="+strings.ToUpper(software)) || s.pluginDir() != "mods" {
			t.Errorf("%s: %v %v", software, err, s.env())
		}
	}
	for mb, most := range map[int]int{512: 256, 2048: 1600, 8192: 6144, 32768: 30720} {
		if h := heap(mb); h <= 0 || h > most {
			t.Errorf("heap(%d) = %d", mb, h)
		}
	}
	// Java does not start if the first heap is larger than the whole one.
	for mb, want := range map[int]string{256: "INIT_MEMORY=128M", 512: "INIT_MEMORY=256M", 4096: "INIT_MEMORY=512M"} {
		s := good()
		s.MemoryMB = mb
		if env := s.env(); !slices.Contains(env, want) || !slices.Contains(env, javaOptions) {
			t.Errorf("%d MB: %v", mb, env)
		}
	}
}
