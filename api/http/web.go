package httpapi

import (
	"embed"
	"io/fs"
)

//go:embed web/*
var embeddedWebFS embed.FS

// WebAssetsFS returns the embedded web UI filesystem rooted at api/http/web.
func WebAssetsFS() (fs.FS, error) {
	return fs.Sub(embeddedWebFS, "web")
}
