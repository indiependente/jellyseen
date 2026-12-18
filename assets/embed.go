// Package assets embeds the compiled static files (app.css, app.js, htmx.min.js) so the
// binary is self-contained.
package assets

import (
	"embed"
	"io/fs"
)

//go:embed static
var staticFS embed.FS

// Static returns the embedded static files, rooted at assets/static.
func Static() fs.FS {
	sub, err := fs.Sub(staticFS, "static")
	if err != nil {
		panic(err)
	}

	return sub
}
