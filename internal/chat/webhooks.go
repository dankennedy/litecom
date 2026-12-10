package chat

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	mrand "math/rand/v2"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/time/rate"

	litecomv1 "github.com/dankennedy/litecom/gen/litecom/v1"
	"github.com/dankennedy/litecom/internal/apierr"
	"github.com/dankennedy/litecom/internal/auth"
	"github.com/dankennedy/litecom/internal/signing"
	"github.com/dankennedy/litecom/internal/store"
)

const (
	deliveryTimeout   = 10 * time.Second
	deliveryWorkers   = 4
	maxTriggerWords   = 10
	incomingRate      = 1 // per second, per hook, as Slack
	incomingBurst     = 10
	HeaderDeliveryID  = "X-Litecom-Delivery"
	maxWebhookNameLen = 64
)

func (s *Service) loadWebhooks(ctx context.Context) error {
	hooks, err := s.store.ListWebhooks(ctx, store.WebhookOutgoing)
	if err != nil {
		return err
	}
	s.hookMu.Lock()
	s.outgoing = hooks
	s.hookMu.Unlock()
	return nil
}

func (s *Service) outgoingHook(id int64) (store.Webhook, bool) {
	s.hookMu.RLock()
	defer s.hookMu.RUnlock()
	for _, h := range s.outgoing {
		if h.ID == id {
			return h, true
		}
	}
	return store.Webhook{}, false
}

// createBot makes the user an integration posts as.
func (s *Service) createBot(ctx context.Context, name string) (store.User, error) {
	suffix := make([]byte, 4)
	_, _ = rand.Read(suffix)
	bot, err := s.store.CreateUser(ctx, store.NewUser{Username: "bot-" + hex.EncodeToString(suffix), DisplayName: name, Role: store.RoleBot})
	if err == nil {
		s.UserUpdated(bot)
	}
	return bot, err
}

func checkWebhookName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > maxWebhookNameLen {
		return "", apierr.Invalid("names are 1 to %d characters", maxWebhookNameLen)
	}
	return name, nil
}

// ensureMember adds a bot to a channel it must post in (sequencer only).
func (s *Service) ensureMember(ctx context.Context, actorID, userID, channelID int64) error {
	if s.hub.isMember(channelID, userID) {
		return nil
	}
	return s.join(ctx, nil, 0, actorID, userID, channelID)
}

// CreateIncomingWebhook returns the webhook and the URL that posts to it.
func (s *Service) CreateIncomingWebhook(ctx context.Context, by store.User, name string, channelID int64) (store.Webhook, string, error) {
	if by.Role != store.RoleAdmin {
		return store.Webhook{}, "", apierr.Forbidden
	}
	name, err := checkWebhookName(name)
	if err != nil {
		return store.Webhook{}, "", err
	}
	ch, err := s.store.ChannelByID(ctx, channelID)
	if err != nil || ch.Kind == store.ChannelDirect {
		return store.Webhook{}, "", apierr.New(litecomv1.ErrorCode_ERROR_CODE_NOT_FOUND, "no such public or private channel")
	}
	bot, err := s.createBot(ctx, name)
	if err != nil {
		return store.Webhook{}, "", err
	}
	token, hash := auth.NewToken()
	hook, err := s.store.CreateWebhook(ctx, store.Webhook{Kind: store.WebhookIncoming, Name: name, ChannelID: ch.ID, TokenHash: hash, BotUserID: bot.ID, CreatedBy: by.ID})
	if err != nil {
		return store.Webhook{}, "", err
	}
	if err := s.inSequence(ctx, func() error { return s.ensureMember(ctx, by.ID, bot.ID, ch.ID) }); err != nil {
		return store.Webhook{}, "", err
	}
	return hook, strings.TrimRight(s.cfg.PublicURL, "/") + "/hooks/" + token, nil
}

func (s *Service) CreateOutgoingWebhook(ctx context.Context, by store.User, name string, channelID int64, triggers []string, rawURL string) (store.Webhook, error) {
	if by.Role != store.RoleAdmin {
		return store.Webhook{}, apierr.Forbidden
	}
	name, err := checkWebhookName(name)
	if err != nil {
		return store.Webhook{}, err
	}
	if u, err := url.Parse(rawURL); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return store.Webhook{}, apierr.Invalid("url must be an absolute http or https URL")
	}
	var words []string
	for _, w := range triggers {
		if w = strings.ToLower(strings.TrimSpace(w)); w != "" && !strings.ContainsAny(w, " \n") && !slices.Contains(words, w) {
			words = append(words, w)
		}
	}
	if len(words) > maxTriggerWords {
		return store.Webhook{}, apierr.Invalid("at most %d trigger words", maxTriggerWords)
	}
	if channelID != 0 {
		ch, err := s.store.ChannelByID(ctx, channelID)
		if err != nil || ch.Kind == store.ChannelDirect {
			return store.Webhook{}, apierr.New(litecomv1.ErrorCode_ERROR_CODE_NOT_FOUND, "no such public or private channel")
		}
	}
	bot, err := s.createBot(ctx, name)
	if err != nil {
		return store.Webhook{}, err
	}
	secret := make([]byte, 32)
	_, _ = rand.Read(secret)
	hook, err := s.store.CreateWebhook(ctx, store.Webhook{
		Kind: store.WebhookOutgoing, Name: name, ChannelID: channelID, URL: rawURL, Secret: hex.EncodeToString(secret),
		TriggerWords: words, BotUserID: bot.ID, CreatedBy: by.ID,
	})
	if err != nil {
		return store.Webhook{}, err
	}
	if channelID != 0 {
		if err := s.inSequence(ctx, func() error { return s.ensureMember(ctx, by.ID, bot.ID, channelID) }); err != nil {
			return store.Webhook{}, err
		}
	}
	return hook, s.loadWebhooks(ctx)
}

func (s *Service) ListWebhooks(ctx context.Context, by store.User, kind store.WebhookKind) ([]store.Webhook, error) {
	if by.Role != store.RoleAdmin {
		return nil, apierr.Forbidden
	}
	return s.store.ListWebhooks(ctx, kind)
}

func (s *Service) DeleteWebhook(ctx context.Context, by store.User, kind store.WebhookKind, id int64) error {
	if by.Role != store.RoleAdmin {
		return apierr.Forbidden
	}
	hooks, err := s.store.ListWebhooks(ctx, kind)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(hooks, func(h store.Webhook) bool { return h.ID == id }) {
		return apierr.New(litecomv1.ErrorCode_ERROR_CODE_NOT_FOUND, "no such webhook")
	}
	if err := s.store.DeleteWebhook(ctx, id); err != nil {
		return storeErr(err)
	}
	return s.loadWebhooks(ctx)
}

// IncomingMessage is a Slack-compatible incoming webhook payload.
type IncomingMessage struct {
	Text        string `json:"text"`
	Username    string `json:"username"`
	Attachments []struct {
		Title     string `json:"title"`
		TitleLink string `json:"title_link"`
		Text      string `json:"text"`
		ImageURL  string `json:"image_url"`
		Color     string `json:"color"`
	} `json:"attachments"`
}

// PostIncoming posts a message for the incoming webhook with the given token. idempotencyKey,
// when set, makes retries by the sender safe.
func (s *Service) PostIncoming(ctx context.Context, token, idempotencyKey string, msg IncomingMessage) error {
	hook, err := s.store.WebhookByTokenHash(ctx, auth.HashToken(token))
	if err != nil || hook.Kind != store.WebhookIncoming {
		return apierr.New(litecomv1.ErrorCode_ERROR_CODE_NOT_FOUND, "no such webhook")
	}
	s.hookMu.Lock()
	lim := s.incomingLimits[hook.ID]
	if lim == nil {
		lim = rate.NewLimiter(incomingRate, incomingBurst)
		s.incomingLimits[hook.ID] = lim
	}
	s.hookMu.Unlock()
	if !lim.Allow() {
		return apierr.RateLimited
	}
	bot, err := s.store.UserByID(ctx, hook.BotUserID)
	if err != nil {
		return err
	}
	mp := &litecomv1.MessagePosted{Text: msg.Text, SenderName: strings.TrimSpace(msg.Username)}
	for _, a := range msg.Attachments {
		mp.Attachments = append(mp.Attachments, &litecomv1.Attachment{Title: a.Title, TitleUrl: a.TitleLink, Text: a.Text, ImageUrl: a.ImageURL, Color: a.Color})
	}
	if mp.GetText() == "" && len(mp.GetAttachments()) == 0 {
		return apierr.Invalid("text or attachments are required")
	}
	msgID := "in-" + idempotencyKey
	if idempotencyKey == "" {
		msgID = NewID()
	} else if len(msgID) > 64 {
		return apierr.Invalid("Idempotency-Key is at most 61 characters")
	}
	return s.sendAs(ctx, nil, 0, bot, &litecomv1.Send{
		ChannelId: hook.ChannelID, ClientMsgId: msgID, Body: &litecomv1.Send_MessagePosted{MessagePosted: mp},
	}, true)
}

// NewID returns a random identifier for server-generated client_msg_ids.
func NewID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// outgoingFor returns the outgoing webhooks a new message from a person should be delivered to.
// Bot messages are never delivered, so two integrations cannot loop through each other.
func (s *Service) outgoingFor(ctx context.Context, channelID int64, author store.User, text string) ([]int64, error) {
	if author.Role == store.RoleBot {
		return nil, nil
	}
	s.hookMu.RLock()
	hooks := s.outgoing
	s.hookMu.RUnlock()
	var ids []int64
	var public *bool
	for _, h := range hooks {
		if h.ChannelID != 0 && h.ChannelID != channelID {
			continue
		}
		if h.ChannelID == 0 {
			if public == nil {
				ch, err := s.store.ChannelByID(ctx, channelID)
				if err != nil {
					return nil, err
				}
				p := ch.Kind == store.ChannelPublic
				public = &p
			}
			if !*public {
				continue
			}
		}
		if len(h.TriggerWords) > 0 && triggerWord(h, text) == "" {
			continue
		}
		ids = append(ids, h.ID)
	}
	return ids, nil
}

// triggerWord is the hook's trigger word the text starts with, or "".
func triggerWord(h store.Webhook, text string) string {
	first, _, _ := strings.Cut(strings.TrimSpace(text), " ")
	first = strings.ToLower(first)
	for _, w := range h.TriggerWords {
		if first == w {
			return w
		}
	}
	return ""
}

func (s *Service) wakeDispatcher() {
	select {
	case s.outboxWake <- struct{}{}:
	default:
	}
}

// dispatch delivers outbox rows. Rows are written with their event, so a crash or restart
// at any point leaves them pending and they are delivered after restart: at least once.
func (s *Service) dispatch() {
	defer close(s.dispatcherDone)
	inflight := map[int64]bool{}
	done := make(chan int64, deliveryWorkers)
	sem := make(chan struct{}, deliveryWorkers)
	tick := time.NewTicker(s.cfg.OutboxPoll)
	defer tick.Stop()
	for {
		due, err := s.store.DueOutbox(context.Background(), time.Now(), 4*deliveryWorkers)
		if err != nil && !errors.Is(err, context.Canceled) {
			s.log.Debug("outbox poll failed", "error", err)
		}
		for _, it := range due {
			if inflight[it.ID] {
				continue
			}
			select {
			case sem <- struct{}{}:
			default:
				continue
			}
			inflight[it.ID] = true
			go func() {
				defer func() { <-sem; done <- it.ID }()
				s.deliver(it)
			}()
		}
		select {
		case <-s.stop:
			for len(inflight) > 0 {
				delete(inflight, <-done)
			}
			return
		case id := <-done:
			delete(inflight, id)
		case <-s.outboxWake:
		case <-tick.C:
		}
	}
}

type deliveryPayload struct {
	DeliveryID    string `json:"delivery_id"`
	WebhookID     int64  `json:"webhook_id"`
	ChannelID     int64  `json:"channel_id"`
	ChannelName   string `json:"channel_name"`
	Seq           int64  `json:"seq"`
	Pos           int64  `json:"pos"`
	ThreadRootSeq int64  `json:"thread_root_seq"`
	UserID        int64  `json:"user_id"`
	UserName      string `json:"user_name"`
	Text          string `json:"text"`
	TriggerWord   string `json:"trigger_word,omitempty"`
	TimestampMs   int64  `json:"timestamp_ms"`
}

func (s *Service) deliver(it store.OutboxItem) {
	ctx, cancel := context.WithTimeout(context.Background(), deliveryTimeout+5*time.Second)
	defer cancel()
	hook, ok := s.outgoingHook(it.WebhookID)
	if !ok {
		_ = s.store.AbandonOutbox(ctx, it.ID, "webhook deleted")
		return
	}
	err := s.attempt(ctx, it, hook)
	if err == nil {
		if err := s.store.CompleteOutbox(ctx, it.ID); err != nil {
			s.log.Warn("could not mark delivery complete; it will be sent again", "delivery", it.ID, "error", err)
		}
		return
	}
	if time.Since(it.CreatedAt) > s.cfg.OutboxGiveUp {
		s.log.Warn("giving up on webhook delivery", "webhook", hook.Name, "delivery", it.ID, "attempts", it.Attempts+1, "error", err)
		_ = s.store.AbandonOutbox(ctx, it.ID, err.Error())
		return
	}
	delay := min(s.cfg.OutboxBaseDelay<<min(it.Attempts, 20), s.cfg.OutboxMaxDelay)
	delay = delay*4/5 + time.Duration(mrand.Int64N(int64(delay)*2/5+1))
	_ = s.store.RetryOutbox(ctx, it.ID, time.Now().Add(delay), err.Error())
}

// attempt makes one delivery and, if the receiver answers with text, posts it as the webhook's
// bot. The reply is posted before the delivery is marked complete and carries an id derived from
// the delivery, so a redelivery after a crash cannot post it twice.
func (s *Service) attempt(ctx context.Context, it store.OutboxItem, hook store.Webhook) error {
	ev, err := s.store.EventBySeq(ctx, it.ChannelID, it.Seq)
	if err != nil {
		return err
	}
	pe, err := decodeEvent(ev)
	if err != nil {
		return err
	}
	author, err := s.store.UserByID(ctx, ev.AuthorID)
	if err != nil {
		return err
	}
	ch, err := s.store.ChannelByID(ctx, ev.ChannelID)
	if err != nil {
		return err
	}
	text := pe.GetMessagePosted().GetText()
	body, _ := json.Marshal(deliveryPayload{
		DeliveryID: strconv.FormatInt(it.ID, 10), WebhookID: hook.ID, ChannelID: ch.ID, ChannelName: ch.Name,
		Seq: ev.Seq, Pos: ev.Pos, ThreadRootSeq: ev.ThreadRootSeq, UserID: author.ID, UserName: author.Username,
		Text: text, TriggerWord: triggerWord(hook, text), TimestampMs: ev.CreatedAt.UnixMilli(),
	})
	rctx, cancel := context.WithTimeout(ctx, deliveryTimeout)
	defer cancel()
	req, _ := http.NewRequestWithContext(rctx, http.MethodPost, hook.URL, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "litecom/"+s.cfg.Version)
	req.Header.Set(HeaderDeliveryID, strconv.FormatInt(it.ID, 10))
	signing.Sign(req, hook.Secret, time.Now(), body)
	res, err := s.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, maxResponseBytes))
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return fmt.Errorf("HTTP %d", res.StatusCode)
	}
	var reply struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &reply) != nil || strings.TrimSpace(reply.Text) == "" {
		return nil
	}
	bot, err := s.store.UserByID(ctx, hook.BotUserID)
	if err != nil {
		return err
	}
	if err := s.inSequence(ctx, func() error { return s.ensureMember(ctx, hook.CreatedBy, bot.ID, ch.ID) }); err != nil {
		return err
	}
	err = s.sendAs(ctx, nil, 0, bot, &litecomv1.Send{
		ChannelId: ch.ID, ClientMsgId: "out-" + strconv.FormatInt(it.ID, 10), ThreadRootSeq: ev.ThreadRootSeq,
		Body: &litecomv1.Send_MessagePosted{MessagePosted: &litecomv1.MessagePosted{Text: reply.Text}},
	}, true)
	// A reply that can never be accepted (its thread was deleted, say) must not be retried for
	// 24 hours; the delivery itself succeeded.
	if e := apierr.As(err); e != nil && e.Code != litecomv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
		s.log.Warn("outgoing webhook reply rejected", "webhook", hook.Name, "error", err)
		return nil
	}
	return err
}
