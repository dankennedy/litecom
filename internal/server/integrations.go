package server

import (
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"

	litecomv1 "github.com/dankennedy/litecom/gen/litecom/v1"
	"github.com/dankennedy/litecom/internal/apierr"
	"github.com/dankennedy/litecom/internal/chat"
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

func incomingProto(w store.Webhook) *litecomv1.IncomingWebhook {
	return &litecomv1.IncomingWebhook{Id: w.ID, Name: w.Name, ChannelId: w.ChannelID, BotUserId: w.BotUserID}
}

func outgoingProto(w store.Webhook) *litecomv1.OutgoingWebhook {
	return &litecomv1.OutgoingWebhook{Id: w.ID, Name: w.Name, ChannelId: w.ChannelID, TriggerWords: w.TriggerWords, Url: w.URL, BotUserId: w.BotUserID}
}

func (s *Server) createIncoming(w http.ResponseWriter, r *http.Request) {
	u, err := s.auth.Authenticate(r.Context(), bearerToken(r))
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	var req litecomv1.CreateIncomingWebhookRequest
	if err := decode(r, &req); err != nil {
		s.writeErr(w, r, err)
		return
	}
	hook, url, err := s.chat.CreateIncomingWebhook(r.Context(), u, req.GetName(), req.GetChannelId())
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	write(w, r, http.StatusCreated, &litecomv1.CreateIncomingWebhookResponse{Webhook: incomingProto(hook), Url: url})
}

func (s *Server) createOutgoing(w http.ResponseWriter, r *http.Request) {
	u, err := s.auth.Authenticate(r.Context(), bearerToken(r))
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	var req litecomv1.CreateOutgoingWebhookRequest
	if err := decode(r, &req); err != nil {
		s.writeErr(w, r, err)
		return
	}
	hook, err := s.chat.CreateOutgoingWebhook(r.Context(), u, req.GetName(), req.GetChannelId(), req.GetTriggerWords(), req.GetUrl())
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	write(w, r, http.StatusCreated, &litecomv1.CreateOutgoingWebhookResponse{Webhook: outgoingProto(hook), SigningSecret: hook.Secret})
}

func (s *Server) listWebhooks(kind store.WebhookKind) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u, err := s.auth.Authenticate(r.Context(), bearerToken(r))
		if err != nil {
			s.writeErr(w, r, err)
			return
		}
		hooks, err := s.chat.ListWebhooks(r.Context(), u, kind)
		if err != nil {
			s.writeErr(w, r, err)
			return
		}
		if kind == store.WebhookIncoming {
			out := &litecomv1.ListIncomingWebhooksResponse{}
			for _, h := range hooks {
				out.Webhooks = append(out.Webhooks, incomingProto(h))
			}
			write(w, r, http.StatusOK, out)
			return
		}
		out := &litecomv1.ListOutgoingWebhooksResponse{}
		for _, h := range hooks {
			out.Webhooks = append(out.Webhooks, outgoingProto(h))
		}
		write(w, r, http.StatusOK, out)
	}
}

func (s *Server) deleteWebhook(kind store.WebhookKind) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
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
		if err := s.chat.DeleteWebhook(r.Context(), u, kind, id); err != nil {
			s.writeErr(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// postHook receives an incoming webhook. It speaks Slack's dialect so existing tools work: a JSON
// body (or a form field "payload" holding JSON) and plain-text replies.
func (s *Server) postHook(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err != nil {
		http.Error(w, "invalid_payload", http.StatusBadRequest)
		return
	}
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt == "application/x-www-form-urlencoded" {
		form, err := url.ParseQuery(string(raw))
		if err != nil {
			http.Error(w, "invalid_payload", http.StatusBadRequest)
			return
		}
		raw = []byte(form.Get("payload"))
	}
	var msg chat.IncomingMessage
	if err := json.Unmarshal(raw, &msg); err != nil {
		http.Error(w, "invalid_payload", http.StatusBadRequest)
		return
	}
	err = s.chat.PostIncoming(r.Context(), r.PathValue("token"), r.Header.Get("Idempotency-Key"), msg)
	if e := apierr.As(err); e != nil {
		switch e.Code {
		case litecomv1.ErrorCode_ERROR_CODE_NOT_FOUND:
			http.Error(w, "no_service", http.StatusNotFound)
		case litecomv1.ErrorCode_ERROR_CODE_RATE_LIMITED:
			http.Error(w, "rate_limited", http.StatusTooManyRequests)
		case litecomv1.ErrorCode_ERROR_CODE_UNAVAILABLE:
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
		default:
			http.Error(w, "invalid_payload: "+e.Message, http.StatusBadRequest)
		}
		return
	}
	if err != nil {
		s.log.Error("incoming webhook failed", "error", err)
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
		return
	}
	io.WriteString(w, "ok")
}

func (s *Server) createBot(w http.ResponseWriter, r *http.Request) {
	u, err := s.auth.Authenticate(r.Context(), bearerToken(r))
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	var req litecomv1.CreateBotRequest
	if err := decode(r, &req); err != nil {
		s.writeErr(w, r, err)
		return
	}
	bot, token, err := s.chat.CreateBot(r.Context(), u, req.GetName())
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	write(w, r, http.StatusCreated, &litecomv1.BotTokenResponse{Bot: userProto(bot), Token: token})
}

func (s *Server) listBots(w http.ResponseWriter, r *http.Request) {
	u, err := s.auth.Authenticate(r.Context(), bearerToken(r))
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	bots, err := s.chat.ListBots(r.Context(), u)
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	out := &litecomv1.ListBotsResponse{}
	for _, b := range bots {
		out.Bots = append(out.Bots, userProto(b))
	}
	write(w, r, http.StatusOK, out)
}

func (s *Server) botToken(w http.ResponseWriter, r *http.Request) {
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
	if r.Method == http.MethodDelete {
		if err := s.chat.RevokeBotToken(r.Context(), u, id); err != nil {
			s.writeErr(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	bot, token, err := s.chat.ReissueBotToken(r.Context(), u, id)
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	write(w, r, http.StatusOK, &litecomv1.BotTokenResponse{Bot: userProto(bot), Token: token})
}

// respond receives a delayed reply from an extension command's response_url.
func (s *Server) respond(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err != nil {
		http.Error(w, "invalid_payload", http.StatusBadRequest)
		return
	}
	err = s.chat.Respond(r.Context(), r.PathValue("token"), body)
	if e := apierr.As(err); e != nil {
		status := http.StatusBadRequest
		if e.Code == litecomv1.ErrorCode_ERROR_CODE_NOT_FOUND {
			status = http.StatusNotFound
		}
		http.Error(w, e.Message, status)
		return
	}
	if err != nil {
		s.log.Error("response_url failed", "error", err)
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
		return
	}
	io.WriteString(w, "ok")
}
