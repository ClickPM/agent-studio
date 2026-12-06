package webui

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var rawDist embed.FS

// DistFS returns the embedded web/dist filesystem rooted at dist/.
func DistFS() (fs.FS, error) {
	return fs.Sub(rawDist, "dist")
}
