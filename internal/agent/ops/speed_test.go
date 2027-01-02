package ops

import (
	"testing"
	"time"
)

func TestParseGameTime(t *testing.T) {
	for line, want := range map[string]int64{
		"> The time is 797":                  797,
		"> The game time is 1628 tick(s)":    1628,
		"\x1b[0mThe game time is 12 tick(s)": 12,
		"Unknown or incomplete command":      -1,
		"":                                   -1,
	} {
		if got, err := parseGameTime(line); (err != nil) != (want < 0) || err == nil && got != want {
			t.Errorf("%q: got %d, %v", line, got, err)
		}
	}
}

func TestSpeed(t *testing.T) {
	begin := time.Now()
	for _, x := range []struct {
		name          string
		ticks         int64
		before, after int // players
		paused        bool
		want          float64 // -1 for none
	}{
		{"full speed", 600, 2, 2, false, 20},
		{"catching up", 640, 2, 2, false, 20},
		{"lag", 305, 2, 2, false, 10.2},
		{"hangs", 0, 2, 2, false, 0},
		{"lag without players", 300, 0, 0, false, 10},
		{"paused since the last player left", 300, 1, 0, true, -1},
		{"was paused until someone joined", 300, 0, 1, false, -1},
		{"full speed when someone joined", 600, 0, 1, false, 20},
		{"another world", -50, 1, 1, false, -1},
	} {
		got, ok := gameTime{1000, begin, x.before}.speed(gameTime{1000 + x.ticks, begin.Add(30 * time.Second), x.after}, x.paused)
		if ok != (x.want >= 0) || ok && got != x.want {
			t.Errorf("%s: got %v, %v", x.name, got, ok)
		}
	}
}

func TestUntilNextQuestion(t *testing.T) {
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for second, want := range map[int]int{0: 25, 5: 20, 6: 49, 25: 30, 40: 45} {
		if got := untilNext(at.Add(time.Duration(second) * time.Second)); got != time.Duration(want)*time.Second {
			t.Errorf("at second %d: got %v, want %d seconds", second, got, want)
		}
	}
}
