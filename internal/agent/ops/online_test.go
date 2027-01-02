package ops

import (
	"reflect"
	"testing"
)

const id1, id2 = " (ee5b2a14-ea6f-3faa-961e-549d4d266aaa)", " (5627dd98-e6be-3c21-b8a8-e92344183641)"

func TestJavaOnline(t *testing.T) {
	for _, x := range []struct {
		out    string
		online int
		names  []string
	}{
		{"There are 2 of a max of 20 players online: Alex_77" + id1 + ", .Steve" + id2, 2, []string{"Alex_77", ".Steve"}},
		{"There are 0 of a max of 20 players online: ", 0, []string{}},
		{"There are 1 of a max 20 players online: Alex" + id1, 1, []string{"Alex"}},                  // 1.13
		{"There are 2/20 players online:Alex" + id1 + ", Steve" + id2, 2, []string{"Alex", "Steve"}}, // 1.12
		{"There are 2 of a max of 20 players online: Alex" + id1 + ", Steve (5627dd98-e6", 2, []string{"Alex"}},
	} {
		if p, ok := javaOnline(x.out); !ok || p.Online != x.online || !reflect.DeepEqual(p.Names, x.names) {
			t.Errorf("%q: %v %v", x.out, p, ok)
		}
	}
	if _, ok := javaOnline("Unknown or incomplete command, see below for error"); ok {
		t.Error("an error counts as an answer")
	}
}

func TestBedrockOnline(t *testing.T) {
	head := "[2027-01-01 19:42:24:193 INFO] There are 2/10 players online:"
	for _, x := range []struct {
		lines  []string
		ok     bool
		online int
		names  []string
	}{
		{[]string{"[INFO] Saving", head, "Steve, Name With Space", ""}, true, 2, []string{"Steve", "Name With Space"}},
		{[]string{"[2027-01-01 19:42:24:193 INFO] There are 0/10 players online:", ""}, true, 0, []string{}},
		{[]string{head}, false, 2, []string{}},
		{[]string{head, "[INFO] Running AutoCompaction..."}, true, 2, []string{}},
	} {
		if p, ok := bedrockOnline(x.lines); ok != x.ok || p.Online != x.online || !reflect.DeepEqual(p.Names, x.names) {
			t.Errorf("%q: %v %v", x.lines, p, ok)
		}
	}
	if p, ok := bedrockOnline([]string{"nothing"}); ok || p.Names != nil {
		t.Error(p, ok)
	}
}

func TestKickCommand(t *testing.T) {
	for _, x := range [][3]string{
		{"Steve", "", "kick Steve"},
		{".Steve", "Be\nnice", "kick .Steve Be nice"},
		{"Name With Space", "§cBye", `kick "Name With Space" cBye`},
	} {
		if got := kickCommand(x[0], x[1]); got != x[2] {
			t.Errorf("%q, want %q", got, x[2])
		}
	}
}
