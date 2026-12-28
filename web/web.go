// Package web holds the built admin UI. "npm run build" writes it to dist.
package web

import (
	"embed"
	"io/fs"
)

// public/.gitkeep ends up in dist too, so this compiles before the first build.
//
//go:embed all:dist
var dist embed.FS

// Files returns the UI's files. Without a build there is no index.html.
func Files() fs.FS {
	files, err := fs.Sub(dist, "dist")
	if err != nil {
		panic(err)
	}
	return files
}
