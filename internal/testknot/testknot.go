// Package testknot is a stand-in Knot for tests. Like the real one, it shows
// each key only the pages its owner can read.
package testknot

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// Page is a page as Knot lists it.
type Page struct {
	ID           string  `json:"id"`
	ParentID     *string `json:"parent_id"`
	Title        string  `json:"title"`
	Icon         *string `json:"icon"`
	ParentHidden bool    `json:"parent_hidden"`
}

// Knot is a running instance.
type Knot struct {
	URL string

	mu    sync.Mutex
	pages map[string][]Page
	down  bool
}

// New starts an instance that knows no keys and stops when the test ends.
func New(t *testing.T) *Knot {
	t.Helper()
	k := &Knot{pages: map[string][]Page{}}
	srv := httptest.NewServer(k)
	t.Cleanup(srv.Close)
	k.URL = srv.URL
	return k
}

// Show makes a key valid and sets the pages it can read.
func (k *Knot) Show(key string, pages ...Page) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.pages[key] = pages
}

// Seen returns the pages a key can read.
func (k *Knot) Seen(key string) []Page {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.pages[key]
}

// Revoke makes a key invalid.
func (k *Knot) Revoke(key string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	delete(k.pages, key)
}

// SetDown makes every request fail, or work again.
func (k *Knot) SetDown(down bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.down = down
}

// WithoutReadScope is a key that is valid but may not read.
const WithoutReadScope = "knot_without-read-scope"

func (k *Knot) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	k.mu.Lock()
	defer k.mu.Unlock()
	key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	pages, known := k.pages[key]
	status, body := http.StatusOK, any(pages)
	switch {
	case k.down:
		status, body = http.StatusServiceUnavailable, failure("unavailable")
	case r.Method != http.MethodGet || r.URL.Path != "/api/docs":
		status, body = http.StatusNotFound, failure("not_found")
	case key == WithoutReadScope:
		status, body = http.StatusForbidden, failure("api_key.scope_denied")
	case !known:
		status, body = http.StatusUnauthorized, failure("api_key.invalid")
	case pages == nil:
		body = []Page{}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func failure(code string) any {
	return map[string]any{"error": map[string]any{"code": code, "message": ""}}
}
