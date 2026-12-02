// Package secret encrypts connector secrets (database URLs, later Saxo
// tokens) with AES-256-GCM. The key comes from SL_SECRET_KEY; without it
// secrets cannot be saved, so nothing is ever stored in clear text.
package secret

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
)

var ErrNoKey = errors.New("SL_SECRET_KEY is not set on the server, so secrets can't be stored")

type Box struct{ aead cipher.AEAD }

// New derives the AES key from a passphrase (SHA-256). An empty
// passphrase gives a nil Box, which refuses to seal or open.
func New(passphrase string) (*Box, error) {
	if passphrase == "" {
		return nil, nil
	}
	if len(passphrase) < 16 {
		return nil, fmt.Errorf("SL_SECRET_KEY must be at least 16 characters")
	}
	k := sha256.Sum256([]byte(passphrase))
	block, err := aes.NewCipher(k[:])
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Box{aead: aead}, nil
}

func (b *Box) Seal(plain string) ([]byte, error) {
	if b == nil {
		return nil, ErrNoKey
	}
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return b.aead.Seal(nonce, nonce, []byte(plain), nil), nil
}

func (b *Box) Open(sealed []byte) (string, error) {
	if b == nil {
		return "", ErrNoKey
	}
	n := b.aead.NonceSize()
	if len(sealed) < n {
		return "", errors.New("stored secret is corrupt")
	}
	plain, err := b.aead.Open(nil, sealed[:n], sealed[n:], nil)
	if err != nil {
		return "", errors.New("stored secret can't be decrypted (was SL_SECRET_KEY changed?)")
	}
	return string(plain), nil
}
