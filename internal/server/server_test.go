package server_test

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/dankennedy/litecom/internal/auth"
	"github.com/dankennedy/litecom/internal/server"
	"github.com/dankennedy/litecom/internal/store/sqlite"
)

func TestHealthAndReadiness(t *testing.T) {
	st, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "litecom.db"))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(server.New(server.Deps{Store: st, Auth: auth.New(st, auth.Config{})}).Handler())
	defer srv.Close()

	for _, path := range []string{"/healthz", "/readyz", "/version"} {
		res, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Fatalf("%s: %d", path, res.StatusCode)
		}
	}

	// Readiness follows storage; liveness does not.
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]int{"/readyz": http.StatusServiceUnavailable, "/healthz": http.StatusOK} {
		res, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("%s after storage closed: %d, want %d", path, res.StatusCode, want)
		}
	}
}
