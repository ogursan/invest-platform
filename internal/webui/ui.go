// Package webui serves the embedded investment cabinet without a build step.
package webui

import (
	"bytes"
	"embed"
	"html/template"
	"net/http"
)

//go:embed assets/*
var files embed.FS

// New returns the public UI handler. Business data is fetched from the authenticated API.
func New() http.Handler {
	page := template.Must(template.ParseFS(files, "assets/index.html"))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" && r.URL.Path != "/assets/cabinet.js" && r.URL.Path != "/assets/cabinet.css" {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			http.Error(w, "Метод не поддерживается", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
		if r.URL.Path == "/" {
			var body bytes.Buffer
			if err := page.Execute(&body, nil); err != nil {
				http.Error(w, "Не удалось открыть кабинет", http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write(body.Bytes())
			return
		}
		body, err := files.ReadFile(r.URL.Path[1:])
		if err != nil {
			http.NotFound(w, r)
			return
		}
		if r.URL.Path == "/assets/cabinet.js" {
			w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		} else {
			w.Header().Set("Content-Type", "text/css; charset=utf-8")
		}
		_, _ = w.Write(body)
	})
}
