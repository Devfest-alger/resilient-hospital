// Package web holds the screens, inside the program: no internet needed.
package web

import (
	"embed"
	"net/http"
)

//go:embed index.html page.js session.js style.css
var files embed.FS

// Routes adds the screens.
func Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFileFS(w, r, files, "index.html")
	})
	mux.Handle("GET /web/", http.StripPrefix("/web/", http.FileServerFS(files)))
}
