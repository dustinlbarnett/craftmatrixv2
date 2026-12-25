package secrets

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBox(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secret.key")
	b, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Errorf("key file mode is %v", fi.Mode())
	}
	sealed := b.Seal("users/1", []byte("hello"))

	again, err := Open(path) // a restart reads the same key
	if err != nil {
		t.Fatal(err)
	}
	if got, err := again.Unseal("users/1", sealed); err != nil || string(got) != "hello" {
		t.Errorf("got %q, %v", got, err)
	}
	if _, err := again.Unseal("users/2", sealed); err == nil {
		t.Error("a value opened in another row")
	}
	sealed[len(sealed)-1] ^= 1
	if _, err := again.Unseal("users/1", sealed); err == nil {
		t.Error("a changed value opened")
	}
	if _, err := again.Unseal("users/1", nil); err == nil {
		t.Error("an empty value opened")
	}
}

func TestWriteNewKeepsExistingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f")
	if err := WriteNew(path, []byte("a")); err != nil {
		t.Fatal(err)
	}
	if err := WriteNew(path, []byte("b")); err == nil {
		t.Error("an existing file was replaced")
	}
	if got, _ := os.ReadFile(path); string(got) != "a" {
		t.Errorf("got %q", got)
	}
}
