package web

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var content embed.FS

func Dist() (fs.FS, error) {
	return fs.Sub(content, "dist")
}
