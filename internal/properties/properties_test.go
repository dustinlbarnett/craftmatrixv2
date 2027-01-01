package properties

import "testing"

func TestLocked(t *testing.T) {
	for name, want := range map[string]string{
		"spawn-protection": "", "level-type": "", "motd": "has its own field", "enforce-whitelist": "has its own field", "level-seed": "has its own field",
		"Online-Mode": "is controlled by the platform", "rcon.password": "is controlled by the platform", "enable-query": "is controlled by the platform",
	} {
		if got := Locked(name); got != want {
			t.Errorf("%s: got %q, want %q", name, got, want)
		}
	}
}

func TestValid(t *testing.T) {
	for name, want := range map[string]bool{"spawn-protection": true, "a.b_c": true, "": false, "_foo": false, "a b": false, "a=b": false, "a\nb": false, "é": false} {
		if Valid(name) != want {
			t.Errorf("%q: want %v", name, want)
		}
	}
}
