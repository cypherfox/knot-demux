// Package knot reads pages from Knot's API.
package knot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/google/uuid"
)

const (
	timeout = 15 * time.Second
	// maxAnswer leaves room for about 100,000 pages.
	maxAnswer = 64 << 20
)

// Reasons why Knot does not show its pages. Any other error means that Knot
// could not be asked.
var (
	ErrKeyRejected = errors.New("knot does not accept the key")
	ErrNoReadScope = errors.New("the key lacks the read scope")
)

// Page is a page that the owner of a key can read.
type Page struct {
	ID           uuid.UUID  `json:"id"`
	ParentID     *uuid.UUID `json:"parent_id"`
	ParentHidden bool       `json:"parent_hidden"` // it has a parent that the owner cannot read
	Title        string     `json:"title"`
	Icon         string     `json:"icon"`
}

// Client talks to one Knot instance.
type Client struct {
	url  string
	http *http.Client
}

// NewClient takes the address of the instance without a trailing slash.
func NewClient(url string) *Client {
	return &Client{url, &http.Client{
		Timeout: timeout,
		// Knot's API does not redirect, and the key must not go elsewhere.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// Pages lists the pages that the owner of the key can read, with siblings in
// Knot's order. Archived pages and templates are missing.
func (c *Client) Pages(ctx context.Context, key string) ([]Page, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url+"/api/docs", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	res, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = res.Body.Close() }()
	body := json.NewDecoder(io.LimitReader(res.Body, maxAnswer))
	if res.StatusCode != http.StatusOK {
		// Only Knot's own codes say something about the key. A proxy in
		// front of it can answer 401 or 403 too.
		var failure struct{ Error struct{ Code string } }
		_ = body.Decode(&failure)
		switch failure.Error.Code {
		case "api_key.invalid":
			return nil, ErrKeyRejected
		case "api_key.scope_denied":
			return nil, ErrNoReadScope
		}
		return nil, fmt.Errorf("knot answered %s", res.Status)
	}
	var pages []Page
	if err := body.Decode(&pages); err != nil {
		return nil, fmt.Errorf("knot's list of pages is not readable: %w", err)
	}
	if pages == nil {
		return nil, errors.New("knot sent no list of pages")
	}
	return pages, nil
}
