// Package server wires litecom's HTTP and WebSocket endpoints.
package server

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	"github.com/dankennedy/litecom/internal/auth"
	"github.com/dankennedy/litecom/internal/chat"
	"github.com/dankennedy/litecom/internal/store"
)

// Version is set at build time with -ldflags "-X github.com/dankennedy/litecom/internal/server.Version=...".
var Version = "dev"

type Server struct {
	store store.Store
	auth  *auth.Service
	chat  *chat.Service
	log   *slog.Logger
}

// New builds the HTTP server. chat may be nil, which disables the WebSocket endpoint.
func New(s store.Store, a *auth.Service, c *chat.Service, log *slog.Logger) *Server {
	if log == nil {
		log = slog.Default()
	}
	return &Server{store: s, auth: a, chat: c, log: log}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.healthz)
	mux.HandleFunc("GET /readyz", s.readyz)
	mux.HandleFunc("GET /version", s.version)
	mux.HandleFunc("POST /v1/auth/setup", s.setup)
	mux.HandleFunc("POST /v1/auth/login", s.login)
	mux.HandleFunc("POST /v1/auth/register", s.register)
	mux.HandleFunc("POST /v1/auth/logout", s.logout)
	mux.HandleFunc("POST /v1/invites", s.createInvite)
	mux.HandleFunc("POST /v1/invites/lookup", s.lookupInvite)
	if s.chat != nil {
		mux.Handle("GET /v1/ws", s.chat)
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
