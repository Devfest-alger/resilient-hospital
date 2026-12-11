// Package web holds the screens, inside the program: no internet needed.
// They are built from src with `make web`; dist is committed, so building the
// program needs no Node.
package web

import (
	"embed"
	"io/fs"
	"net/http"
)

//go:embed dist
var dist embed.FS

// Routes adds the screens.
func Routes(mux *http.ServeMux) {
	files, err := fs.Sub(dist, "dist")
	if err != nil {
		panic(err) // dist is embedded: cannot happen
	}
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFileFS(w, r, files, "index.html")
	})
	mux.Handle("GET /web/", http.StripPrefix("/web/", http.FileServerFS(files)))
}
