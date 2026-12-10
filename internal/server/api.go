package server

import (
	"net"
	"net/http"
	"strings"

	litecomv1 "github.com/dankennedy/litecom/gen/litecom/v1"
	"github.com/dankennedy/litecom/internal/auth"
	"github.com/dankennedy/litecom/internal/store"
)

func bearerToken(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if token, ok := strings.CutPrefix(h, "Bearer "); ok {
		return strings.TrimSpace(token)
	}
	return ""
}

func remoteHost(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func userProto(u store.User) *litecomv1.User {
	return &litecomv1.User{
		Id:            u.ID,
		Username:      u.Username,
		DisplayName:   u.DisplayName,
		Role:          litecomv1.UserRole(u.Role),
		AvatarVersion: u.AvatarVersion,
	}
}

func authResponse(res auth.Result) *litecomv1.AuthResponse {
	return &litecomv1.AuthResponse{SessionToken: res.Token, User: userProto(res.User), ExpiresUnixMs: res.ExpiresAt.UnixMilli()}
}

func (s *Server) setup(w http.ResponseWriter, r *http.Request) {
	var req litecomv1.SetupRequest
	if err := decode(r, &req); err != nil {
		s.writeErr(w, r, err)
		return
	}
	res, err := s.auth.Setup(r.Context(), &req)
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	s.ensureDefaultChannel(r)
	write(w, r, http.StatusCreated, authResponse(res))
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var req litecomv1.LoginRequest
	if err := decode(r, &req); err != nil {
		s.writeErr(w, r, err)
		return
	}
	res, err := s.auth.Login(r.Context(), &req, remoteHost(r))
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	write(w, r, http.StatusOK, authResponse(res))
}

func (s *Server) register(w http.ResponseWriter, r *http.Request) {
	var req litecomv1.RegisterRequest
	if err := decode(r, &req); err != nil {
		s.writeErr(w, r, err)
		return
	}
	res, err := s.auth.Register(r.Context(), &req)
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	if s.chat != nil {
		// Connected clients load the user directory once, so they must hear about newcomers.
		s.chat.UserUpdated(res.User)
	}
	s.ensureDefaultChannel(r)
	write(w, r, http.StatusCreated, authResponse(res))
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if _, err := s.auth.Authenticate(r.Context(), bearerToken(r)); err != nil {
		s.writeErr(w, r, err)
		return
	}
	if err := s.auth.Logout(r.Context(), bearerToken(r)); err != nil {
		s.writeErr(w, r, err)
		return
	}
	if s.chat != nil {
		s.chat.CloseSession(bearerToken(r))
	}
	write(w, r, http.StatusOK, &litecomv1.LogoutResponse{})
}

func (s *Server) createInvite(w http.ResponseWriter, r *http.Request) {
	u, err := s.auth.Authenticate(r.Context(), bearerToken(r))
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	var req litecomv1.CreateInviteRequest
	if err := decode(r, &req); err != nil {
		s.writeErr(w, r, err)
		return
	}
	inv, err := s.auth.CreateInvite(r.Context(), u, req.GetEmail())
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	write(w, r, http.StatusCreated, &litecomv1.CreateInviteResponse{
		InviteUrl: inv.URL, InviteToken: inv.Token, Emailed: inv.Emailed, ExpiresUnixMs: inv.ExpiresAt.UnixMilli(),
	})
}

func (s *Server) lookupInvite(w http.ResponseWriter, r *http.Request) {
	var req litecomv1.LookupInviteRequest
	if err := decode(r, &req); err != nil {
		s.writeErr(w, r, err)
		return
	}
	inv, err := s.auth.LookupInvite(r.Context(), req.GetInviteToken())
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	write(w, r, http.StatusOK, &litecomv1.LookupInviteResponse{Email: inv.Email, ExpiresUnixMs: inv.ExpiresAt.UnixMilli()})
}

// ensureDefaultChannel adds a new account to the default channel. A failure is logged, not
// returned: the account exists, and the next start-up adds it.
func (s *Server) ensureDefaultChannel(r *http.Request) {
	if s.chat == nil {
		return
	}
	if err := s.chat.EnsureDefaultChannel(r.Context()); err != nil {
		s.log.Error("could not add the new account to the default channel", "error", err)
	}
}
