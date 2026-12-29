// Package web contains the built web interface.
package web

import (
	"embed"
	"io/fs"
)

// dist holds the output of "make web-build". A fresh checkout contains only the
// placeholder .gitkeep, so that Go code compiles without Node.js.
//
//go:embed all:dist
var dist embed.FS

// Dist returns the files of the web build. It has no index.html if the program
// was compiled without building the web interface first.
func Dist() fs.FS {
	files, err := fs.Sub(dist, "dist")
	if err != nil {
		panic(err) // unreachable: the path is constant and valid
	}
	return files
}
