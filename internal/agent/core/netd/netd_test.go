package netd

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"craftmatrix/internal/agent/core"
)

func TestRules(t *testing.T) {
	c := core.Config{Listen: ":9443", Network: "wireguard", Subnet: "10.213.0.0/24", BackendPortMin: 25600, BackendPortMax: 25699}
	for name, x := range map[string]struct {
		change func(*core.Config)
		want   []string
	}{
		"wireguard":   {func(*core.Config) {}, []string{`tcp dport 25600-25699 iifname != "craftmatrix0" drop`}},
		"shared":      {func(c *core.Config) { c.Network, c.Subnet = "shared", "10.0.0.7/16" }, []string{"tcp dport 25600-25699 meta nfproto ipv6 drop", "ip saddr != 10.0.0.0/16 drop"}},
		"shared IPv6": {func(c *core.Config) { c.Network, c.Subnet = "shared", "fd00::/64" }, []string{"meta nfproto ipv4 drop", "ip6 saddr != fd00::/64 drop"}},
		"limited": {func(c *core.Config) { c.ControlPlane = []string{"192.0.2.1", "198.51.100.0/24"} }, []string{"tcp dport 9443 ip saddr != { 192.0.2.1/32, 198.51.100.0/24 } drop", "tcp dport 9443 meta nfproto ipv6 drop",
			`tcp dport 9443 iifname "craftmatrix0" ip saddr 10.213.0.254 accept`}},
	} {
		c := c
		x.change(&c)
		rules, err := Rules(c)
		if err != nil {
			t.Fatal(name, err)
		}
		for _, w := range append(x.want, "hook prerouting priority -300", `iifname "lo" accept`) {
			if !strings.Contains(rules, w) {
				t.Errorf("%s: the rules lack %q:\n%s", name, w, rules)
			}
		}
		// nft itself is the best judge, where it is installed.
		if _, err := exec.LookPath("nft"); err == nil && os.Geteuid() == 0 {
			n := exec.Command("nft", "-c", "-f", "-")
			n.Stdin = strings.NewReader(rules)
			if out, err := n.CombinedOutput(); err != nil {
				t.Errorf("%s: %v %s", name, err, out)
			}
		}
	}
	c.ControlPlane = []string{"panel.example"}
	if _, err := Rules(c); err == nil {
		t.Error("a name was accepted as an address")
	}
}
