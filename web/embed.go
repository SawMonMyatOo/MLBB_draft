// Package web embeds the admin UI and OBS overlay pages.
package web

import (
	"embed"
	"io/fs"
)

//go:embed all:site all:shared/fonts
var raw embed.FS

// Site returns the embedded site root (index.html, display.html, loading.html,
// frame.html, static/...). Files are read-only and never touch the DATA_DIR.
func Site() fs.FS {
	sub, err := fs.Sub(raw, "site")
	if err != nil {
		panic(err)
	}
	return sub
}

// Fonts returns the embedded self-hosted webfont directory (web/shared/fonts).
// These files are served under /fonts/ with an immutable cache header.
func Fonts() fs.FS {
	sub, err := fs.Sub(raw, "shared/fonts")
	if err != nil {
		panic(err)
	}
	return sub
}
