// Package auth implements accounts and sessions (decision 0010): the first-admin setup token,
// invites, password sign-in and sliding sessions.
package auth

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"net/mail"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	litecomv1 "github.com/dankennedy/litecom/gen/litecom/v1"
	"github.com/dankennedy/litecom/internal/apierr"
	mailer "github.com/dankennedy/litecom/internal/mail"
	"github.com/dankennedy/litecom/internal/store"
)

const (
	SessionLifetime = 30 * 24 * time.Hour
	// Sessions are extended at most this often, so authenticated requests rarely write.
	touchInterval   = time.Hour
	InviteLifetime  = 7 * 24 * time.Hour
	SetupLifetime   = 24 * time.Hour
	minPasswordLen  = 8
	maxPasswordLen  = 256
	maxDisplayName  = 64
	loginAttemptGap = 6 * time.Second // refill rate: 10 attempts a minute
	loginBurst      = 10
)

var usernamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{1,31}$`)

// Config configures a Service.
type Config struct {
	// PublicURL is the base URL people use to reach the server, for setup and invite links.
	PublicURL string
	// Mailer sends invite emails; nil when email is not configured.
	Mailer mailer.Mailer
	Log    *slog.Logger
	Now    func() time.Time
}

type Service struct {
	store     store.Store
	publicURL string
	mailer    mailer.Mailer
	log       *slog.Logger
	now       func() time.Time
	byName    *limiter
	byAddr    *limiter
	// dummyHash is verified when a username does not exist, so a failed login takes the same
	// time either way and does not reveal which usernames exist. It is made on first use: hashing
	// allocates 19 MiB, which would otherwise sit in an idle server's memory from startup.
	dummyHash func() []byte

	mu           sync.Mutex
	setupHash    []byte
	setupExpires time.Time
}

func New(s store.Store, cfg Config) *Service {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	return &Service{
		store:     s,
		publicURL: strings.TrimRight(cfg.PublicURL, "/"),
		mailer:    cfg.Mailer,
		log:       cfg.Log,
		now:       cfg.Now,
		byName:    newLimiter(loginAttemptGap, loginBurst),
		byAddr:    newLimiter(loginAttemptGap, loginBurst*3),
		dummyHash: sync.OnceValue(func() []byte { return HashPassword("not a real password") }),
	}
}

// Result is a signed-in session.
type Result struct {
	Token     string
	User      store.User
	ExpiresAt time.Time
}

// PrepareSetup issues a one-time setup token when the server has no users, and logs the setup
// URL for whoever can read the server's logs. Each start issues a new token. It returns the token,
// or "" when setup is not needed.
func (s *Service) PrepareSetup(ctx context.Context) (string, error) {
	n, err := s.store.CountUsers(ctx)
	if err != nil || n > 0 {
		return "", err
	}
	token, hash := NewToken()
	s.mu.Lock()
	s.setupHash, s.setupExpires = hash, s.now().Add(SetupLifetime)
	s.mu.Unlock()
	s.log.Warn("no accounts exist; open the setup URL to create the first admin",
		"setup_url", s.publicURL+"/setup#"+token, "setup_token", token, "expires", s.setupExpires.UTC().Format(time.RFC3339))
	return token, nil
}

func (s *Service) Setup(ctx context.Context, req *litecomv1.SetupRequest) (Result, error) {
	s.mu.Lock()
	valid := s.setupHash != nil && s.now().Before(s.setupExpires) &&
		subtle.ConstantTimeCompare(s.setupHash, HashToken(req.GetSetupToken())) == 1
	s.mu.Unlock()
	if !valid {
		return Result{}, apierr.Unauthenticated
	}
	nu, err := newUser(req.GetUsername(), req.GetDisplayName(), req.GetPassword(), store.RoleAdmin)
	if err != nil {
		return Result{}, err
	}
	if req.GetEmail() != "" {
		if nu.Email, err = normaliseEmail(req.GetEmail()); err != nil {
			return Result{}, err
		}
	}
	u, err := s.store.CreateFirstUser(ctx, nu)
	if errors.Is(err, store.ErrExists) {
		return Result{}, apierr.New(litecomv1.ErrorCode_ERROR_CODE_CONFLICT, "setup has already been completed")
	}
	if err != nil {
		return Result{}, err
	}
	s.mu.Lock()
	s.setupHash = nil
	s.mu.Unlock()
	s.log.Info("first admin created", "user_id", u.ID, "username", u.Username)
	return s.startSession(ctx, u)
}

func (s *Service) Login(ctx context.Context, req *litecomv1.LoginRequest, remoteAddr string) (Result, error) {
	username := strings.ToLower(strings.TrimSpace(req.GetUsername()))
	now := s.now()
	if !s.byAddr.allow(remoteAddr, now) || !s.byName.allow(username, now) {
		return Result{}, apierr.RateLimited
	}
	u, err := s.store.UserByUsername(ctx, username)
	switch {
	case errors.Is(err, store.ErrNotFound):
		VerifyPassword(s.dummyHash(), req.GetPassword())
		return Result{}, apierr.New(litecomv1.ErrorCode_ERROR_CODE_UNAUTHENTICATED, "wrong username or password")
	case err != nil:
		return Result{}, err
	}
	if u.Role == store.RoleBot || !VerifyPassword(u.PasswordHash, req.GetPassword()) {
		return Result{}, apierr.New(litecomv1.ErrorCode_ERROR_CODE_UNAUTHENTICATED, "wrong username or password")
	}
	return s.startSession(ctx, u)
}

func (s *Service) Register(ctx context.Context, req *litecomv1.RegisterRequest) (Result, error) {
	tokenHash := HashToken(req.GetInviteToken())
	inv, err := s.store.InviteByTokenHash(ctx, tokenHash)
	if err != nil {
		return Result{}, inviteErr(err)
	}
	nu, err := newUser(req.GetUsername(), req.GetDisplayName(), req.GetPassword(), store.RoleMember)
	if err != nil {
		return Result{}, err
	}
	nu.Email = inv.Email
	u, err := s.store.RegisterWithInvite(ctx, tokenHash, nu, s.now())
	if errors.Is(err, store.ErrExists) {
		return Result{}, apierr.New(litecomv1.ErrorCode_ERROR_CODE_CONFLICT, "that username is taken")
	}
	if err != nil {
		return Result{}, inviteErr(err)
	}
	s.log.Info("account created from invite", "user_id", u.ID, "username", u.Username)
	return s.startSession(ctx, u)
}

func inviteErr(err error) error {
	if errors.Is(err, store.ErrNotFound) {
		return apierr.New(litecomv1.ErrorCode_ERROR_CODE_NOT_FOUND, "this invite is invalid, used or expired")
	}
	return err
}

// StartSession signs a user in after another method (such as a passkey) proved who they are.
func (s *Service) StartSession(ctx context.Context, u store.User) (Result, error) {
	return s.startSession(ctx, u)
}

func (s *Service) startSession(ctx context.Context, u store.User) (Result, error) {
	token, hash := NewToken()
	now := s.now()
	expires := now.Add(SessionLifetime)
	if err := s.store.CreateSession(ctx, store.Session{TokenHash: hash, UserID: u.ID, CreatedAt: now, LastUsedAt: now, ExpiresAt: expires}); err != nil {
		return Result{}, err
	}
	return Result{Token: token, User: u, ExpiresAt: expires}, nil
}

// Authenticate resolves a session token to its user, extending the session when it is used.
func (s *Service) Authenticate(ctx context.Context, token string) (store.User, error) {
	if token == "" {
		return store.User{}, apierr.Unauthenticated
	}
	hash := HashToken(token)
	sess, err := s.store.SessionByTokenHash(ctx, hash)
	if errors.Is(err, store.ErrNotFound) {
		return store.User{}, apierr.Unauthenticated
	}
	if err != nil {
		return store.User{}, err
	}
	now := s.now()
	if !now.Before(sess.ExpiresAt) {
		_ = s.store.DeleteSession(ctx, hash)
		return store.User{}, apierr.Unauthenticated
	}
	u, err := s.store.UserByID(ctx, sess.UserID)
	if errors.Is(err, store.ErrNotFound) {
		return store.User{}, apierr.Unauthenticated
	}
	if err != nil {
		return store.User{}, err
	}
	// Bot tokens do not expire, so they are never "extended" to a 30-day expiry.
	if u.Role != store.RoleBot && now.Sub(sess.LastUsedAt) >= touchInterval {
		if err := s.store.TouchSession(ctx, hash, now, now.Add(SessionLifetime)); err != nil {
			s.log.Warn("could not extend session", "user_id", sess.UserID, "error", err)
		}
	}
	return u, nil
}

// botTokenExpiry is far enough away to mean "never" while keeping the session model unchanged.
var botTokenExpiry = time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)

// IssueBotToken revokes a bot's existing tokens and returns a new one that does not expire.
func (s *Service) IssueBotToken(ctx context.Context, bot store.User) (string, error) {
	if bot.Role != store.RoleBot {
		return "", apierr.Invalid("only bot accounts have tokens")
	}
	if err := s.store.DeleteSessionsForUser(ctx, bot.ID); err != nil {
		return "", err
	}
	token, hash := NewToken()
	now := s.now()
	if err := s.store.CreateSession(ctx, store.Session{TokenHash: hash, UserID: bot.ID, CreatedAt: now, LastUsedAt: now, ExpiresAt: botTokenExpiry}); err != nil {
		return "", err
	}
	return token, nil
}

func (s *Service) Logout(ctx context.Context, token string) error {
	return s.store.DeleteSession(ctx, HashToken(token))
}

// Invite is a created invite. URL and Token are always set, so the admin can share the link by
// other means when Emailed is false.
type Invite struct {
	URL       string
	Token     string
	Emailed   bool
	ExpiresAt time.Time
}

func (s *Service) CreateInvite(ctx context.Context, by store.User, email string) (Invite, error) {
	if by.Role != store.RoleAdmin {
		return Invite{}, apierr.Forbidden
	}
	email, err := normaliseEmail(email)
	if err != nil {
		return Invite{}, err
	}
	token, hash := NewToken()
	now := s.now()
	inv := Invite{URL: s.publicURL + "/invite#" + token, Token: token, ExpiresAt: now.Add(InviteLifetime)}
	if err := s.store.CreateInvite(ctx, store.Invite{TokenHash: hash, Email: email, CreatedBy: by.ID, CreatedAt: now, ExpiresAt: inv.ExpiresAt}); err != nil {
		return Invite{}, err
	}
	if s.mailer != nil {
		body := fmt.Sprintf("%s has invited you to litecom.\n\nOpen this link to choose a username and password:\n%s\n\nThe link works once and expires on %s.\n",
			by.DisplayName, inv.URL, inv.ExpiresAt.UTC().Format("2 January 2006 15:04 MST"))
		if err := s.mailer.Send(ctx, email, "You're invited to litecom", body); err != nil {
			s.log.Warn("invite email not sent; share the link another way", "error", err)
		} else {
			inv.Emailed = true
		}
	}
	return inv, nil
}

func (s *Service) LookupInvite(ctx context.Context, token string) (store.Invite, error) {
	inv, err := s.store.InviteByTokenHash(ctx, HashToken(token))
	if err != nil {
		return store.Invite{}, inviteErr(err)
	}
	if !inv.UsedAt.IsZero() || !s.now().Before(inv.ExpiresAt) {
		return store.Invite{}, inviteErr(store.ErrNotFound)
	}
	return inv, nil
}

func newUser(username, displayName, password string, role store.Role) (store.NewUser, error) {
	username = strings.ToLower(strings.TrimSpace(username))
	if !usernamePattern.MatchString(username) {
		return store.NewUser{}, apierr.Invalid("usernames are 2 to 32 characters: letters, digits, '.', '_' or '-'")
	}
	displayName = strings.TrimSpace(displayName)
	if displayName == "" {
		displayName = username
	}
	if utf8.RuneCountInString(displayName) > maxDisplayName {
		return store.NewUser{}, apierr.Invalid("display names are at most %d characters", maxDisplayName)
	}
	if n := utf8.RuneCountInString(password); n < minPasswordLen || n > maxPasswordLen {
		return store.NewUser{}, apierr.Invalid("passwords are %d to %d characters", minPasswordLen, maxPasswordLen)
	}
	return store.NewUser{Username: username, DisplayName: displayName, PasswordHash: HashPassword(password), Role: role}, nil
}

func normaliseEmail(email string) (string, error) {
	addr, err := mail.ParseAddress(strings.TrimSpace(email))
	if err != nil || addr.Name != "" {
		return "", apierr.Invalid("not a valid email address")
	}
	return strings.ToLower(addr.Address), nil
}
