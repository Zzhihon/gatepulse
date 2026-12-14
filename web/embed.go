package webassets

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var distFS embed.FS

// FS returns the embedded compiled React frontend assets.
func FS() (fs.FS, error) {
	return fs.Sub(distFS, "dist")
}
