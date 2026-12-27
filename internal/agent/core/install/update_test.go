package install

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestSnapshot(t *testing.T) {
	a, b := filepath.Join(t.TempDir(), "a"), filepath.Join(t.TempDir(), "b")
	write := func(path, text string, mode os.FileMode) {
		if err := os.WriteFile(path, []byte(text), mode); err != nil {
			t.Fatal(err)
		}
	}
	write(a, "old", 0o755)
	write(b, "same", 0o644)
	s, err := takeSnapshot(a, b)
	if err != nil {
		t.Fatal(err)
	}
	if changed, err := s.restore(); changed || err != nil {
		t.Error("nothing was different:", changed, err)
	}
	os.Remove(a)
	write(a, "new", 0o600)
	if changed, err := s.restore(); !changed || err != nil {
		t.Error(changed, err)
	}
	if c, _ := os.ReadFile(a); string(c) != "old" {
		t.Errorf("got %q", c)
	}
	if i, _ := os.Stat(a); i.Mode().Perm() != 0o755 {
		t.Error(i.Mode())
	}
}

func TestWhyFailed(t *testing.T) {
	exit := errors.New("exit status 1")
	for out, want := range map[string]string{
		"":                                     "exit status 1",
		"Checking this host\nError: no disk\n": "no disk",
		"Error: opening the firewall: ufw\nis broken\nFix the problem, then run the same command": "opening the firewall: ufw\nis broken",
	} {
		if got := whyFailed(out, exit); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}
