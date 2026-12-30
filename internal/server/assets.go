package server

import (
	"bytes"
	"embed"
	"net/http"
)

//go:embed assets/index.html
var indexHTML []byte

// Assemble the dashboard and callback assets at startup. This keeps the
// production build independent of a bundler.
//
//go:embed assets/*.css assets/app.js assets/gallery.js assets/notices.js assets/oidc-callback.js assets/covers/*.webp
var dashboardFiles embed.FS

var (
	appJS          = dashboardBundle("notices.js", "gallery.js", "app.js")
	styleCSS       = dashboardBundle("style.css", "shell.css", "plan-admin.css", "gallery.css", "notices.css")
	oidcCallbackJS = dashboardBundle("notices.js", "oidc-callback.js")
)

func dashboardBundle(names ...string) []byte {
	parts := make([][]byte, len(names))
	for i, name := range names {
		data, err := dashboardFiles.ReadFile("assets/" + name)
		if err != nil {
			panic(err)
		}
		parts[i] = data
	}
	return bytes.Join(parts, []byte("\n"))
}

func (s *Server) subscriptionCover(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("cover")
	if len(name) != len("1.webp") || name[0] < '1' || name[0] > '6' || name[1:] != ".webp" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=86400")
	http.ServeFileFS(w, r, dashboardFiles, "assets/covers/"+name)
}

//go:embed assets/theme.js
var themeJS []byte

//go:embed assets/favicon.svg
var faviconSVG []byte

//go:embed assets/configure-client.cjs
var clientSetupScript []byte

//go:embed assets/configure-opencode.ps1
var openCodeSetupTemplate []byte

func (s *Server) page(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(indexHTML)
}

func (s *Server) javascript(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(appJS)
}

func (s *Server) stylesheet(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(styleCSS)
}

func (s *Server) themeJavascript(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(themeJS)
}

func (s *Server) favicon(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "image/svg+xml")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(faviconSVG)
}

//go:embed assets/oidc-callback.html
var oidcCallbackHTML []byte

// Bump the version alongside the public document whenever the terms change.
const registrationNoticeVersion = "1.0"

//go:embed assets/notices.html
var noticesHTML []byte

func (s *Server) notices(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(noticesHTML)
}

// A cross-site GET intentionally does not inspect cookies, redeem codes or
// mutate identity. The landing page performs a subsequent same-origin POST.
func (s *Server) oidcCallback(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(oidcCallbackHTML)
}
func (s *Server) oidcCallbackJavascript(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(oidcCallbackJS)
}
