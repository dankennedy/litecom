// Package passkey implements passkey (WebAuthn) registration and sign-in (decision 0010).
// Passkeys are an extra way in: every account keeps its password, because passkeys need HTTPS
// with a trusted certificate and a domain name, which an emergency deployment may not have.
package passkey

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"

	litecomv1 "github.com/dankennedy/litecom/gen/litecom/v1"
	"github.com/dankennedy/litecom/internal/apierr"
	"github.com/dankennedy/litecom/internal/auth"
	"github.com/dankennedy/litecom/internal/store"
)

const ceremonyTimeout = 5 * time.Minute

// ErrUnavailable means the public URL cannot carry passkeys (an IP address, or none).
var ErrUnavailable = errors.New("passkey: needs LITECOM_PUBLIC_URL with a domain name")

type Service struct {
	wa    *webauthn.WebAuthn
	store store.Store
	auth  *auth.Service

	mu       sync.Mutex
	sessions map[string]ceremony
}

type ceremony struct {
	data    webauthn.SessionData
	userID  int64 // 0 for sign-in, where the user is not known until the passkey answers
	expires time.Time
}

// New configures passkeys for the server's public URL. Browsers only allow passkeys for a
// domain name (or localhost) over a secure origin, so an IP address returns ErrUnavailable.
func New(s store.Store, a *auth.Service, publicURL string) (*Service, error) {
	u, err := url.Parse(publicURL)
	if err != nil || u.Hostname() == "" || net.ParseIP(u.Hostname()) != nil {
		return nil, ErrUnavailable
	}
	wa, err := webauthn.New(&webauthn.Config{
		RPID:          u.Hostname(),
		RPDisplayName: "litecom",
		RPOrigins:     []string{u.Scheme + "://" + u.Host},
	})
	if err != nil {
		return nil, fmt.Errorf("passkey: %w", err)
	}
	return &Service{wa: wa, store: s, auth: a, sessions: map[string]ceremony{}}, nil
}

// user adapts a litecom user to webauthn.User. The user handle is the 8-byte user id.
type user struct {
	u     store.User
	creds []webauthn.Credential
}

func (w user) WebAuthnID() []byte                         { return userHandle(w.u.ID) }
func (w user) WebAuthnName() string                       { return w.u.Username }
func (w user) WebAuthnDisplayName() string                { return w.u.DisplayName }
func (w user) WebAuthnCredentials() []webauthn.Credential { return w.creds }

func userHandle(id int64) []byte { return binary.BigEndian.AppendUint64(nil, uint64(id)) }

func (s *Service) load(ctx context.Context, u store.User) (user, error) {
	keys, err := s.store.PasskeysForUser(ctx, u.ID)
	if err != nil {
		return user{}, err
	}
	w := user{u: u}
	for _, k := range keys {
		var c webauthn.Credential
		if err := json.Unmarshal(k.Data, &c); err != nil {
			return user{}, err
		}
		w.creds = append(w.creds, c)
	}
	return w, nil
}

func (s *Service) remember(data *webauthn.SessionData, userID int64) string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	id := base64.RawURLEncoding.EncodeToString(b)
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, c := range s.sessions {
		if now.After(c.expires) {
			delete(s.sessions, k)
		}
	}
	s.sessions[id] = ceremony{data: *data, userID: userID, expires: now.Add(ceremonyTimeout)}
	return id
}

// take returns and forgets a ceremony, so each challenge is answered at most once.
func (s *Service) take(id string, userID int64) (webauthn.SessionData, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.sessions[id]
	delete(s.sessions, id)
	if !ok || time.Now().After(c.expires) || c.userID != userID {
		return webauthn.SessionData{}, apierr.Invalid("this passkey request expired; try again")
	}
	return c.data, nil
}

// BeginRegistration starts adding a passkey to a signed-in user's account.
func (s *Service) BeginRegistration(ctx context.Context, u store.User) (string, *protocol.CredentialCreation, error) {
	w, err := s.load(ctx, u)
	if err != nil {
		return "", nil, err
	}
	var exclude []protocol.CredentialDescriptor
	for _, c := range w.creds {
		exclude = append(exclude, c.Descriptor())
	}
	creation, data, err := s.wa.BeginRegistration(w,
		webauthn.WithResidentKeyRequirement(protocol.ResidentKeyRequirementRequired),
		webauthn.WithExclusions(exclude))
	if err != nil {
		return "", nil, err
	}
	return s.remember(data, u.ID), creation, nil
}

// FinishRegistration verifies the authenticator's response and stores the passkey.
func (s *Service) FinishRegistration(ctx context.Context, u store.User, sessionID, name string, response json.RawMessage) error {
	data, err := s.take(sessionID, u.ID)
	if err != nil {
		return err
	}
	parsed, err := protocol.ParseCredentialCreationResponseBytes(response)
	if err != nil {
		return apierr.Invalid("the passkey response could not be read")
	}
	w, err := s.load(ctx, u)
	if err != nil {
		return err
	}
	cred, err := s.wa.CreateCredential(w, data, parsed)
	if err != nil {
		return apierr.Invalid("the passkey could not be verified")
	}
	raw, err := json.Marshal(cred)
	if err != nil {
		return err
	}
	name = strings.TrimSpace(name)
	if len(name) > 64 {
		name = name[:64]
	}
	return s.store.AddPasskey(ctx, store.Passkey{ID: cred.ID, UserID: u.ID, Name: name, Data: raw, CreatedAt: time.Now()})
}

// BeginLogin starts a username-less sign-in: the browser offers the user's passkeys for this site.
func (s *Service) BeginLogin() (string, *protocol.CredentialAssertion, error) {
	assertion, data, err := s.wa.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		return "", nil, err
	}
	return s.remember(data, 0), assertion, nil
}

// FinishLogin verifies the signed challenge and starts a session for the passkey's owner.
func (s *Service) FinishLogin(ctx context.Context, sessionID string, response json.RawMessage) (auth.Result, error) {
	fail := apierr.New(litecomv1.ErrorCode_ERROR_CODE_UNAUTHENTICATED, "that passkey was not recognised")
	data, err := s.take(sessionID, 0)
	if err != nil {
		return auth.Result{}, err
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes(response)
	if err != nil {
		return auth.Result{}, fail
	}
	var owner store.User
	cred, err := s.wa.ValidateDiscoverableLogin(func(_, handle []byte) (webauthn.User, error) {
		if len(handle) != 8 {
			return nil, errors.New("unknown user handle")
		}
		u, err := s.store.UserByID(ctx, int64(binary.BigEndian.Uint64(handle)))
		if err != nil {
			return nil, err
		}
		owner = u
		return s.load(ctx, u)
	}, data, parsed)
	if err != nil {
		return auth.Result{}, fail
	}
	if raw, err := json.Marshal(cred); err == nil {
		_ = s.store.UsePasskey(ctx, cred.ID, raw, time.Now())
	}
	return s.auth.StartSession(ctx, owner)
}

// Info describes a registered passkey for the account page.
type Info struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	CreatedMs  int64  `json:"createdUnixMs"`
	LastUsedMs int64  `json:"lastUsedUnixMs,omitempty"`
}

func (s *Service) List(ctx context.Context, u store.User) ([]Info, error) {
	keys, err := s.store.PasskeysForUser(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	out := []Info{}
	for _, k := range keys {
		info := Info{ID: base64.RawURLEncoding.EncodeToString(k.ID), Name: k.Name, CreatedMs: k.CreatedAt.UnixMilli()}
		if !k.LastUsedAt.IsZero() {
			info.LastUsedMs = k.LastUsedAt.UnixMilli()
		}
		out = append(out, info)
	}
	return out, nil
}

func (s *Service) Delete(ctx context.Context, u store.User, id string) error {
	raw, err := base64.RawURLEncoding.DecodeString(id)
	if err != nil {
		return apierr.New(litecomv1.ErrorCode_ERROR_CODE_NOT_FOUND, "no such passkey")
	}
	if err := s.store.DeletePasskey(ctx, u.ID, raw); errors.Is(err, store.ErrNotFound) {
		return apierr.New(litecomv1.ErrorCode_ERROR_CODE_NOT_FOUND, "no such passkey")
	} else if err != nil {
		return err
	}
	return nil
}
