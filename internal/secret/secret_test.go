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

func TestPreviousKeysOnlyRead(t *testing.T) {
	const newKey = "fedcba9876543210fedcba9876543210"
	old := box(t, key)
	both, err := secret.NewBox([]byte(newKey), []byte(key))
	if err != nil {
		t.Fatal(err)
	}
	sealed := old.Seal("s3cret", "sink 1")
	if got, err := both.Open(sealed, "sink 1"); err != nil || got != "s3cret" {
		t.Errorf("Open with the previous key = %q, %v", got, err)
	}
	if got, err := both.Open(sealed, "sink 2"); err == nil {
		t.Errorf("opened for another owner: %q", got)
	}

	renewed, changed, err := both.Renew(sealed, "sink 1")
	if err != nil || !changed {
		t.Fatalf("Renew = %v, %v, want a change", changed, err)
	}
	for name, value := range map[string][]byte{"renewed": renewed, "new": both.Seal("s3cret", "sink 1")} {
		if got, err := box(t, newKey).Open(value, "sink 1"); err != nil || got != "s3cret" {
			t.Errorf("%s value with the new key alone = %q, %v", name, got, err)
		}
		if _, err := old.Open(value, "sink 1"); err == nil {
			t.Errorf("the previous key opens the %s value", name)
		}
	}
	if again, changed, err := both.Renew(renewed, "sink 1"); err != nil || changed || !bytes.Equal(again, renewed) {
		t.Errorf("Renew of a renewed value = %v, %v, want no change", changed, err)
	}
	if _, _, err := both.Renew(box(t, "another key with 32 bytes ......").Seal("x", "sink 1"), "sink 1"); err == nil {
		t.Error("a value of an unknown key was renewed")
	}
	if _, err := secret.NewBox([]byte(newKey), []byte("short")); err == nil {
		t.Error("a short previous key is accepted")
	}
}
