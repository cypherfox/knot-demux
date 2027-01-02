// Package secret encrypts values that are stored in the database.
package secret

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
)

// KeySize is the length of a key in bytes.
const KeySize = 32

// version is the first byte of every sealed value, so that the format can
// change later.
const version = 1

// Box encrypts with one key and decrypts with that key or a previous one.
type Box struct {
	keys []cipher.AEAD // the first one encrypts
	id   string
}

// NewBox takes keys of KeySize bytes.
func NewBox(key []byte, previous ...[]byte) (*Box, error) {
	b := &Box{}
	for _, k := range append([][]byte{key}, previous...) {
		if len(k) != KeySize {
			return nil, errors.New("encryption keys must have 32 bytes")
		}
		block, err := aes.NewCipher(k)
		if err != nil {
			return nil, err
		}
		aead, err := cipher.NewGCMWithRandomNonce(block)
		if err != nil {
			return nil, err
		}
		b.keys = append(b.keys, aead)
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("demux key ID"))
	b.id = hex.EncodeToString(mac.Sum(nil)[:8])
	return b, nil
}

// KeyID tells keys that encrypt apart without revealing them.
func (b *Box) KeyID() string { return b.id }

// Seal encrypts a value. Only Open with the same owner can read it, so that a
// value copied to another row is useless.
func (b *Box) Seal(value, owner string) []byte {
	return b.keys[0].Seal([]byte{version}, nil, []byte(value), []byte(owner))
}

// Open decrypts what Seal returned.
func (b *Box) Open(sealed []byte, owner string) (string, error) {
	value, _, err := b.open(sealed, owner)
	return value, err
}

// Renew encrypts a value again if it was encrypted with a previous key.
func (b *Box) Renew(sealed []byte, owner string) (renewed []byte, changed bool, err error) {
	value, key, err := b.open(sealed, owner)
	if err != nil || key == 0 {
		return sealed, false, err
	}
	return b.Seal(value, owner), true, nil
}

// open also returns the position of the key that fits.
func (b *Box) open(sealed []byte, owner string) (value string, key int, err error) {
	if len(sealed) == 0 || sealed[0] != version {
		return "", 0, errors.New("the value has an unknown format")
	}
	for i, aead := range b.keys {
		if value, err := aead.Open(nil, nil, sealed[1:], []byte(owner)); err == nil {
			return string(value), i, nil
		}
	}
	return "", 0, errors.New("the value was encrypted with another key or is damaged")
}
