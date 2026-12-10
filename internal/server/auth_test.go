package server_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	litecomv1 "github.com/dankennedy/litecom/gen/litecom/v1"
	"github.com/dankennedy/litecom/internal/auth"
	"github.com/dankennedy/litecom/internal/server"
	"github.com/dankennedy/litecom/internal/store/sqlite"
)

type fakeMailer struct {
	mu   sync.Mutex
	sent []string
	fail bool
}

func (m *fakeMailer) Send(_ context.Context, to, _, body string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail {
		return errors.New("smtp down")
	}
	m.sent = append(m.sent, to+"\n"+body)
	return nil
}

type harness struct {
	t      *testing.T
	url    string
	auth   *auth.Service
	mailer *fakeMailer
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	st, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "litecom.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	m := &fakeMailer{}
	a := auth.New(st, auth.Config{PublicURL: "https://chat.example.com/", Mailer: m})
	srv := httptest.NewServer(server.New(server.Deps{Store: st, Auth: a}).Handler())
	t.Cleanup(srv.Close)
	return &harness{t: t, url: srv.URL, auth: a, mailer: m}
}

// call posts req (as JSON when asJSON, else protobuf) and decodes the reply into resp, or into
// an Error when the status is not 2xx. It returns the status.
func (h *harness) call(path, token string, asJSON bool, req, resp proto.Message) (int, *litecomv1.Error) {
	h.t.Helper()
	var body []byte
	ct := "application/x-protobuf"
	if asJSON {
		body, _ = protojson.Marshal(req)
		ct = "application/json"
	} else {
		body, _ = proto.Marshal(req)
	}
	r, _ := http.NewRequest(http.MethodPost, h.url+path, bytes.NewReader(body))
	r.Header.Set("Content-Type", ct)
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		h.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	if got := res.Header.Get("Content-Type"); got != ct {
		h.t.Fatalf("%s: response Content-Type %q, want %q", path, got, ct)
	}
	unmarshal := proto.Unmarshal
	if asJSON {
		unmarshal = protojson.Unmarshal
	}
	if res.StatusCode >= 300 {
		var e litecomv1.Error
		if err := unmarshal(raw, &e); err != nil {
			h.t.Fatalf("%s: undecodable error body %q", path, raw)
		}
		return res.StatusCode, &e
	}
	if err := unmarshal(raw, resp); err != nil {
		h.t.Fatalf("%s: %v", path, err)
	}
	return res.StatusCode, nil
}

func TestSignInFlows(t *testing.T) {
	h := newHarness(t)
	setupToken, err := h.auth.PrepareSetup(t.Context())
	if err != nil || setupToken == "" {
		t.Fatalf("PrepareSetup: %q, %v", setupToken, err)
	}

	var admin litecomv1.AuthResponse
	if status, e := h.call("/v1/auth/setup", "", true, &litecomv1.SetupRequest{SetupToken: "wrong", Username: "root", Password: "long enough"}, &admin); status != 401 {
		t.Fatalf("setup with a wrong token: %d %v", status, e)
	}
	if status, e := h.call("/v1/auth/setup", "", true, &litecomv1.SetupRequest{SetupToken: setupToken, Username: "Root", DisplayName: "Root", Password: "long enough"}, &admin); status != 201 {
		t.Fatalf("setup: %d %v", status, e)
	}
	if admin.GetUser().GetUsername() != "root" || admin.GetUser().GetRole() != litecomv1.UserRole_USER_ROLE_ADMIN || admin.GetSessionToken() == "" {
		t.Fatalf("setup response: %v", &admin)
	}
	if status, _ := h.call("/v1/auth/setup", "", false, &litecomv1.SetupRequest{SetupToken: setupToken, Username: "again", Password: "long enough"}, &admin); status != 401 {
		t.Fatalf("second setup with the used token: %d", status)
	}
	if tok, _ := h.auth.PrepareSetup(t.Context()); tok != "" {
		t.Fatal("a restarted server with users must not issue a setup token")
	}

	// Login works in both encodings; failures do not say which part was wrong.
	var login litecomv1.AuthResponse
	if status, e := h.call("/v1/auth/login", "", false, &litecomv1.LoginRequest{Username: "root", Password: "long enough"}, &login); status != 200 {
		t.Fatalf("protobuf login: %d %v", status, e)
	}
	_, wrongPassword := h.call("/v1/auth/login", "", true, &litecomv1.LoginRequest{Username: "root", Password: "nope nope"}, &login)
	_, noUser := h.call("/v1/auth/login", "", true, &litecomv1.LoginRequest{Username: "ghost", Password: "nope nope"}, &login)
	if wrongPassword == nil || noUser == nil || wrongPassword.GetMessage() != noUser.GetMessage() {
		t.Fatalf("login failures differ: %v / %v", wrongPassword, noUser)
	}

	// Invites: admin only; the link is always returned; email is sent when configured.
	var inv litecomv1.CreateInviteResponse
	if status, e := h.call("/v1/invites", admin.GetSessionToken(), true, &litecomv1.CreateInviteRequest{Email: "New.Person@Example.com"}, &inv); status != 201 {
		t.Fatalf("create invite: %d %v", status, e)
	}
	if !inv.GetEmailed() || !strings.HasPrefix(inv.GetInviteUrl(), "https://chat.example.com/invite#") {
		t.Fatalf("invite: %v", &inv)
	}
	if len(h.mailer.sent) != 1 || !strings.Contains(h.mailer.sent[0], inv.GetInviteUrl()) || !strings.HasPrefix(h.mailer.sent[0], "new.person@example.com") {
		t.Fatalf("invite email: %q", h.mailer.sent)
	}
	var lookup litecomv1.LookupInviteResponse
	if status, e := h.call("/v1/invites/lookup", "", true, &litecomv1.LookupInviteRequest{InviteToken: inv.GetInviteToken()}, &lookup); status != 200 || lookup.GetEmail() != "new.person@example.com" {
		t.Fatalf("lookup: %d %v %v", status, e, &lookup)
	}

	var member litecomv1.AuthResponse
	if status, e := h.call("/v1/auth/register", "", true, &litecomv1.RegisterRequest{InviteToken: inv.GetInviteToken(), Username: "root", Password: "long enough"}, &member); status != 409 {
		t.Fatalf("register with a taken username: %d %v", status, e)
	}
	if status, e := h.call("/v1/auth/register", "", true, &litecomv1.RegisterRequest{InviteToken: inv.GetInviteToken(), Username: "newbie", Password: "short"}, &member); status != 400 {
		t.Fatalf("register with a short password: %d %v", status, e)
	}
	if status, e := h.call("/v1/auth/register", "", true, &litecomv1.RegisterRequest{InviteToken: inv.GetInviteToken(), Username: "newbie", Password: "long enough"}, &member); status != 201 {
		t.Fatalf("register: %d %v", status, e)
	}
	if member.GetUser().GetRole() != litecomv1.UserRole_USER_ROLE_MEMBER || member.GetUser().GetDisplayName() != "newbie" {
		t.Fatalf("registered user: %v", member.GetUser())
	}
	if status, _ := h.call("/v1/auth/register", "", true, &litecomv1.RegisterRequest{InviteToken: inv.GetInviteToken(), Username: "second", Password: "long enough"}, &member); status != 404 {
		t.Fatalf("reusing an invite: %d", status)
	}
	if status, _ := h.call("/v1/invites", member.GetSessionToken(), true, &litecomv1.CreateInviteRequest{Email: "x@example.com"}, &inv); status != 403 {
		t.Fatalf("member creating an invite: %d", status)
	}

	// When email fails, the admin still gets the link.
	h.mailer.fail = true
	if status, e := h.call("/v1/invites", admin.GetSessionToken(), true, &litecomv1.CreateInviteRequest{Email: "other@example.com"}, &inv); status != 201 || inv.GetEmailed() || inv.GetInviteUrl() == "" {
		t.Fatalf("invite with email down: %d %v %v", status, e, &inv)
	}

	// Logout ends only that session.
	var out litecomv1.LogoutResponse
	if status, e := h.call("/v1/auth/logout", admin.GetSessionToken(), true, &litecomv1.LogoutRequest{}, &out); status != 200 {
		t.Fatalf("logout: %d %v", status, e)
	}
	if status, _ := h.call("/v1/auth/logout", admin.GetSessionToken(), true, &litecomv1.LogoutRequest{}, &out); status != 401 {
		t.Fatalf("using a logged-out session: %d", status)
	}
	if status, _ := h.call("/v1/invites", login.GetSessionToken(), true, &litecomv1.CreateInviteRequest{Email: "y@example.com"}, &inv); status != 201 {
		t.Fatalf("the admin's other session should still work: %d", status)
	}
}

func TestLoginIsRateLimited(t *testing.T) {
	h := newHarness(t)
	var resp litecomv1.AuthResponse
	limited := false
	for range 15 {
		if status, _ := h.call("/v1/auth/login", "", true, &litecomv1.LoginRequest{Username: "someone", Password: "wrong password"}, &resp); status == http.StatusTooManyRequests {
			limited = true
			break
		}
	}
	if !limited {
		t.Fatal("15 rapid failed logins were never rate limited")
	}
}

func TestMalformedRequests(t *testing.T) {
	h := newHarness(t)
	res, err := http.Post(h.url+"/v1/auth/login", "text/plain", strings.NewReader("hello"))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("wrong content type: %d", res.StatusCode)
	}
	res, err = http.Post(h.url+"/v1/auth/login", "application/json", strings.NewReader("{not json"))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("malformed JSON: %d", res.StatusCode)
	}
}
