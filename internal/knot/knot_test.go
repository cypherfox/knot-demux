package knot_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cypherfox/knot-demux/internal/knot"
	"github.com/cypherfox/knot-demux/internal/testknot"
)

func TestPages(t *testing.T) {
	const a, b = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	k := testknot.New(t)
	icon, parent := "📘", a
	k.Show("knot_key", testknot.Page{ID: a, Title: "Handbook", Icon: &icon, ParentHidden: true},
		testknot.Page{ID: b, Title: "", ParentID: &parent})
	got, err := knot.NewClient(k.URL).Pages(t.Context(), "knot_key")
	if err != nil || len(got) != 2 {
		t.Fatalf("pages = %v, %v", got, err)
	}
	if p := got[0]; p.ID.String() != a || p.Title != "Handbook" || p.Icon != icon || !p.ParentHidden || p.ParentID != nil {
		t.Errorf("first page = %+v", p)
	}
	if p := got[1]; p.ID.String() != b || p.ParentHidden || p.ParentID == nil || p.ParentID.String() != a {
		t.Errorf("second page = %+v", p)
	}
}

func TestFailures(t *testing.T) {
	k := testknot.New(t)
	c := knot.NewClient(k.URL)
	if _, err := c.Pages(t.Context(), "knot_typo"); !errors.Is(err, knot.ErrKeyRejected) {
		t.Errorf("unknown key: %v", err)
	}
	if _, err := c.Pages(t.Context(), testknot.WithoutReadScope); !errors.Is(err, knot.ErrNoReadScope) {
		t.Errorf("key without read scope: %v", err)
	}
	k.SetDown(true)
	if _, err := c.Pages(t.Context(), "knot_typo"); err == nil || errors.Is(err, knot.ErrKeyRejected) || errors.Is(err, knot.ErrNoReadScope) {
		t.Errorf("Knot is down: %v, want an error that does not blame the key", err)
	}
}

// answer starts a server with one fixed answer.
func answer(t *testing.T, status int, contentType, body string) *knot.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", contentType)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return knot.NewClient(srv.URL)
}

// A wrong address often answers with a web page. It must not look like a Knot
// without pages, nor like a rejected key.
func TestOtherServersAreNotMistakenForKnot(t *testing.T) {
	for name, c := range map[string]*knot.Client{
		"web page":      answer(t, 200, "text/html", "<html>"),
		"other JSON":    answer(t, 200, "application/json", `{"ok": true}`),
		"null":          answer(t, 200, "application/json", `null`),
		"proxy login":   answer(t, 401, "text/html", "<html>"),
		"proxy refusal": answer(t, 403, "text/html", "<html>"),
	} {
		got, err := c.Pages(t.Context(), "knot_key")
		if err == nil || errors.Is(err, knot.ErrKeyRejected) || errors.Is(err, knot.ErrNoReadScope) {
			t.Errorf("%s: %v, %v", name, got, err)
		}
	}
}

func TestTheKeyIsNotSentElsewhere(t *testing.T) {
	stolen := false
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		stolen = stolen || r.Header.Get("Authorization") != ""
	}))
	defer other.Close()
	srv := httptest.NewServer(http.RedirectHandler(other.URL+"/api/docs", http.StatusFound))
	defer srv.Close()
	if _, err := knot.NewClient(srv.URL).Pages(t.Context(), "knot_secret"); err == nil {
		t.Error("followed a redirect")
	} else if strings.Contains(err.Error(), "knot_secret") {
		t.Errorf("error reveals the key: %v", err)
	}
	if stolen {
		t.Error("the key was sent to another server")
	}
}
