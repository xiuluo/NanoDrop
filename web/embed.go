package web

import (
	"embed"
	"io/fs"
)

//go:embed static/*
var embeddedStatic embed.FS

func StaticFS() fs.FS {
	root, err := fs.Sub(embeddedStatic, "static")
	if err != nil {
		panic(err)
	}
	return root
}
