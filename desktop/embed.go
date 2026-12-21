package main

import (
	"embed"
	"io/fs"
)

//go:embed all:frontend/dist
var embeddedFrontendFS embed.FS

func frontendAssetsFS() fs.FS {
	sub, err := fs.Sub(embeddedFrontendFS, "frontend/dist")
	if err != nil {
		return embeddedFrontendFS
	}
	return sub
}
