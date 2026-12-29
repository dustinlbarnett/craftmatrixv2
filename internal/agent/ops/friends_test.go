package ops

import (
	"strings"
	"testing"
	"time"

	"craftmatrix/internal/agent/ops/engine"
)

func TestFriendAccount(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	line := func(minutesAgo int, text string) engine.Line {
		return engine.Line{At: now.Add(-time.Duration(minutesAgo) * time.Minute), Text: text}
	}
	code := func(c string) string {
		return "[05:43:28 \x1b[m\x1b[36;1mINFO\x1b[m\x1b[m] \x1b[m\x1b[39m[Primary Session] [Auth] To sign in, use a web browser to open the page https://www.microsoft.com/link and enter the code " + c + " to authenticate.\x1b[m\x1b[m"
	}
	const (
		account = "[05:44:28 INFO] [Primary Session] Successfully authenticated as Lobby Bot (2535) with 3/1000 friends"
		hidden  = "[05:44:29 WARN] [Primary Session] The privacy setting 'Others can see if you're online' is set to 'Only Me' for Lobby Bot, friends will not see the session in their friends list"
		age     = "[05:44:28 ERROR] [Primary Session] Authentication failed due to the account requiring age verification. Please login to xbox.com and complete the age verification process, then try again."
	)
	for name, x := range map[string]struct {
		lines []engine.Line
		ended bool
		want  string
	}{
		"nothing yet":             {want: "starting"},
		"a code":                  {lines: []engine.Line{line(5, code("ABCD1234"))}, want: "code ABCD1234"},
		"an old code":             {lines: []engine.Line{line(16, code("ABCD1234"))}, want: "ended"},
		"a code of a dead helper": {lines: []engine.Line{line(5, code("ABCD1234"))}, ended: true, want: "ended"},
		"an account":              {lines: []engine.Line{line(5, code("ABCD1234")), line(4, account)}, want: "signed_in Lobby Bot"},
		"a hidden account":        {lines: []engine.Line{line(4, account), line(4, hidden)}, want: "signed_in Lobby Bot hidden"},
		"signed out later":        {lines: []engine.Line{line(4, account), line(1, code("NEWC0DE1"))}, want: "code NEWC0DE1"},
		"a child":                 {lines: []engine.Line{line(4, age)}, want: "ended age_check"},
		"a line that a player caused": {lines: []engine.Line{line(5, code("ABCD1234")), line(1, "[05:45:00 INFO] [Primary Session] Added x"+code("EV1LC0DE")+" (1) as a friend")},
			want: "code ABCD1234"},
	} {
		a := friendAccount(x.lines, !x.ended, now)
		got := []string{a.State}
		for _, p := range []*string{a.Code, a.Account, a.Problem} {
			if p != nil {
				got = append(got, *p)
			}
		}
		if s := strings.Join(got, " "); s != x.want {
			t.Errorf("%s: got %q and not %q", name, s, x.want)
		}
	}
}

func TestFriendsSpec(t *testing.T) {
	s := bedrockSpec()
	if s.friends() {
		t.Error("it is on without being asked for")
	}
	s.Settings.FriendVisible = new(true)
	if err := s.validate(); err != nil || !s.friends() {
		t.Error(err)
	}
	java := portSpec("paper", "a", 25570)
	java.Image, java.Settings.FriendVisible = "x", new(true)
	if err := java.validate(); err == nil || !strings.Contains(err.Error(), "friend_visible") {
		t.Errorf("a Java server: %v", err)
	}
}
