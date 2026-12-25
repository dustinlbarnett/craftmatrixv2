// Package secrets encrypts the database columns that end in _enc.
package secrets

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

const keySize = 32

// Box seals values with AES-256-GCM.
type Box struct{ aead cipher.AEAD }

// NewBox uses a 32-byte key.
func NewBox(key []byte) (*Box, error) {
	if len(key) != keySize {
		return nil, fmt.Errorf("the encryption key must have %d bytes, not %d", keySize, len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Box{aead: aead}, nil
}

// Open reads the key file and creates it on the first start. The file must be
// backed up with the database, which is useless without it.
func Open(path string) (*Box, error) {
	key, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		key = make([]byte, keySize)
		rand.Read(key)
		err = WriteNew(path, key)
	}
	if err != nil {
		return nil, err
	}
	return NewBox(key)
}

// WriteNew writes a file that only the owner can read. It never replaces an
// existing file, and never leaves a partial one.
func WriteNew(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".new-*") // mode 0600
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	err = errors.Join(err, tmp.Sync(), tmp.Close())
	if err != nil {
		return err
	}
	return os.Link(tmp.Name(), path)
}

// Seal encrypts a value. The place names the row and column it belongs to,
// such as "users.mfa_secret_enc/<id>", so that a value copied to another row
// does not open there.
func (b *Box) Seal(place string, plain []byte) []byte {
	nonce := make([]byte, b.aead.NonceSize())
	rand.Read(nonce)
	return b.aead.Seal(nonce, nonce, plain, []byte(place))
}

// Unseal decrypts what Seal returned for the same place.
func (b *Box) Unseal(place string, sealed []byte) ([]byte, error) {
	n := b.aead.NonceSize()
	if len(sealed) < n {
		return nil, errors.New("the encrypted value is too short")
	}
	plain, err := b.aead.Open(nil, sealed[:n], sealed[n:], []byte(place))
	if err != nil {
		return nil, fmt.Errorf("cannot decrypt %s, is this the right key file? %w", place, err)
	}
	return plain, nil
}
