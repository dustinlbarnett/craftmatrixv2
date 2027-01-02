package ops

import (
	"fmt"
	"testing"
)

func TestTilePath(t *testing.T) {
	for _, c := range []struct {
		x, z int
		want string
	}{{0, 0, "x0/z0.png"}, {-1, 2, "x-1/z2.png"}, {12, -305, "x1/2/z-3/0/5.png"}} {
		if got := tilePath(c.x, c.z); got != c.want {
			t.Errorf("%d, %d: %s, want %s", c.x, c.z, got, c.want)
		}
	}
}

func TestPlayersOn(t *testing.T) {
	got := playersOn("overworld", []byte(`{"players":[
		{"uuid":"a","name":"Alex","foreign":false,"position":{"x":1.26,"y":64,"z":-3},"rotation":{"pitch":1,"yaw":-90.04,"roll":0}},
		{"uuid":"b","name":"Steve","foreign":true,"position":{"x":1,"y":64,"z":-3}}, {"uuid":"c"}]}`))
	if s := fmt.Sprint(got); s != "[{Alex a overworld 1.3 64 -3 -90}]" {
		t.Error(s)
	}
	if got := playersOn("overworld", []byte(`{"players":[{"uuid"`)); got != nil {
		t.Error("half a file", got)
	}
}

func TestMapFilesAreManaged(t *testing.T) {
	r := rules{"plugins/BlueMap/": {accessRead, "platform"}}
	for p, want := range map[string]string{"plugins/BlueMap": "read", "plugins/BlueMap/core.conf": "read", "plugins/BlueMapper/a": "full", ".craftmatrix-map/maps.json": "none"} {
		if got := r.of(p).access; got != want {
			t.Errorf("%s: %s, want %s", p, got, want)
		}
	}
}
