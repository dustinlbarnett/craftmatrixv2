package install

import (
	"net/netip"
	"testing"
)

func TestFreeRange(t *testing.T) {
	for _, x := range []struct {
		file  string
		first int
		need  bool
	}{{"", 524288, true}, {"ann:100000:65536\n", 524288, true}, {"ann:524288:65536\nbob:589824:65536\n", 655360, true},
		{"craftmatrix:200000:65536\n", 0, false}, {"999:200000:65536\n", 0, false}, {"craftmatrix:600000:10\n", 600010, true}} {
		if first, need := freeRange(x.file, "craftmatrix", "999"); first != x.first || need != x.need {
			t.Errorf("%q: %d %v", x.file, first, need)
		}
	}
}

func TestParseRoute(t *testing.T) {
	p, dev, ok := parseRoute("eth0\t0000A8C0\t00000000\t0001\t0\t0\t0\t00FFFFFF\t0\t0\t0")
	if !ok || dev != "eth0" || p != netip.MustParsePrefix("192.168.0.0/24") {
		t.Error(p, dev, ok)
	}
	if _, _, ok := parseRoute("Iface\tDestination\tGateway \tFlags\tRefCnt\tUse\tMetric\tMask\t\tMTU\tWindow\tIRTT"); ok {
		t.Error("the heading is not a route")
	}
}
