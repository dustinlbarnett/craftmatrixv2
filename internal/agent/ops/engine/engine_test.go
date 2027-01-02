package engine

import (
	"bufio"
	"io"
	"strings"
	"testing"
)

type nowhere struct{ io.Reader }

func (nowhere) Write(b []byte) (int, error) { return len(b), nil }
func (nowhere) Close() error                { return nil }

func TestAskSkipsBlankLines(t *testing.T) {
	// What rcon-cli prints for two answers of NeoForge, and an empty answer.
	text := "> The time is 12\n\x1b[0m\n> The time is 612\n\x1b[0m\n> \n"
	s := &Session{conn: nowhere{}, out: bufio.NewReader(strings.NewReader(text))}
	for _, want := range []string{"> The time is 12", "> The time is 612", ">"} {
		if got, err := s.Ask("x"); err != nil || got != want {
			t.Errorf("got %q, %v, want %q", got, err, want)
		}
	}
}
