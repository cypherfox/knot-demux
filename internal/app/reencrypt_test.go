package app_test

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// storedKnotKey returns the user's encrypted Knot key as Postgres has it.
func (p *person) storedKnotKey() (sealed []byte) {
	p.d.t.Helper()
	conn, err := pgx.Connect(p.d.t.Context(), p.d.dbURL)
	if err != nil {
		p.d.t.Fatal(err)
	}
	defer func() { _ = conn.Close(context.Background()) }()
	if _, err := conn.Exec(p.d.t.Context(), "SELECT set_config('demux.user_id', $1, false)", p.User.ID); err != nil {
		p.d.t.Fatal(err)
	}
	if err := conn.QueryRow(p.d.t.Context(), "SELECT key FROM knot_keys").Scan(&sealed); err != nil {
		p.d.t.Fatal(err)
	}
	return sealed
}

func TestTheEncryptionKeyCanBeChangedWhileDemuxRuns(t *testing.T) {
	t.Parallel()
	d, alice, _, docs := startForwarding(t)
	r := newReceiver(t)
	id := alice.follow(docs, r.url, "s3cret-token", handbook)
	token, knotKey := d.storedToken(id), alice.storedKnotKey()

	// A rollout starts a replica with the new key while an old one still runs.
	cfg := d.cfg
	cfg.EncryptionKey, cfg.PreviousEncryptionKey = []byte("fedcba9876543210fedcba9876543210"), d.cfg.EncryptionKey
	second, stopSecond := serveUntil(t, cfg, builtFrontend)
	conn, _ := upstream(t, second, hookToken)
	d.settle(conn, r, handbook)
	time.Sleep(5 * time.Second) // long enough to encrypt everything again
	if !bytes.Equal(d.storedToken(id), token) || !bytes.Equal(alice.storedKnotKey(), knotKey) {
		t.Fatal("values were encrypted again although a replica cannot read them then")
	}

	d.stop()
	d.use(second)
	eventually(t, func() string {
		if bytes.Equal(d.storedToken(id), token) || bytes.Equal(alice.storedKnotKey(), knotKey) {
			return "the stored values still need the previous key"
		}
		return ""
	})
	// That changes nothing for the running replica.
	d.settle(conn, r, handbook)
	if n := r.connections(); n != 2 {
		t.Errorf("the receiver has seen %d connections, want one per replica", n)
	}
	stopSecond()

	// From now on, the new key is enough.
	cfg.PreviousEncryptionKey = nil
	third := serve(t, cfg, builtFrontend)
	d.use(third)
	conn, _ = upstream(t, third, hookToken)
	d.settle(conn, r, handbook)
	r.mu.Lock()
	defer r.mu.Unlock()
	for i, h := range r.headers {
		if got := h.Get("Authorization"); got != "Bearer s3cret-token" {
			t.Errorf("connection %d has the authorization %q", i+1, got)
		}
	}
}
