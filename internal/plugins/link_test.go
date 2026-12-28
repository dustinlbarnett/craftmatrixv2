package plugins

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"testing"

	"craftmatrix/internal/lifecycle"
)

func TestPublicAddresses(t *testing.T) {
	for address, want := range map[string]bool{
		"140.82.112.3": true, "2606:50c0:8000::153": true, "::ffff:140.82.112.3": true, "2001:4860:4860::8888": true,
		"127.0.0.1": false, "10.1.2.3": false, "172.17.0.1": false, "192.168.1.1": false, "169.254.169.254": false, "100.100.100.200": false, "0.0.0.0": false,
		"224.0.0.1": false, "255.255.255.255": false, "198.18.0.1": false, "::": false, "::1": false, "::ffff:127.0.0.1": false, "::ffff:10.0.0.1": false, "::7f00:1": false,
		"fe80::1": false, "fd00::1": false, "ff02::1": false, "64:ff9b::a00:1": false, "2002:a00:1::": false, "2001:0:1::1": false,
	} {
		if isPublic(netip.MustParseAddr(address)) != want {
			t.Errorf("%s: want %v", address, want)
		}
	}
	if publicOnly(netip.MustParseAddrPort("140.82.112.3:22")) {
		t.Error("another port is allowed")
	}
}

// links lets f connect to a stand-in under every name, but still refuses
// 127.0.0.2, which takes the place of a private network.
func (f *fixture) openLinks(t *testing.T, handle http.HandlerFunc) {
	site := httptest.NewTLSServer(handle)
	t.Cleanup(site.Close)
	f.links = newLinks(func(a netip.AddrPort) bool { return a.Addr() != netip.MustParseAddr("127.0.0.2") })
	to := f.links.Transport.(*http.Transport)
	dial, here := to.DialContext, site.Listener.Addr().String()
	to.DialContext = func(ctx context.Context, network, address string) (c net.Conn, err error) {
		if strings.HasPrefix(address, "inside.example:") { // a name that leads inside
			return dial(ctx, network, "127.0.0.2:443")
		}
		return dial(ctx, network, here)
	}
	to.TLSClientConfig = site.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	to.TLSClientConfig.ServerName = "example.com"
}

func TestAddonLinks(t *testing.T) {
	f := setup(t)
	f.sites.set(f.sites.addPacks)
	f.openLinks(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/get":
			w.Header().Set("Content-Disposition", `attachment; filename="../My \"trees\".mcaddon"`)
			io.WriteString(w, "content")
		case "/files/trees.mcpack":
			http.Redirect(w, r, "https://cdn.example/object/1", http.StatusFound)
		case "/object/1":
			io.WriteString(w, "content")
		case "/page":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
		case "/large":
			w.Header().Set("Content-Length", "300000000")
		case "/inside":
			http.Redirect(w, r, "https://inside.example/secret", http.StatusFound)
		case "/plain":
			http.Redirect(w, r, "http://example.com/get", http.StatusFound)
		case "/curse":
			http.Redirect(w, r, "https://edge.forgecdn.net/files/1/a.mcaddon", http.StatusFound)
		case "/loop":
			http.Redirect(w, r, "/loop", http.StatusFound)
		default:
			w.WriteHeader(404)
		}
	})
	fetch := func(link string) (string, string) {
		t.Helper()
		file, name, err := f.FetchAddon(context.Background(), lifecycle.AddonDownload{URL: link})
		if err != nil {
			return "", err.Error()
		}
		defer os.Remove(file)
		if b, _ := os.ReadFile(file); string(b) != "content" && !strings.Contains(link, "curseforge") {
			t.Errorf("%s: got %q", link, b)
		}
		return name, ""
	}
	for link, want := range map[string]string{" https://example.com/get ": `My "trees".mcaddon`, "https://example.com/files/trees.mcpack": "trees.mcpack", "https://example.com/object/1": "add-on.mcaddon"} {
		if name, err := fetch(link); name != want {
			t.Errorf("%s: %q %s", link, name, err)
		}
	}
	for link, want := range map[string]string{
		"https://example.com/page": "a web page", "https://example.com/large": "over 250 MB", "https://example.com/none": "error 404", "https://example.com/loop": "without an end",
		"https://inside.example/": "private network", "https://example.com/inside": "private network", "https://example.com/plain": "https://",
		"https://example.com/curse": "do not allow programs", "https://mcpedl.com/some-addon/": "do not allow programs", "https://WWW.curseforge.com./minecraft-bedrock": "do not allow programs",
		"https://www.curseforge.com/api/v1/mods/70/files/7001/download": "do not allow programs",
		"http://example.com/get": "https://", "file:///etc/passwd": "https://", "https://a:b@example.com/get": "password", "https://example.com:8443/get": "port", "https://": "https://", "%": "not a link",
		"https://www.curseforge.com/minecraft-bedrock/addons/70": "needs an API key",
	} {
		if _, err := fetch(link); !strings.Contains(err, want) {
			t.Errorf("%s: %q", link, err)
		}
	}

	// The page of an add-on goes through the API.
	f.key(t)
	for link, want := range map[string]string{"": "Dragons.mcaddon", "/files": "Dragons.mcaddon", "/files/7001": "Dragons.mcaddon", "/download/7002": "", "/files/7003": ""} {
		if name, err := fetch("https://www.curseforge.com/minecraft-bedrock/addons/70" + link); name != want {
			t.Errorf("%s: %q %s", link, name, err)
		}
	}
	if _, err := fetch("https://www.curseforge.com/minecraft-bedrock/addons/other"); !strings.Contains(err, "add-on on CurseForge") {
		t.Error(err)
	}
	f.sites.set(func() { f.sites.noSearch = true })
	if _, err := fetch("https://www.curseforge.com/minecraft-bedrock/addons/70"); !strings.Contains(err, "API key that can search") {
		t.Error(err)
	}
}
