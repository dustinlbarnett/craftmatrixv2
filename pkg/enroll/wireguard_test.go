package enroll

import (
	"net/netip"
	"testing"
)

func TestPanelAddress(t *testing.T) {
	for subnet, want := range map[string]string{"10.213.0.0/24": "10.213.0.254", "192.168.0.0/16": "192.168.255.254", "10.0.0.128/25": "10.0.0.254"} {
		if got := PanelAddress(netip.MustParsePrefix(subnet)); got.String() != want {
			t.Errorf("%s: got %s, want %s", subnet, got, want)
		}
	}
}

func TestWireGuardKeyStays(t *testing.T) {
	a, err := NewCA()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := NewCA()
	one, err := a.WireGuardKey()
	two, _ := a.WireGuardKey()
	other, _ := b.WireGuardKey()
	if err != nil || one != two || one == other || one == [32]byte{} {
		t.Error("the key must depend on the CA only", err)
	}
}
