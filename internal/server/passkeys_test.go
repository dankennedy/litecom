package server_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/descope/virtualwebauthn"

	litecomv1 "github.com/dankennedy/litecom/gen/litecom/v1"
	"github.com/dankennedy/litecom/internal/auth"
	"github.com/dankennedy/litecom/internal/passkey"
	"github.com/dankennedy/litecom/internal/server"
	"github.com/dankennedy/litecom/internal/store/sqlite"
)

func postJSON(t *testing.T, url, token string, body any) (int, []byte) {
	t.Helper()
	raw, _ := json.Marshal(body)
	r, _ := http.NewRequest("POST", url, bytes.NewReader(raw))
	r.Header.Set("Content-Type", "application/json")
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	out, _ := io.ReadAll(res.Body)
	return res.StatusCode, out
}

type ceremony struct {
	SessionID string `json:"sessionId"`
	Options   struct {
		PublicKey json.RawMessage `json:"publicKey"`
	} `json:"options"`
}

func TestPasskeyRegisterAndSignIn(t *testing.T) {
	st, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "litecom.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	a := auth.New(st, auth.Config{})
	setup, _ := a.PrepareSetup(t.Context())
	root, err := a.Setup(t.Context(), &litecomv1.SetupRequest{SetupToken: setup, Username: "root", Password: "long enough"})
	if err != nil {
		t.Fatal(err)
	}
	pk, err := passkey.New(st, a, "https://chat.example.com")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(server.New(server.Deps{Store: st, Auth: a, Passkeys: pk}).Handler())
	defer srv.Close()

	rp := virtualwebauthn.RelyingParty{ID: "chat.example.com", Name: "litecom", Origin: "https://chat.example.com"}
	authenticator := virtualwebauthn.NewAuthenticatorWithOptions(virtualwebauthn.AuthenticatorOptions{UserHandle: []byte{0, 0, 0, 0, 0, 0, 0, byte(root.User.ID)}})
	cred := virtualwebauthn.NewCredential(virtualwebauthn.KeyTypeEC2)

	// Register: begin needs a session; finish verifies the attestation.
	if status, _ := postJSON(t, srv.URL+"/v1/passkeys/register/begin", "", nil); status != 401 {
		t.Fatalf("anonymous register: %d", status)
	}
	status, body := postJSON(t, srv.URL+"/v1/passkeys/register/begin", root.Token, nil)
	var reg ceremony
	if status != 200 || json.Unmarshal(body, &reg) != nil {
		t.Fatalf("register begin: %d %s", status, body)
	}
	opts, err := virtualwebauthn.ParseAttestationOptions(string(reg.Options.PublicKey))
	if err != nil {
		t.Fatal(err)
	}
	attestation := virtualwebauthn.CreateAttestationResponse(rp, authenticator, cred, *opts)
	if status, body := postJSON(t, srv.URL+"/v1/passkeys/register/finish", root.Token, map[string]any{"sessionId": reg.SessionID, "name": "Laptop", "credential": json.RawMessage(attestation)}); status != 201 {
		t.Fatalf("register finish: %d %s", status, body)
	}
	authenticator.AddCredential(cred)
	// The ceremony is single use.
	if status, _ := postJSON(t, srv.URL+"/v1/passkeys/register/finish", root.Token, map[string]any{"sessionId": reg.SessionID, "credential": json.RawMessage(attestation)}); status != 400 {
		t.Fatalf("replayed registration: %d", status)
	}

	// Sign in without a username.
	signIn := func(c virtualwebauthn.Credential) (int, []byte) {
		_, body := postJSON(t, srv.URL+"/v1/passkeys/login/begin", "", nil)
		var login ceremony
		if err := json.Unmarshal(body, &login); err != nil {
			t.Fatal(err)
		}
		opts, err := virtualwebauthn.ParseAssertionOptions(string(login.Options.PublicKey))
		if err != nil {
			t.Fatal(err)
		}
		assertion := virtualwebauthn.CreateAssertionResponse(rp, authenticator, c, *opts)
		return postJSON(t, srv.URL+"/v1/passkeys/login/finish", "", map[string]any{"sessionId": login.SessionID, "credential": json.RawMessage(assertion)})
	}
	status, body = signIn(cred)
	var res struct {
		SessionToken string `json:"sessionToken"`
		User         struct {
			Username string `json:"username"`
		} `json:"user"`
	}
	if status != 200 || json.Unmarshal(body, &res) != nil || res.SessionToken == "" || res.User.Username != "root" {
		t.Fatalf("passkey sign-in: %d %s", status, body)
	}
	if _, err := a.Authenticate(t.Context(), res.SessionToken); err != nil {
		t.Fatalf("the passkey session does not work: %v", err)
	}

	// A key the server never registered is refused.
	if status, _ := signIn(virtualwebauthn.NewCredential(virtualwebauthn.KeyTypeEC2)); status != 401 {
		t.Fatalf("unregistered passkey: %d", status)
	}

	// List and delete.
	r, _ := http.NewRequest("GET", srv.URL+"/v1/passkeys", nil)
	r.Header.Set("Authorization", "Bearer "+root.Token)
	listRes, _ := http.DefaultClient.Do(r)
	var list []passkey.Info
	json.NewDecoder(listRes.Body).Decode(&list)
	listRes.Body.Close()
	if len(list) != 1 || list[0].Name != "Laptop" || list[0].LastUsedMs == 0 {
		t.Fatalf("list: %+v", list)
	}
	r, _ = http.NewRequest("DELETE", srv.URL+"/v1/passkeys/"+list[0].ID, nil)
	r.Header.Set("Authorization", "Bearer "+root.Token)
	if delRes, _ := http.DefaultClient.Do(r); delRes.StatusCode != 204 {
		t.Fatalf("delete: %d", delRes.StatusCode)
	}
	if status, _ := signIn(cred); status != 401 {
		t.Fatalf("sign-in with a deleted passkey: %d", status)
	}
}

func TestPasskeysNeedADomain(t *testing.T) {
	for _, url := range []string{"http://192.168.1.10:8080", "", "http://[::1]:8080"} {
		if _, err := passkey.New(nil, nil, url); err != passkey.ErrUnavailable {
			t.Fatalf("%q: got %v, want ErrUnavailable", url, err)
		}
	}
}
