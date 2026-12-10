package server

import (
	"encoding/json"
	"io"
	"net/http"

	"github.com/dankennedy/litecom/internal/apierr"
)

// Passkey endpoints speak plain JSON (WebAuthn's own formats), not the protocol's messages.

type ceremonyResponse struct {
	SessionID string `json:"sessionId"`
	Options   any    `json:"options"`
}

type finishRequest struct {
	SessionID  string          `json:"sessionId"`
	Name       string          `json:"name"`
	Credential json.RawMessage `json:"credential"`
}

func readFinish(r *http.Request) (finishRequest, error) {
	var req finishRequest
	body, err := io.ReadAll(http.MaxBytesReader(nil, r.Body, maxBodyBytes))
	if err != nil || json.Unmarshal(body, &req) != nil || req.SessionID == "" || len(req.Credential) == 0 {
		return req, apierr.Invalid("expected sessionId and credential")
	}
	return req, nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", contentJSON)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) passkeyRegisterBegin(w http.ResponseWriter, r *http.Request) {
	u, err := s.auth.Authenticate(r.Context(), bearerToken(r))
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	id, options, err := s.passkeys.BeginRegistration(r.Context(), u)
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, ceremonyResponse{SessionID: id, Options: options})
}

func (s *Server) passkeyRegisterFinish(w http.ResponseWriter, r *http.Request) {
	u, err := s.auth.Authenticate(r.Context(), bearerToken(r))
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	req, err := readFinish(r)
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	if err := s.passkeys.FinishRegistration(r.Context(), u, req.SessionID, req.Name, req.Credential); err != nil {
		s.writeErr(w, r, err)
		return
	}
	w.WriteHeader(http.StatusCreated)
}

func (s *Server) passkeyLoginBegin(w http.ResponseWriter, r *http.Request) {
	id, options, err := s.passkeys.BeginLogin()
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, ceremonyResponse{SessionID: id, Options: options})
}

func (s *Server) passkeyLoginFinish(w http.ResponseWriter, r *http.Request) {
	req, err := readFinish(r)
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	res, err := s.passkeys.FinishLogin(r.Context(), req.SessionID, req.Credential)
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	write(w, r, http.StatusOK, authResponse(res))
}

func (s *Server) passkeyList(w http.ResponseWriter, r *http.Request) {
	u, err := s.auth.Authenticate(r.Context(), bearerToken(r))
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	list, err := s.passkeys.List(r.Context(), u)
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) passkeyDelete(w http.ResponseWriter, r *http.Request) {
	u, err := s.auth.Authenticate(r.Context(), bearerToken(r))
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	if err := s.passkeys.Delete(r.Context(), u, r.PathValue("id")); err != nil {
		s.writeErr(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
