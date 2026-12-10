package auth_test

import (
	"path/filepath"
	"testing"
	"time"

	litecomv1 "github.com/dankennedy/litecom/gen/litecom/v1"
	"github.com/dankennedy/litecom/internal/apierr"
	"github.com/dankennedy/litecom/internal/auth"
	"github.com/dankennedy/litecom/internal/store/sqlite"
)

func TestPasswordHash(t *testing.T) {
	h := auth.HashPassword("correct horse")
	if !auth.VerifyPassword(h, "correct horse") || auth.VerifyPassword(h, "correct horsE") {
		t.Fatal("verify does not match hash")
	}
	if string(h) == string(auth.HashPassword("correct horse")) {
		t.Fatal("hashes are not salted")
	}
	if auth.VerifyPassword([]byte("garbage"), "x") {
		t.Fatal("garbage hash verified")
	}
}

func TestSessionsSlideAndExpire(t *testing.T) {
	st, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "litecom.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	a := auth.New(st, auth.Config{Now: func() time.Time { return now }})
	token, err := a.PrepareSetup(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	res, err := a.Setup(t.Context(), &litecomv1.SetupRequest{SetupToken: token, Username: "root", Password: "long enough"})
	if err != nil {
		t.Fatal(err)
	}

	// Used after 29 days: still valid, and extended for another 30.
	now = now.Add(29 * 24 * time.Hour)
	if _, err := a.Authenticate(t.Context(), res.Token); err != nil {
		t.Fatalf("day 29: %v", err)
	}
	now = now.Add(29 * 24 * time.Hour)
	if _, err := a.Authenticate(t.Context(), res.Token); err != nil {
		t.Fatalf("day 58, after sliding: %v", err)
	}
	// Unused for 30 days: expired.
	now = now.Add(30 * 24 * time.Hour)
	if _, err := a.Authenticate(t.Context(), res.Token); apierr.As(err) != apierr.Unauthenticated {
		t.Fatalf("after 30 idle days: %v, want Unauthenticated", err)
	}
}

func TestSetupTokenExpires(t *testing.T) {
	st, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "litecom.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Now()
	a := auth.New(st, auth.Config{Now: func() time.Time { return now }})
	token, _ := a.PrepareSetup(t.Context())
	now = now.Add(auth.SetupLifetime)
	if _, err := a.Setup(t.Context(), &litecomv1.SetupRequest{SetupToken: token, Username: "root", Password: "long enough"}); apierr.As(err) != apierr.Unauthenticated {
		t.Fatalf("expired setup token: %v", err)
	}
}
