package webui_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dankennedy/litecom/internal/webui"
)

// Without a build the handler still answers every client route with a page, so the server is
// usable for API work without Node.
func TestServesAPageForClientRoutes(t *testing.T) {
	h := webui.Handler()
	for _, path := range []string{"/", "/setup", "/invite"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != 200 || rec.Header().Get("Cache-Control") != "no-cache" || rec.Header().Get("Content-Security-Policy") == "" {
			t.Fatalf("%s: %d %v", path, rec.Code, rec.Header())
		}
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST: %d", rec.Code)
	}
}
