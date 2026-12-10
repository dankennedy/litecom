package chat

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	litecomv1 "github.com/dankennedy/litecom/gen/litecom/v1"
	"github.com/dankennedy/litecom/internal/apierr"
	"github.com/dankennedy/litecom/internal/store"
)

const (
	responseURLLifetime = 30 * time.Minute
	responseURLUses     = 5
)

// CreateBot makes a bot account and its first token. Bots speak the same protocol as people.
func (s *Service) CreateBot(ctx context.Context, by store.User, name string) (store.User, string, error) {
	if by.Role != store.RoleAdmin {
		return store.User{}, "", apierr.Forbidden
	}
	name, err := checkWebhookName(name)
	if err != nil {
		return store.User{}, "", err
	}
	bot, err := s.createBot(ctx, name)
	if err != nil {
		return store.User{}, "", err
	}
	token, err := s.auth.IssueBotToken(ctx, bot)
	return bot, token, err
}

func (s *Service) botByID(ctx context.Context, by store.User, id int64) (store.User, error) {
	if by.Role != store.RoleAdmin {
		return store.User{}, apierr.Forbidden
	}
	bot, err := s.store.UserByID(ctx, id)
	if err != nil || bot.Role != store.RoleBot {
		return store.User{}, apierr.New(litecomv1.ErrorCode_ERROR_CODE_NOT_FOUND, "no such bot")
	}
	return bot, nil
}

// ReissueBotToken replaces a bot's token, disconnecting anything using the old one.
func (s *Service) ReissueBotToken(ctx context.Context, by store.User, id int64) (store.User, string, error) {
	bot, err := s.botByID(ctx, by, id)
	if err != nil {
		return store.User{}, "", err
	}
	s.hub.closeUser(bot.ID, "token replaced")
	token, err := s.auth.IssueBotToken(ctx, bot)
	return bot, token, err
}

// RevokeBotToken removes a bot's token and disconnects it.
func (s *Service) RevokeBotToken(ctx context.Context, by store.User, id int64) error {
	bot, err := s.botByID(ctx, by, id)
	if err != nil {
		return err
	}
	if err := s.store.DeleteSessionsForUser(ctx, bot.ID); err != nil {
		return err
	}
	s.hub.closeUser(bot.ID, "token revoked")
	return nil
}

func (s *Service) ListBots(ctx context.Context, by store.User) ([]store.User, error) {
	if by.Role != store.RoleAdmin {
		return nil, apierr.Forbidden
	}
	users, err := s.store.ListUsers(ctx)
	if err != nil {
		return nil, err
	}
	var bots []store.User
	for _, u := range users {
		if u.Role == store.RoleBot {
			bots = append(bots, u)
		}
	}
	return bots, nil
}

// responseGrant lets an extension command answer later through its response_url, as Slack's
// does: up to five replies within 30 minutes, in the channel (as the user who ran the command)
// or to that user alone. Grants live in memory, so a restart ends them.
type responseGrant struct {
	user      store.User
	channelID int64
	rootSeq   int64
	uses      int
	expires   time.Time
}

type responseGrants struct {
	mu     sync.Mutex
	grants map[string]*responseGrant
}

func (s *Service) newResponseURL(u store.User, channelID, rootSeq int64) string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	token := base64.RawURLEncoding.EncodeToString(b)
	now := time.Now()
	s.responses.mu.Lock()
	defer s.responses.mu.Unlock()
	if s.responses.grants == nil {
		s.responses.grants = map[string]*responseGrant{}
	}
	for k, g := range s.responses.grants {
		if now.After(g.expires) {
			delete(s.responses.grants, k)
		}
	}
	s.responses.grants[token] = &responseGrant{user: u, channelID: channelID, rootSeq: rootSeq, uses: responseURLUses, expires: now.Add(responseURLLifetime)}
	return strings.TrimRight(s.cfg.PublicURL, "/") + "/hooks/response/" + token
}

// Respond handles a POST to a response_url.
func (s *Service) Respond(ctx context.Context, token string, body []byte) error {
	s.responses.mu.Lock()
	g := s.responses.grants[token]
	var use int
	if g != nil && time.Now().Before(g.expires) && g.uses > 0 {
		g.uses--
		use = responseURLUses - g.uses
	} else {
		g = nil
	}
	s.responses.mu.Unlock()
	if g == nil {
		return apierr.New(litecomv1.ErrorCode_ERROR_CODE_NOT_FOUND, "this response URL is unknown, used up or expired")
	}
	var out extensionResponse
	if err := json.Unmarshal(body, &out); err != nil || (strings.TrimSpace(out.Text) == "" && len(out.Attachments) == 0) {
		return apierr.Invalid("expected JSON with text or attachments")
	}
	var atts []*litecomv1.Attachment
	for _, a := range out.Attachments {
		atts = append(atts, &litecomv1.Attachment{Title: a.Title, TitleUrl: a.TitleLink, Text: a.Text, ImageUrl: a.ImageURL, Color: a.Color})
	}
	if out.ResponseType == "in_channel" {
		return s.sendAs(ctx, nil, 0, g.user, &litecomv1.Send{
			ChannelId: g.channelID, ThreadRootSeq: g.rootSeq, ClientMsgId: fmt.Sprintf("resp-%.20s-%d", token, use),
			Body: &litecomv1.Send_MessagePosted{MessagePosted: &litecomv1.MessagePosted{Text: out.Text, Attachments: atts}},
		}, true)
	}
	s.hub.sendToUser(g.user.ID, &litecomv1.ServerFrame{Kind: &litecomv1.ServerFrame_Ephemeral{Ephemeral: &litecomv1.Ephemeral{
		ChannelId: g.channelID, ThreadRootSeq: g.rootSeq, Text: out.Text, Attachments: atts,
	}}}, nil)
	return nil
}
