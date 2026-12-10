package server

import (
	"net/http"
	"strconv"

	litecomv1 "github.com/dankennedy/litecom/gen/litecom/v1"
	"github.com/dankennedy/litecom/internal/store"
)

func commandProto(c store.Command) *litecomv1.ExtensionCommand {
	return &litecomv1.ExtensionCommand{Id: c.ID, Name: c.Name, Url: c.URL, Description: c.Description, Usage: c.Usage}
}

func (s *Server) createCommand(w http.ResponseWriter, r *http.Request) {
	u, err := s.auth.Authenticate(r.Context(), bearerToken(r))
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	var req litecomv1.CreateCommandRequest
	if err := decode(r, &req); err != nil {
		s.writeErr(w, r, err)
		return
	}
	cmd, err := s.chat.CreateCommand(r.Context(), u, req.GetName(), req.GetUrl(), req.GetDescription(), req.GetUsage())
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	write(w, r, http.StatusCreated, &litecomv1.CreateCommandResponse{Command: commandProto(cmd), SigningSecret: cmd.Secret})
}

func (s *Server) listCommands(w http.ResponseWriter, r *http.Request) {
	u, err := s.auth.Authenticate(r.Context(), bearerToken(r))
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	cmds, err := s.chat.ListExtensionCommands(r.Context(), u)
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	out := &litecomv1.ListCommandsResponse{}
	for _, c := range cmds {
		out.Commands = append(out.Commands, commandProto(c))
	}
	write(w, r, http.StatusOK, out)
}

func (s *Server) deleteCommand(w http.ResponseWriter, r *http.Request) {
	u, err := s.auth.Authenticate(r.Context(), bearerToken(r))
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if err := s.chat.DeleteCommand(r.Context(), u, id); err != nil {
		s.writeErr(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
