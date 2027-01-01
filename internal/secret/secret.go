// Package secret encrypts values that are stored in the database.
package secret

import (
	"crypto/aes"
	"crypto/cipher"
	"errors"
)

// KeySize is the length of a key in bytes.
const KeySize = 32

// version is the first byte of every sealed value, so that the format or the
// key can change later.
const version = 1

// Box encrypts and decrypts with one key.
type Box struct{ aead cipher.AEAD }

// NewBox takes a key of KeySize bytes.
func NewBox(key []byte) (*Box, error) {
	if len(key) != KeySize {
		return nil, errors.New("the encryption key must have 32 bytes")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	return &Box{aead}, nil
}

// Seal encrypts a value. Only Open with the same owner can read it, so that a
// value copied to another row is useless.
func (b *Box) Seal(value, owner string) []byte {
	return b.aead.Seal([]byte{version}, nil, []byte(value), []byte(owner))
}

// Open decrypts what Seal returned.
func (b *Box) Open(sealed []byte, owner string) (string, error) {
	if len(sealed) == 0 || sealed[0] != version {
		return "", errors.New("the value has an unknown format")
	}
	value, err := b.aead.Open(nil, nil, sealed[1:], []byte(owner))
	if err != nil {
		return "", errors.New("the value was encrypted with another key or is damaged")
	}
	return string(value), nil
}
