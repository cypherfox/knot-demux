// Package web embeds the built frontend.
package web

import (
	"embed"
	"io/fs"
)

// dist holds only .gitkeep until `make web` has run. Vite copies that file
// from public/, so a build never deletes it.
//
//go:embed all:dist
var dist embed.FS

// Assets returns the built frontend.
func Assets() fs.FS {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		panic(err) // impossible: the path is valid
	}
	return sub
}
