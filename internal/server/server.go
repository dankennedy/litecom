// Package server wires litecom's HTTP and WebSocket endpoints.
package server

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	"github.com/dankennedy/litecom/internal/auth"
	"github.com/dankennedy/litecom/internal/blob"
	"github.com/dankennedy/litecom/internal/chat"
	"github.com/dankennedy/litecom/internal/passkey"
	"github.com/dankennedy/litecom/internal/store"
	"github.com/dankennedy/litecom/internal/webui"
)

// Version is set at build time with -ldflags "-X github.com/dankennedy/litecom/internal/server.Version=...".
var Version = "dev"

type Server struct {
	store     store.Store
	auth      *auth.Service
	chat      *chat.Service
	blobs     blob.Store
	passkeys  *passkey.Service
	maxUpload int64
	log       *slog.Logger
}

// Deps are the server's collaborators. Chat and Blobs may be nil, which disables the WebSocket
// and avatar endpoints respectively (for tests that do not need them).
type Deps struct {
	Store store.Store
	Auth  *auth.Service
	Chat  *chat.Service
	Blobs blob.Store
	// Passkeys is nil when the public URL cannot carry passkeys; the endpoints are then absent.
	Passkeys *passkey.Service
	// MaxUploadBytes limits file uploads (default 25 MB).
	MaxUploadBytes int64
	Log            *slog.Logger
}

func New(d Deps) *Server {
	if d.Log == nil {
		d.Log = slog.Default()
	}
	if d.MaxUploadBytes <= 0 {
		d.MaxUploadBytes = 25 << 20
	}
	return &Server{store: d.Store, auth: d.Auth, chat: d.Chat, blobs: d.Blobs, passkeys: d.Passkeys, maxUpload: d.MaxUploadBytes, log: d.Log}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.healthz)
	mux.HandleFunc("GET /readyz", s.readyz)
	mux.HandleFunc("GET /version", s.version)
	mux.Handle("/", webui.Handler())
	mux.HandleFunc("POST /v1/auth/setup", s.setup)
	mux.HandleFunc("POST /v1/auth/login", s.login)
	mux.HandleFunc("POST /v1/auth/register", s.register)
	mux.HandleFunc("POST /v1/auth/logout", s.logout)
	mux.HandleFunc("POST /v1/invites", s.createInvite)
	mux.HandleFunc("POST /v1/invites/lookup", s.lookupInvite)
	if s.chat != nil {
		mux.Handle("GET /v1/ws", s.chat)
		mux.HandleFunc("POST /v1/integrations/commands", s.createCommand)
		mux.HandleFunc("GET /v1/integrations/commands", s.listCommands)
		mux.HandleFunc("DELETE /v1/integrations/commands/{id}", s.deleteCommand)
		mux.HandleFunc("POST /v1/integrations/incoming", s.createIncoming)
		mux.HandleFunc("GET /v1/integrations/incoming", s.listWebhooks(store.WebhookIncoming))
		mux.HandleFunc("DELETE /v1/integrations/incoming/{id}", s.deleteWebhook(store.WebhookIncoming))
		mux.HandleFunc("POST /v1/integrations/outgoing", s.createOutgoing)
		mux.HandleFunc("GET /v1/integrations/outgoing", s.listWebhooks(store.WebhookOutgoing))
		mux.HandleFunc("DELETE /v1/integrations/outgoing/{id}", s.deleteWebhook(store.WebhookOutgoing))
		mux.HandleFunc("POST /hooks/{token}", s.postHook)
		mux.HandleFunc("POST /hooks/response/{token}", s.respond)
		mux.HandleFunc("POST /v1/integrations/bots", s.createBot)
		mux.HandleFunc("GET /v1/integrations/bots", s.listBots)
		mux.HandleFunc("POST /v1/integrations/bots/{id}/token", s.botToken)
		mux.HandleFunc("DELETE /v1/integrations/bots/{id}/token", s.botToken)
	}
	if s.passkeys != nil {
		mux.HandleFunc("POST /v1/passkeys/register/begin", s.passkeyRegisterBegin)
		mux.HandleFunc("POST /v1/passkeys/register/finish", s.passkeyRegisterFinish)
		mux.HandleFunc("POST /v1/passkeys/login/begin", s.passkeyLoginBegin)
		mux.HandleFunc("POST /v1/passkeys/login/finish", s.passkeyLoginFinish)
		mux.HandleFunc("GET /v1/passkeys", s.passkeyList)
		mux.HandleFunc("DELETE /v1/passkeys/{id}", s.passkeyDelete)
	}
	if s.blobs != nil {
		mux.HandleFunc("POST /v1/users/me/avatar", s.uploadAvatar)
		mux.HandleFunc("DELETE /v1/users/me/avatar", s.deleteAvatar)
		mux.HandleFunc("GET /v1/avatars/{user_id}/{size}", s.getAvatar)
		if s.chat != nil {
			mux.HandleFunc("POST /v1/files", s.uploadFile)
			mux.HandleFunc("GET /v1/files/{id}", s.getFile)
			mux.HandleFunc("GET /v1/files/{id}/preview", s.getFile)
		}
	}
	return mux
}

// healthz reports that the process is serving; it does not touch storage, so a slow disk does
// not get the container restarted.
func (s *Server) healthz(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusOK)
}

func (s *Server) readyz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.store.Ping(ctx); err != nil {
		http.Error(w, "storage unavailable", http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func (s *Server) version(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"version": Version})
}
