package updates

import (
	"context"
	"os"
	"testing"
)

// TestLive asks the real sites. Set CRAFTMATRIX_LIVE_SITES to run it.
func TestLive(t *testing.T) {
	if os.Getenv("CRAFTMATRIX_LIVE_SITES") == "" {
		t.Skip("set CRAFTMATRIX_LIVE_SITES to ask the real sites")
	}
	s, ctx := newSites(RealSites, "version-check-test/1.0"), context.Background()
	for software, version := range map[string]string{"paper": "1.21.11", "fabric": "1.21.11", "forge": "1.21.11", "neoforge": "1.21.1", "velocity": ""} {
		t.Run(software, func(t *testing.T) {
			all, err := s.releases(ctx, software, version)
			if err != nil || len(all) == 0 {
				t.Error("releases:", all, err)
			}
			b, ok, err := s.newest(ctx, software, version)
			if err != nil || !ok {
				t.Error("newest:", b, err)
			}
			t.Log(all, b.label(software))
		})
	}
	if n, err := s.java(ctx, "1.21.11"); err != nil || n != 21 {
		t.Error("java:", n, err)
	}
	v, err := s.ownLatest(ctx, "0.1.0")
	if err != nil {
		t.Error("own version:", err)
	}
	t.Logf("own version: %q", v)
}
