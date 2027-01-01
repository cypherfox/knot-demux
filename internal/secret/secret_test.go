package secret_test

import (
	"bytes"
	"testing"

	"github.com/cypherfox/knot-demux/internal/secret"
)

func box(t *testing.T, key string) *secret.Box {
	t.Helper()
	b, err := secret.NewBox([]byte(key))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

const key = "0123456789abcdef0123456789abcdef"

func TestSealedValuesCanBeOpenedOnlyWithKeyAndOwner(t *testing.T) {
	b := box(t, key)
	sealed := b.Seal("s3cret", "sink 1")
	if bytes.Contains(sealed, []byte("s3cret")) {
		t.Error("the value is stored in the clear")
	}
	if bytes.Equal(sealed, b.Seal("s3cret", "sink 1")) {
		t.Error("equal values look equal, which reveals shared secrets")
	}
	if got, err := b.Open(sealed, "sink 1"); err != nil || got != "s3cret" {
		t.Errorf("Open = %q, %v", got, err)
	}
	if got, err := b.Open(sealed, "sink 2"); err == nil {
		t.Errorf("opened for another owner: %q", got)
	}
	if got, err := box(t, "another key with 32 bytes ......").Open(sealed, "sink 1"); err == nil {
		t.Errorf("opened with another key: %q", got)
	}
	for i := range sealed {
		changed := bytes.Clone(sealed)
		changed[i] ^= 1
		if got, err := b.Open(changed, "sink 1"); err == nil {
			t.Errorf("opened although byte %d was changed: %q", i, got)
		}
	}
	for n := range len(sealed) {
		if _, err := b.Open(sealed[:n], "sink 1"); err == nil {
			t.Errorf("opened although cut to %d bytes", n)
		}
	}
}

func TestKeysMustHave32Bytes(t *testing.T) {
	for _, k := range []string{"", key[:16], key + "x"} {
		if _, err := secret.NewBox([]byte(k)); err == nil {
			t.Errorf("a key of %d bytes is accepted", len(k))
		}
	}
}
