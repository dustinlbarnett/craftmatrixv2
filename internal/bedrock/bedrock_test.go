package bedrock

import "testing"

func TestCheckProperty(t *testing.T) {
	for _, x := range []struct {
		name, value string
		ok          bool
	}{
		{"allow-cheats", "true", true},
		{"allow-cheats", "yes", false},
		{"tick-distance", "4", true},
		{"tick-distance", "NaN", false},
		{"level-type", "FLAT", true},
		{"server-build-radius-ratio", "Disabled", true},
		{"server-build-radius-ratio", "off", false},
		{"server-port", "1", false},
		{"allow-inbound-script-debugging", "true", false},
	} {
		if got := CheckProperty(x.name, x.value); (got == "") != x.ok {
			t.Errorf("%s=%s: %q", x.name, x.value, got)
		}
	}
}

func TestVersion(t *testing.T) {
	if VersionOf(Download("1.26.71.1")) != "1.26.71.1" || VersionOf("https://example.com/bedrock-server-1.26.71.1.zip") != "" {
		t.Error("the version of an address is wrong")
	}
	for s, ok := range map[string]bool{"1.26.71.1": true, "26.60.1": true, "1.26": false, "1.26.71.1; rm": false, "": false} {
		if IsVersion(s) != ok {
			t.Errorf("IsVersion(%q) is %v", s, !ok)
		}
	}
}

func TestGamertag(t *testing.T) {
	for s, ok := range map[string]bool{"Steve": true, "Big Alex 77": true, "Ünal#1234": true, " x": false, "a\"b": false, "a\nb": false, "": false, "abcdefghijklmnopqrstu": false} {
		if IsGamertag(s) != ok {
			t.Errorf("IsGamertag(%q) is %v", s, !ok)
		}
	}
}
