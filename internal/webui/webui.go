// Package webui serves the browser client (clients/web) embedded in the binary, so a deployment
// stays one image with no separate web server.
package webui

import (
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

// dist holds the built client, copied in by `npm run build && npm run embed` in clients/web or by
// the Docker build. Only .gitkeep is committed, so the server builds without Node.
//
//go:embed all:dist
var dist embed.FS

const notBuilt = `<!doctype html><title>litecom</title><p>The web client is not built into this server.
Build it with <code>npm run build &amp;&amp; npm run embed</code> in clients/web, or use the Docker image.`

// Handler serves static files and falls back to index.html for client-side routes such as
// /setup and /invite. Hashed assets are cached forever; index.html never is, so a deploy takes
// effect on the next load.
func Handler() http.Handler {
	files, _ := fs.Sub(dist, "dist")
	index, err := fs.ReadFile(files, "index.html")
	built := err == nil
	fileServer := http.FileServerFS(files)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if built && name != "" && name != "index.html" && name != ".gitkeep" {
			if _, err := fs.Stat(files, name); err == nil {
				if strings.HasPrefix(name, "assets/") {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				}
				fileServer.ServeHTTP(w, r)
				return
			}
			if path.Ext(name) != "" {
				http.NotFound(w, r)
				return
			}
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' blob: data: https:; style-src 'self' 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if !built {
			w.Write([]byte(notBuilt))
			return
		}
		w.Write(index)
	})
}
