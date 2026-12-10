// Package chat is the realtime core: the sequencer that orders every event-producing change, the
// hub that fans events out, and the WebSocket gateway (plan 002).
package chat

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"golang.org/x/time/rate"
	"google.golang.org/protobuf/proto"

	litecomv1 "github.com/dankennedy/litecom/gen/litecom/v1"
	"github.com/dankennedy/litecom/internal/apierr"
	"github.com/dankennedy/litecom/internal/auth"
	"github.com/dankennedy/litecom/internal/blob"
	"github.com/dankennedy/litecom/internal/store"
)

const (
	MaxTextBytes      = 16 << 10 // Q-27
	maxTopicRunes     = 250
	maxDirectMembers  = 8
	defaultFetchLimit = 100
	maxFetchLimit     = 500
	maxThreadEvents   = 2000
	maxReactionEmoji  = 50
)

var channelNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,39}$`)

// Event kinds stored with each event are the protocol's Event body field numbers.
const (
	kindPosted          store.EventKind = 10
	kindEdited          store.EventKind = 11
	kindDeleted         store.EventKind = 12
	kindReactionAdded   store.EventKind = 13
	kindReactionRemoved store.EventKind = 14
	kindMemberJoined    store.EventKind = 15
	kindMemberLeft      store.EventKind = 16
	kindChannelUpdated  store.EventKind = 17
)

type Config struct {
	Version string
	Log     *slog.Logger
	// PresenceGrace is how long a user stays online after their last connection closes.
	PresenceGrace time.Duration
	// ReplayLimit is the most events a resume replays; further behind, the client resets.
	ReplayLimit int64
	// SendRate and SendBurst pace sends per connection (default 10 a second, bursts of 20); sends
	// beyond the rate wait.
	SendRate  float64
	SendBurst int
	// PublicURL is the base URL people and integrations use to reach the server (incoming webhook
	// URLs are built from it).
	PublicURL string
	// OutboxPoll, OutboxBaseDelay, OutboxMaxDelay and OutboxGiveUp control outgoing webhook
	// delivery: how often to look for due deliveries, the first retry delay (doubling each
	// attempt up to the maximum), and when to give up (default 1 s, 5 s, 1 h, 24 h; Q-32).
	OutboxPoll, OutboxBaseDelay, OutboxMaxDelay, OutboxGiveUp time.Duration
	// StatusSweep is how often expired custom statuses are cleared (default 1 minute).
	StatusSweep time.Duration
	// DefaultChannel names the public channel everyone is added to and cannot leave; empty for
	// none. It is created with the first admin, or adopted if a channel of that name exists.
	DefaultChannel string
	// DefaultRetentionDays applies to channels without their own setting; 0 keeps everything
	// (Q-61). RetentionSweep is how often expiry runs (default 1 hour).
	DefaultRetentionDays int
	RetentionSweep       time.Duration
	// Blobs holds uploaded files; with FileSweep (default 1 hour) it lets the service remove
	// deleted and abandoned uploads. Nil disables the sweep.
	Blobs     blob.Store
	FileSweep time.Duration
	// GiphyAPIKey enables /giphy; GiphyBaseURL defaults to https://api.giphy.com.
	GiphyAPIKey  string
	GiphyBaseURL string
	// HTTPClient makes calls to Giphy and extension commands; defaults to http.DefaultClient.
	HTTPClient *http.Client
	// CallsDisabled turns calls off. CallRingTimeout is how long a call rings (default 30 s),
	// CallGrace how long a participant whose connection dropped stays in a call (default 30 s),
	// and MaxCallParticipants the most people in one call (default 25, Q-71).
	CallsDisabled       bool
	CallRingTimeout     time.Duration
	CallGrace           time.Duration
	MaxCallParticipants int
	// Media relays calls' audio and video; nil leaves calls without media.
	Media MediaServer
	// AfterAppend, when set, runs in the sequencer after an event is committed and before it is
	// acked or published. Tests use it to inject failures at that point.
	AfterAppend func(store.Event)
}

type Service struct {
	store      store.Store
	auth       *auth.Service
	hub        *hub
	log        *slog.Logger
	cfg        Config
	httpClient *http.Client

	cmdMu      sync.RWMutex
	extensions map[string]store.Command

	responses responseGrants
	calls     callRegistry
	// defaultChannel is the id of the channel everyone belongs to (0 when there is none yet).
	defaultChannel atomic.Int64

	hookMu         sync.RWMutex
	outgoing       []store.Webhook
	incomingLimits map[int64]*rate.Limiter
	outboxWake     chan struct{}
	dispatcherDone chan struct{}

	work      chan func()
	stop      chan struct{}
	closeOnce sync.Once
	stopped   chan struct{}
}

func New(ctx context.Context, s store.Store, a *auth.Service, cfg Config) (*Service, error) {
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.PresenceGrace == 0 {
		cfg.PresenceGrace = 30 * time.Second
	}
	if cfg.ReplayLimit == 0 {
		cfg.ReplayLimit = 10_000
	}
	if cfg.SendRate == 0 {
		cfg.SendRate, cfg.SendBurst = 10, 20
	}
	if cfg.GiphyBaseURL == "" {
		cfg.GiphyBaseURL = "https://api.giphy.com"
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = http.DefaultClient
	}
	cfg.OutboxPoll = cmp.Or(cfg.OutboxPoll, time.Second)
	cfg.OutboxBaseDelay = cmp.Or(cfg.OutboxBaseDelay, 5*time.Second)
	cfg.OutboxMaxDelay = cmp.Or(cfg.OutboxMaxDelay, time.Hour)
	cfg.OutboxGiveUp = cmp.Or(cfg.OutboxGiveUp, 24*time.Hour)
	cfg.StatusSweep = cmp.Or(cfg.StatusSweep, time.Minute)
	cfg.FileSweep = cmp.Or(cfg.FileSweep, time.Hour)
	cfg.RetentionSweep = cmp.Or(cfg.RetentionSweep, time.Hour)
	cfg.CallRingTimeout = cmp.Or(cfg.CallRingTimeout, 30*time.Second)
	cfg.CallGrace = cmp.Or(cfg.CallGrace, 30*time.Second)
	cfg.MaxCallParticipants = cmp.Or(cfg.MaxCallParticipants, 25)
	svc := &Service{
		store: s, auth: a, hub: newHub(cfg.PresenceGrace), log: cfg.Log, cfg: cfg,
		work: make(chan func()), stop: make(chan struct{}), stopped: make(chan struct{}),
		httpClient: cfg.HTTPClient, calls: newCallRegistry(),
		incomingLimits: map[int64]*rate.Limiter{}, outboxWake: make(chan struct{}, 1), dispatcherDone: make(chan struct{}),
	}
	if err := svc.hub.load(ctx, s); err != nil {
		return nil, err
	}
	if err := svc.loadCommands(ctx); err != nil {
		return nil, err
	}
	if err := svc.loadWebhooks(ctx); err != nil {
		return nil, err
	}
	if err := svc.backfillSearch(ctx); err != nil {
		return nil, fmt.Errorf("chat: search backfill: %w", err)
	}
	go svc.sequence()
	go svc.dispatch()
	go svc.expireStatuses()
	go svc.sweepFiles()
	go svc.enforceRetention()
	if err := svc.endInterruptedCalls(ctx); err != nil {
		svc.Close()
		return nil, fmt.Errorf("chat: ending interrupted calls: %w", err)
	}
	if err := svc.EnsureDefaultChannel(ctx); err != nil {
		svc.Close()
		return nil, fmt.Errorf("chat: default channel: %w", err)
	}
	return svc, nil
}

// sequence runs every event-producing change one at a time. The store serialises writes anyway;
// running append, ack and publish here as one step also makes publish order equal pos order, so
// clients never see seq n+1 before seq n (plan 002 §3).
func (s *Service) sequence() {
	defer close(s.stopped)
	for {
		select {
		case fn := <-s.work:
			fn()
		case <-s.stop:
			return
		}
	}
}

func (s *Service) inSequence(ctx context.Context, fn func() error) error {
	done := make(chan error, 1)
	select {
	case s.work <- func() { done <- fn() }:
	case <-ctx.Done():
		return ctx.Err()
	case <-s.stopped:
		return apierr.New(litecomv1.ErrorCode_ERROR_CODE_UNAVAILABLE, "server shutting down; retry")
	}
	return <-done
}

// Close ends active calls, disconnects every client and stops the sequencer.
func (s *Service) Close() {
	s.closeOnce.Do(func() {
		s.endAllCalls(context.Background())
		s.hub.closeAll("server shutting down")
		close(s.stop)
		<-s.stopped
		<-s.dispatcherDone
	})
}

// CloseSession disconnects the connections of a session that has signed out.
func (s *Service) CloseSession(token string) { s.hub.closeSession(auth.HashToken(token)) }

// append stores an event and returns it in protocol form. The caller is in the sequencer.
func (s *Service) append(ctx context.Context, n store.NewEvent, body *litecomv1.Event) (*litecomv1.Event, bool, error) {
	payload, err := proto.Marshal(body)
	if err != nil {
		return nil, false, err
	}
	n.Payload = payload
	ev, dup, err := s.store.AppendEvent(ctx, n)
	if err != nil {
		return nil, false, err
	}
	if !dup && s.cfg.AfterAppend != nil {
		s.cfg.AfterAppend(ev)
	}
	return eventProto(ev, body), dup, nil
}

func eventProto(ev store.Event, body *litecomv1.Event) *litecomv1.Event {
	out := proto.CloneOf(body)
	out.ChannelId, out.Seq, out.Pos = ev.ChannelID, ev.Seq, ev.Pos
	out.AuthorId, out.CreatedUnixMs = ev.AuthorID, ev.CreatedAt.UnixMilli()
	out.ClientMsgId, out.ThreadRootSeq = ev.ClientMsgID, ev.ThreadRootSeq
	return out
}

// decodeEvent turns a stored event back into its protocol form.
func decodeEvent(ev store.Event) (*litecomv1.Event, error) {
	var body litecomv1.Event
	if err := proto.Unmarshal(ev.Payload, &body); err != nil {
		return nil, err
	}
	return eventProto(ev, &body), nil
}

func (s *Service) requireMember(channelID, userID int64) error {
	if !s.hub.isMember(channelID, userID) {
		return apierr.New(litecomv1.ErrorCode_ERROR_CODE_NOT_FOUND, "no such channel, or you are not a member")
	}
	return nil
}

func storeErr(err error) error {
	switch {
	case errors.Is(err, store.ErrConflict):
		return apierr.New(litecomv1.ErrorCode_ERROR_CODE_CONFLICT, "client_msg_id was already used in another channel")
	case errors.Is(err, store.ErrExists):
		return apierr.New(litecomv1.ErrorCode_ERROR_CODE_CONFLICT, "that name is taken")
	case errors.Is(err, store.ErrNotFound):
		return apierr.New(litecomv1.ErrorCode_ERROR_CODE_NOT_FOUND, "not found")
	}
	return err
}

const maxAttachments = 10

func checkAttachments(atts []*litecomv1.Attachment) error {
	if len(atts) > maxAttachments {
		return apierr.Invalid("at most %d attachments", maxAttachments)
	}
	for _, a := range atts {
		for _, u := range []string{a.GetTitleUrl(), a.GetImageUrl()} {
			if u != "" && !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://") {
				return apierr.Invalid("attachment links must be http or https")
			}
		}
		if len(a.GetTitle())+len(a.GetText())+len(a.GetTitleUrl())+len(a.GetImageUrl()) > MaxTextBytes {
			return apierr.Invalid("attachment is over %d bytes", MaxTextBytes)
		}
	}
	return nil
}

func checkText(text string) error {
	if strings.TrimSpace(text) == "" {
		return apierr.Invalid("message text is empty")
	}
	if len(text) > MaxTextBytes {
		return apierr.Invalid("message text is over %d bytes", MaxTextBytes)
	}
	if !utf8.ValidString(text) {
		return apierr.Invalid("message text is not valid UTF-8")
	}
	return nil
}

// send handles Send: validate, append, ack the sender, then publish (plan 001: persist, ack,
// fan out).
func (s *Service) send(ctx context.Context, c *conn, requestID uint64, u store.User, req *litecomv1.Send) error {
	return s.sendAs(ctx, c, requestID, u, req, false)
}

// sendAs is send for both clients and the server's own features. trusted allows the fields only
// the server may set (attachments, action, sender name) and attachment-only messages.
func (s *Service) sendAs(ctx context.Context, c *conn, requestID uint64, u store.User, req *litecomv1.Send, trusted bool) error {
	if req.GetClientMsgId() == "" || len(req.GetClientMsgId()) > 64 {
		return apierr.Invalid("client_msg_id is required, up to 64 characters")
	}
	n := store.NewEvent{ChannelID: req.GetChannelId(), AuthorID: u.ID, ClientMsgID: req.GetClientMsgId()}
	body := &litecomv1.Event{}
	return s.inSequence(ctx, func() error {
		// A retry of a stored send gets its original ack before any validation: an edit or delete
		// that already happened would otherwise fail its own check (the target is now deleted),
		// and the client would never learn it succeeded.
		if prior, err := s.store.EventByClientMsgID(ctx, u.ID, n.ClientMsgID); err == nil {
			if prior.ChannelID != n.ChannelID {
				return storeErr(store.ErrConflict)
			}
			c.reply(requestID, &litecomv1.ServerFrame{Kind: &litecomv1.ServerFrame_SendAck{SendAck: &litecomv1.SendAck{
				ClientMsgId: n.ClientMsgID, ChannelId: prior.ChannelID, Seq: prior.Seq, Pos: prior.Pos, Duplicate: true,
			}}})
			return nil
		} else if !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if err := s.requireMember(n.ChannelID, u.ID); err != nil {
			return err
		}
		if err := s.prepare(ctx, u, req, &n, body, trusted); err != nil {
			return err
		}
		ev, dup, err := s.append(ctx, n, body)
		switch {
		case n.Kind == kindReactionAdded && errors.Is(err, store.ErrExists):
			return apierr.Invalid("you already reacted with that")
		case n.Kind == kindReactionRemoved && errors.Is(err, store.ErrNotFound):
			return apierr.Invalid("you have not reacted with that")
		case n.Kind == kindPinned && errors.Is(err, store.ErrExists):
			return errAlreadyPinned
		case n.Kind == kindUnpinned && errors.Is(err, store.ErrNotFound):
			return errNotPinned
		case err != nil:
			return storeErr(err)
		}
		c.reply(requestID, &litecomv1.ServerFrame{Kind: &litecomv1.ServerFrame_SendAck{SendAck: &litecomv1.SendAck{
			ClientMsgId: req.GetClientMsgId(), ChannelId: ev.GetChannelId(), Seq: ev.GetSeq(), Pos: ev.GetPos(), Duplicate: dup,
		}}})
		if !dup {
			s.hub.publish(ev)
			if len(n.Outbox) > 0 {
				s.wakeDispatcher()
			}
		}
		return nil
	})
}

// prepare validates a send and fills in the event to append (sequencer only).
func (s *Service) prepare(ctx context.Context, u store.User, req *litecomv1.Send, n *store.NewEvent, body *litecomv1.Event, trusted bool) error {
	switch b := req.GetBody().(type) {
	case *litecomv1.Send_MessagePosted:
		mp := proto.CloneOf(b.MessagePosted)
		if !trusted && (len(mp.GetAttachments()) > 0 || mp.GetSenderName() != "" || mp.GetAction() || mp.GetExpired()) {
			return apierr.Invalid("attachments, actions and sender names are set by the server")
		}
		if err := checkAttachments(mp.GetAttachments()); err != nil {
			return err
		}
		files, err := s.uploadsFor(ctx, u, mp.GetFiles())
		if err != nil {
			return err
		}
		mp.Files = files
		if (len(mp.GetAttachments()) == 0 && len(files) == 0) || mp.GetText() != "" {
			if err := checkText(mp.GetText()); err != nil {
				return err
			}
		}
		if mp.GetAlsoInChannel() && req.GetThreadRootSeq() == 0 {
			return apierr.Invalid("also_in_channel is for thread replies")
		}
		var rootAuthor int64
		if root := req.GetThreadRootSeq(); root != 0 {
			target, err := s.liveTarget(ctx, n.ChannelID, root)
			if err != nil {
				return err
			}
			if target.ThreadRootSeq != 0 {
				return apierr.Invalid("replies cannot have replies; reply to the thread's root")
			}
			n.ThreadRootSeq, rootAuthor = root, target.AuthorID
		}
		mentions, rows, err := s.mentions(ctx, n.ChannelID, u.ID, mp.GetText())
		if err != nil {
			return err
		}
		mp.Mentions = mentions
		n.Kind, n.Change = kindPosted, &store.ChannelChange{Mentions: rows, Index: &store.SearchEntry{Text: searchText(mp)}}
		for _, f := range files {
			n.Change.AttachFiles = append(n.Change.AttachFiles, f.GetId())
		}
		// A reply makes its author, the thread's starter and anyone it mentions follow the thread.
		if n.ThreadRootSeq != 0 {
			users := append([]int64{u.ID, rootAuthor}, mentions.GetUserIds()...)
			n.Change.Follow = &store.ThreadFollowChange{RootSeq: n.ThreadRootSeq, Users: users, Reader: u.ID}
		}
		if n.Outbox, err = s.outgoingFor(ctx, n.ChannelID, u, mp.GetText()); err != nil {
			return err
		}
		body.Body = &litecomv1.Event_MessagePosted{MessagePosted: mp}
	case *litecomv1.Send_MessageEdited:
		me := proto.CloneOf(b.MessageEdited)
		if err := checkText(me.GetText()); err != nil {
			return err
		}
		target, err := s.ownTarget(ctx, n.ChannelID, me.GetTargetSeq(), u, false)
		if err != nil {
			return err
		}
		// Mentions added by an edit are shown but do not raise unread mention counts.
		if me.Mentions, _, err = s.mentions(ctx, n.ChannelID, u.ID, me.GetText()); err != nil {
			return err
		}
		n.Kind, n.TargetSeq, n.ThreadRootSeq = kindEdited, target.Seq, target.ThreadRootSeq
		n.Change = &store.ChannelChange{Index: &store.SearchEntry{Seq: target.Seq, Text: me.GetText()}}
		body.Body = &litecomv1.Event_MessageEdited{MessageEdited: me}
	case *litecomv1.Send_MessageDeleted:
		target, err := s.ownTarget(ctx, n.ChannelID, b.MessageDeleted.GetTargetSeq(), u, true)
		if err != nil {
			return err
		}
		n.Kind, n.TargetSeq, n.ThreadRootSeq = kindDeleted, target.Seq, target.ThreadRootSeq
		n.Change = &store.ChannelChange{DeleteFilesOf: target.Seq, Unindex: target.Seq, ClearPin: target.Seq}
		body.Body = &litecomv1.Event_MessageDeleted{MessageDeleted: b.MessageDeleted}
	case *litecomv1.Send_ReactionAdded:
		r := b.ReactionAdded
		if !validEmoji(r.GetEmoji()) {
			return apierr.Invalid("not an emoji or :shortcode:")
		}
		target, err := s.liveTarget(ctx, n.ChannelID, r.GetTargetSeq())
		if err != nil {
			return err
		}
		existing, err := s.store.Reactions(ctx, n.ChannelID, target.Seq)
		if err != nil {
			return err
		}
		emoji := map[string]bool{}
		for _, e := range existing {
			emoji[e.Emoji] = true
		}
		if !emoji[r.GetEmoji()] && len(emoji) >= maxReactionEmoji {
			return apierr.Invalid("a message can have at most %d different reactions", maxReactionEmoji)
		}
		n.Kind, n.TargetSeq, n.ThreadRootSeq = kindReactionAdded, target.Seq, target.ThreadRootSeq
		n.Change = &store.ChannelChange{AddReaction: &store.Reaction{TargetSeq: target.Seq, UserID: u.ID, Emoji: r.GetEmoji()}}
		body.Body = &litecomv1.Event_ReactionAdded{ReactionAdded: r}
	case *litecomv1.Send_ReactionRemoved:
		r := b.ReactionRemoved
		target, err := s.liveTarget(ctx, n.ChannelID, r.GetTargetSeq())
		if err != nil {
			return err
		}
		n.Kind, n.TargetSeq, n.ThreadRootSeq = kindReactionRemoved, target.Seq, target.ThreadRootSeq
		n.Change = &store.ChannelChange{RemoveReaction: &store.Reaction{TargetSeq: target.Seq, UserID: u.ID, Emoji: r.GetEmoji()}}
		body.Body = &litecomv1.Event_ReactionRemoved{ReactionRemoved: r}
	case *litecomv1.Send_MessagePinned:
		return s.pinChange(ctx, n, body, b.MessagePinned.GetTargetSeq(), true)
	case *litecomv1.Send_MessageUnpinned:
		return s.pinChange(ctx, n, body, b.MessageUnpinned.GetTargetSeq(), false)
	default:
		return apierr.Invalid("send has no body")
	}
	return nil
}

const maxFilesPerMessage = 10

// uploadsFor checks the files a message wants to attach and returns their details from the
// store, ignoring anything else the client sent about them. The store re-checks ownership and
// that each is unattached when the message is appended.
func (s *Service) uploadsFor(ctx context.Context, u store.User, refs []*litecomv1.FileRef) ([]*litecomv1.FileRef, error) {
	if len(refs) > maxFilesPerMessage {
		return nil, apierr.Invalid("at most %d files per message", maxFilesPerMessage)
	}
	var out []*litecomv1.FileRef
	seen := map[string]bool{}
	for _, r := range refs {
		if seen[r.GetId()] {
			continue
		}
		seen[r.GetId()] = true
		f, err := s.store.FileByID(ctx, r.GetId())
		if err != nil || f.UploaderID != u.ID || f.ChannelID != 0 || f.Deleted {
			return nil, apierr.New(litecomv1.ErrorCode_ERROR_CODE_NOT_FOUND, "no such upload, or it is already attached")
		}
		out = append(out, FileProto(f))
	}
	return out, nil
}

// FileProto is a file's public description.
func FileProto(f store.File) *litecomv1.FileRef {
	return &litecomv1.FileRef{Id: f.ID, Name: f.Name, Size: f.Size, MimeType: f.MimeType, Width: int32(f.Width), Height: int32(f.Height), HasPreview: f.HasPreview}
}

// IsMember reports whether the user belongs to the channel, for access to its files.
func (s *Service) IsMember(channelID, userID int64) bool { return s.hub.isMember(channelID, userID) }

// sweepFiles removes the blobs and records of deleted files and of uploads never attached within
// a day.
func (s *Service) sweepFiles() {
	if s.cfg.Blobs == nil {
		return
	}
	t := time.NewTicker(s.cfg.FileSweep)
	defer t.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-t.C:
			s.sweepFilesOnce(context.Background())
		}
	}
}

// sweepFilesOnce works through the whole backlog in batches, stopping early if a batch fails so
// a persistent error cannot spin on the same files.
func (s *Service) sweepFilesOnce(ctx context.Context) {
	const batch = 100
	for {
		files, err := s.store.FilesToSweep(ctx, time.Now().Add(-24*time.Hour), batch)
		if err != nil {
			s.log.Warn("file sweep failed", "error", err)
			return
		}
		for _, f := range files {
			if err := s.cfg.Blobs.DeletePrefix(ctx, blob.FilePrefix(f.ID)); err != nil {
				s.log.Warn("could not delete file", "file", f.ID, "error", err)
				return
			}
			if err := s.store.DeleteFileRecord(ctx, f.ID); err != nil {
				s.log.Warn("could not delete file record", "file", f.ID, "error", err)
				return
			}
		}
		if len(files) < batch {
			return
		}
	}
}

// liveTarget returns a message that exists and is not deleted.
func (s *Service) liveTarget(ctx context.Context, channelID, seq int64) (store.Event, error) {
	target, err := s.store.EventBySeq(ctx, channelID, seq)
	if errors.Is(err, store.ErrNotFound) || (err == nil && target.Kind != kindPosted) {
		return store.Event{}, apierr.New(litecomv1.ErrorCode_ERROR_CODE_NOT_FOUND, "no such message")
	}
	if err != nil {
		return store.Event{}, err
	}
	later, err := s.store.EventsTargeting(ctx, channelID, seq)
	if err != nil {
		return store.Event{}, err
	}
	if slices.ContainsFunc(later, func(e store.Event) bool { return e.Kind == kindDeleted }) {
		return store.Event{}, apierr.New(litecomv1.ErrorCode_ERROR_CODE_NOT_FOUND, "that message was deleted")
	}
	if isExpired(target) {
		return store.Event{}, apierr.New(litecomv1.ErrorCode_ERROR_CODE_NOT_FOUND, "that message has expired")
	}
	return target, nil
}

// ownTarget is liveTarget restricted to the author's own messages; admins may also delete others'.
func (s *Service) ownTarget(ctx context.Context, channelID, seq int64, u store.User, deleting bool) (store.Event, error) {
	target, err := s.liveTarget(ctx, channelID, seq)
	if err != nil {
		return store.Event{}, err
	}
	if target.AuthorID != u.ID && !(deleting && u.Role == store.RoleAdmin) {
		return store.Event{}, apierr.Forbidden
	}
	return target, nil
}

func (s *Service) membership(ctx context.Context, channelID, userID int64) (*litecomv1.Membership, error) {
	c, err := s.store.ChannelByID(ctx, channelID)
	if err != nil {
		return nil, err
	}
	m, err := s.store.MemberOf(ctx, channelID, userID)
	if err != nil {
		return nil, err
	}
	return s.membershipProto(c, m), nil
}

func (s *Service) membershipProto(c store.Channel, m store.Member) *litecomv1.Membership {
	ids := s.hub.memberIDs(c.ID)
	slices.Sort(ids)
	return &litecomv1.Membership{
		Channel: s.channelProto(c), ReadSeq: m.ReadSeq, MemberIds: ids,
		MentionCount: m.MentionCount, NotifyLevel: litecomv1.NotifyLevel(m.NotifyLevel),
	}
}

func (s *Service) channelProto(c store.Channel) *litecomv1.Channel {
	return &litecomv1.Channel{Id: c.ID, Kind: litecomv1.ChannelKind(c.Kind), Name: c.Name, Topic: c.Topic, LastSeq: c.LastSeq,
		RetentionDays: int32(c.RetentionDays), IsDefault: c.ID != 0 && c.ID == s.defaultChannel.Load()}
}

func membershipFrame(m *litecomv1.Membership) *litecomv1.ServerFrame {
	return &litecomv1.ServerFrame{Kind: &litecomv1.ServerFrame_Membership{Membership: m}}
}

// join adds a user to a channel with a MemberJoined event: the user's connections get the
// Membership first (the requester's as the reply), then everyone gets the event.
func (s *Service) join(ctx context.Context, c *conn, requestID uint64, actor, userID, channelID int64) error {
	body := &litecomv1.Event{Body: &litecomv1.Event_MemberJoined{MemberJoined: &litecomv1.MemberJoined{UserId: userID}}}
	ev, _, err := s.append(ctx, store.NewEvent{ChannelID: channelID, AuthorID: actor, Kind: kindMemberJoined, Change: &store.ChannelChange{AddMember: userID}}, body)
	if err != nil {
		return storeErr(err)
	}
	s.hub.addMember(channelID, userID)
	m, err := s.membership(ctx, channelID, userID)
	if err != nil {
		return err
	}
	var skip *conn
	if c != nil && c.userID == userID {
		c.reply(requestID, membershipFrame(m))
		skip = c
	}
	s.hub.sendToUser(userID, membershipFrame(m), skip)
	s.hub.publish(ev)
	return nil
}

func (s *Service) createChannel(ctx context.Context, c *conn, requestID uint64, u store.User, req *litecomv1.CreateChannel) error {
	kind := store.ChannelKind(req.GetKind())
	if kind != store.ChannelPublic && kind != store.ChannelPrivate {
		return apierr.Invalid("kind must be public or private")
	}
	if !channelNamePattern.MatchString(req.GetName()) {
		return apierr.Invalid("channel names are 1 to 40 characters: lower case letters, digits, '-' or '_'")
	}
	if utf8.RuneCountInString(req.GetTopic()) > maxTopicRunes {
		return apierr.Invalid("topics are at most %d characters", maxTopicRunes)
	}
	return s.inSequence(ctx, func() error {
		ch, err := s.store.CreateChannel(ctx, store.NewChannel{Kind: kind, Name: req.GetName(), Topic: req.GetTopic(), CreatedBy: u.ID})
		if err != nil {
			return storeErr(err)
		}
		return s.join(ctx, c, requestID, u.ID, u.ID, ch.ID)
	})
}

func (s *Service) joinChannel(ctx context.Context, c *conn, requestID uint64, u store.User, channelID int64) error {
	return s.inSequence(ctx, func() error {
		ch, err := s.store.ChannelByID(ctx, channelID)
		if err != nil || ch.Kind != store.ChannelPublic {
			return apierr.New(litecomv1.ErrorCode_ERROR_CODE_NOT_FOUND, "no such public channel")
		}
		if s.hub.isMember(channelID, u.ID) {
			m, err := s.membership(ctx, channelID, u.ID)
			if err != nil {
				return err
			}
			c.reply(requestID, membershipFrame(m))
			return nil
		}
		return s.join(ctx, c, requestID, u.ID, u.ID, channelID)
	})
}

func (s *Service) addMembers(ctx context.Context, c *conn, requestID uint64, u store.User, req *litecomv1.AddMembers) error {
	return s.inSequence(ctx, func() error {
		if err := s.requireMember(req.GetChannelId(), u.ID); err != nil {
			return err
		}
		ch, err := s.store.ChannelByID(ctx, req.GetChannelId())
		if err != nil {
			return storeErr(err)
		}
		if ch.Kind == store.ChannelDirect {
			return apierr.Invalid("direct channels have fixed members; open a new direct channel instead")
		}
		for _, uid := range req.GetUserIds() {
			if s.hub.isMember(ch.ID, uid) {
				continue
			}
			if _, err := s.store.UserByID(ctx, uid); err != nil {
				return apierr.New(litecomv1.ErrorCode_ERROR_CODE_NOT_FOUND, "no user %d", uid)
			}
			if err := s.join(ctx, nil, 0, u.ID, uid, ch.ID); err != nil {
				return err
			}
		}
		c.reply(requestID, &litecomv1.ServerFrame{Kind: &litecomv1.ServerFrame_Ok{Ok: &litecomv1.Ok{}}})
		return nil
	})
}

// leaveChannel stores MemberLeft while the user is still a member, so their own clients see it,
// then removes them from routing.
func (s *Service) leaveChannel(ctx context.Context, c *conn, requestID uint64, u store.User, channelID int64) error {
	return s.inSequence(ctx, func() error {
		if err := s.requireMember(channelID, u.ID); err != nil {
			return err
		}
		ch, err := s.store.ChannelByID(ctx, channelID)
		if err != nil {
			return storeErr(err)
		}
		if ch.Kind == store.ChannelDirect {
			return apierr.Invalid("direct channels cannot be left")
		}
		if ch.ID == s.defaultChannel.Load() {
			return apierr.Invalid("everyone stays in #%s", ch.Name)
		}
		body := &litecomv1.Event{Body: &litecomv1.Event_MemberLeft{MemberLeft: &litecomv1.MemberLeft{UserId: u.ID}}}
		ev, _, err := s.append(ctx, store.NewEvent{ChannelID: channelID, AuthorID: u.ID, Kind: kindMemberLeft, Change: &store.ChannelChange{RemoveMember: u.ID}}, body)
		if err != nil {
			return storeErr(err)
		}
		s.hub.publish(ev)
		s.hub.removeMember(channelID, u.ID)
		removed := &litecomv1.ServerFrame{Kind: &litecomv1.ServerFrame_MembershipRemoved{MembershipRemoved: &litecomv1.MembershipRemoved{ChannelId: channelID}}}
		c.reply(requestID, proto.CloneOf(removed))
		s.hub.sendToUser(u.ID, removed, c)
		return s.callMemberLeft(ctx, channelID, u.ID)
	})
}

func (s *Service) openDirect(ctx context.Context, c *conn, requestID uint64, u store.User, req *litecomv1.OpenDirect) error {
	ids := append([]int64{u.ID}, req.GetUserIds()...)
	key := store.DirectKey(ids)
	if n := strings.Count(key, ",") + 1; n > maxDirectMembers {
		return apierr.Invalid("direct channels have at most %d people", maxDirectMembers)
	}
	return s.inSequence(ctx, func() error {
		ch, err := s.store.ChannelByDirectKey(ctx, key)
		if errors.Is(err, store.ErrNotFound) {
			members := slices.Compact(slices.Sorted(slices.Values(ids)))
			for _, uid := range members {
				if _, err := s.store.UserByID(ctx, uid); err != nil {
					return apierr.New(litecomv1.ErrorCode_ERROR_CODE_NOT_FOUND, "no user %d", uid)
				}
			}
			ch, err = s.store.CreateChannel(ctx, store.NewChannel{Kind: store.ChannelDirect, DirectKey: key, CreatedBy: u.ID, MemberIDs: members})
			if err != nil {
				return storeErr(err)
			}
			for _, uid := range members {
				s.hub.addMember(ch.ID, uid)
			}
			m, err := s.membership(ctx, ch.ID, u.ID)
			if err != nil {
				return err
			}
			c.reply(requestID, membershipFrame(m))
			for _, uid := range members {
				mm, err := s.membership(ctx, ch.ID, uid)
				if err != nil {
					return err
				}
				s.hub.sendToUser(uid, membershipFrame(mm), c)
			}
			return nil
		}
		if err != nil {
			return err
		}
		m, err := s.membership(ctx, ch.ID, u.ID)
		if err != nil {
			return err
		}
		c.reply(requestID, membershipFrame(m))
		return nil
	})
}

func (s *Service) updateChannel(ctx context.Context, c *conn, requestID uint64, u store.User, req *litecomv1.UpdateChannel) error {
	change := &store.ChannelChange{}
	update := &litecomv1.ChannelUpdated{}
	if req.GetName() != "" {
		if !channelNamePattern.MatchString(req.GetName()) {
			return apierr.Invalid("channel names are 1 to 40 characters: lower case letters, digits, '-' or '_'")
		}
		change.Name, update.Name = req.GetName(), req.GetName()
	}
	if req.GetTopic() != "" {
		if utf8.RuneCountInString(req.GetTopic()) > maxTopicRunes {
			return apierr.Invalid("topics are at most %d characters", maxTopicRunes)
		}
		topic := req.GetTopic()
		change.Topic, update.Topic = &topic, topic
	}
	if change.Name == "" && change.Topic == nil {
		return apierr.Invalid("nothing to change")
	}
	return s.inSequence(ctx, func() error {
		if err := s.requireMember(req.GetChannelId(), u.ID); err != nil {
			return err
		}
		if change.Name != "" {
			ch, err := s.store.ChannelByID(ctx, req.GetChannelId())
			if err != nil {
				return storeErr(err)
			}
			if ch.Kind == store.ChannelDirect {
				return apierr.Invalid("direct channels have no name")
			}
		}
		body := &litecomv1.Event{Body: &litecomv1.Event_ChannelUpdated{ChannelUpdated: update}}
		ev, _, err := s.append(ctx, store.NewEvent{ChannelID: req.GetChannelId(), AuthorID: u.ID, Kind: kindChannelUpdated, Change: change}, body)
		if err != nil {
			return storeErr(err)
		}
		c.reply(requestID, &litecomv1.ServerFrame{Kind: &litecomv1.ServerFrame_Ok{Ok: &litecomv1.Ok{}}})
		s.hub.publish(ev)
		return nil
	})
}

func (s *Service) fetchEvents(ctx context.Context, u store.User, req *litecomv1.FetchEvents) (*litecomv1.ServerFrame, error) {
	if err := s.requireMember(req.GetChannelId(), u.ID); err != nil {
		return nil, err
	}
	limit := int(req.GetLimit())
	if limit <= 0 {
		limit = defaultFetchLimit
	}
	limit = min(limit, maxFetchLimit)
	var evs []store.Event
	var err error
	if req.GetBackwards() {
		before := req.GetBeforeSeq()
		if before <= 0 {
			before = 1<<62 - 1
		}
		evs, err = s.store.EventsBefore(ctx, req.GetChannelId(), before, limit+1)
	} else {
		evs, err = s.store.Events(ctx, req.GetChannelId(), req.GetAfterSeq(), limit+1)
	}
	if err != nil {
		return nil, err
	}
	batch := &litecomv1.EventBatch{More: len(evs) > limit}
	for _, ev := range evs[:min(len(evs), limit)] {
		pe, err := decodeEvent(ev)
		if err != nil {
			return nil, err
		}
		batch.Events = append(batch.Events, pe)
	}
	return &litecomv1.ServerFrame{Kind: &litecomv1.ServerFrame_EventBatch{EventBatch: batch}}, nil
}

func (s *Service) markRead(ctx context.Context, c *conn, requestID uint64, u store.User, req *litecomv1.MarkRead) error {
	if err := s.requireMember(req.GetChannelId(), u.ID); err != nil {
		return err
	}
	seq, err := s.store.SetReadMarker(ctx, req.GetChannelId(), u.ID, req.GetSeq())
	if err != nil {
		return storeErr(err)
	}
	m, err := s.store.MemberOf(ctx, req.GetChannelId(), u.ID)
	if err != nil {
		return storeErr(err)
	}
	marker := &litecomv1.ServerFrame{Kind: &litecomv1.ServerFrame_ReadMarker{ReadMarker: &litecomv1.ReadMarker{
		ChannelId: req.GetChannelId(), Seq: seq, MentionCount: m.MentionCount,
	}}}
	c.reply(requestID, proto.CloneOf(marker))
	s.hub.sendToUser(u.ID, marker, c)
	return nil
}

func (s *Service) fetchThread(ctx context.Context, u store.User, req *litecomv1.FetchThread) (*litecomv1.ServerFrame, error) {
	if err := s.requireMember(req.GetChannelId(), u.ID); err != nil {
		return nil, err
	}
	evs, err := s.store.EventsInThread(ctx, req.GetChannelId(), req.GetRootSeq(), maxThreadEvents+1)
	if err != nil {
		return nil, err
	}
	if len(evs) == 0 || evs[0].Seq != req.GetRootSeq() {
		return nil, apierr.New(litecomv1.ErrorCode_ERROR_CODE_NOT_FOUND, "no such thread")
	}
	batch := &litecomv1.EventBatch{More: len(evs) > maxThreadEvents}
	for _, ev := range evs[:min(len(evs), maxThreadEvents)] {
		pe, err := decodeEvent(ev)
		if err != nil {
			return nil, err
		}
		batch.Events = append(batch.Events, pe)
	}
	return &litecomv1.ServerFrame{Kind: &litecomv1.ServerFrame_EventBatch{EventBatch: batch}}, nil
}

func (s *Service) setNotifyLevel(ctx context.Context, c *conn, requestID uint64, u store.User, req *litecomv1.SetNotifyLevel) error {
	level := store.NotifyLevel(req.GetLevel())
	if level < store.NotifyAll || level > store.NotifyNone {
		return apierr.Invalid("level must be all, mentions or none")
	}
	if err := s.requireMember(req.GetChannelId(), u.ID); err != nil {
		return err
	}
	if err := s.store.SetNotifyLevel(ctx, req.GetChannelId(), u.ID, level); err != nil {
		return storeErr(err)
	}
	m, err := s.membership(ctx, req.GetChannelId(), u.ID)
	if err != nil {
		return err
	}
	c.reply(requestID, membershipFrame(m))
	s.hub.sendToUser(u.ID, membershipFrame(proto.CloneOf(m)), c)
	return nil
}

func (s *Service) listChannels(ctx context.Context) (*litecomv1.ServerFrame, error) {
	chans, err := s.store.PublicChannels(ctx)
	if err != nil {
		return nil, err
	}
	list := &litecomv1.ChannelList{}
	for _, ch := range chans {
		list.Channels = append(list.Channels, s.channelProto(ch))
	}
	return &litecomv1.ServerFrame{Kind: &litecomv1.ServerFrame_ChannelList{ChannelList: list}}, nil
}

func (s *Service) listUsers(ctx context.Context) (*litecomv1.ServerFrame, error) {
	users, err := s.store.ListUsers(ctx)
	if err != nil {
		return nil, err
	}
	list := &litecomv1.UserList{Presence: s.hub.presenceSnapshot()}
	for _, u := range users {
		list.Users = append(list.Users, UserProto(u))
	}
	return &litecomv1.ServerFrame{Kind: &litecomv1.ServerFrame_UserList{UserList: list}}, nil
}

// typing tells the channel's other members that the user is typing. It is not stored or
// sequenced; each connection may report it at most every two seconds per channel.
func (s *Service) typing(c *conn, u store.User, req *litecomv1.SetTyping) error {
	if err := s.requireMember(req.GetChannelId(), u.ID); err != nil {
		return err
	}
	now := time.Now()
	key := [2]int64{req.GetChannelId(), req.GetThreadRootSeq()}
	c.mu.Lock()
	if c.typedAt == nil {
		c.typedAt = map[[2]int64]time.Time{}
	}
	recent := now.Sub(c.typedAt[key]) < 2*time.Second
	if !recent {
		c.typedAt[key] = now
	}
	c.mu.Unlock()
	if recent {
		return nil
	}
	frame := &litecomv1.ServerFrame{Kind: &litecomv1.ServerFrame_TypingChanged{TypingChanged: &litecomv1.TypingChanged{
		ChannelId: req.GetChannelId(), ThreadRootSeq: req.GetThreadRootSeq(), UserId: u.ID,
	}}}
	for _, uid := range s.hub.memberIDs(req.GetChannelId()) {
		if uid != u.ID {
			s.hub.sendToUser(uid, frame, nil)
		}
	}
	return nil
}

// expireStatuses clears custom statuses as they expire and tells everyone.
func (s *Service) expireStatuses() {
	t := time.NewTicker(s.cfg.StatusSweep)
	defer t.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-t.C:
			users, err := s.store.ClearExpiredStatuses(context.Background(), time.Now())
			if err != nil {
				s.log.Debug("status sweep failed", "error", err)
			}
			for _, u := range users {
				s.UserUpdated(u)
			}
		}
	}
}

// UserUpdated tells every connection about a changed profile or avatar.
func (s *Service) UserUpdated(u store.User) {
	s.hub.broadcast(&litecomv1.ServerFrame{Kind: &litecomv1.ServerFrame_UserUpdated{UserUpdated: &litecomv1.UserUpdated{User: UserProto(u)}}})
}

func (s *Service) updateProfile(ctx context.Context, c *conn, requestID uint64, u store.User, req *litecomv1.UpdateProfile) error {
	name := strings.TrimSpace(req.GetDisplayName())
	if utf8.RuneCountInString(name) > 64 {
		return apierr.Invalid("display names are 1 to 64 characters")
	}
	status := store.Status{Emoji: strings.TrimSpace(req.GetStatusEmoji()), Text: strings.TrimSpace(req.GetStatusText())}
	if req.GetSetStatus() {
		if utf8.RuneCountInString(status.Text) > 100 || (status.Emoji != "" && !validEmoji(status.Emoji)) {
			return apierr.Invalid("a status is one emoji and up to 100 characters")
		}
		if req.GetStatusExpiresUnixMs() > 0 {
			status.Expires = time.UnixMilli(req.GetStatusExpiresUnixMs())
		}
	} else if name == "" {
		return apierr.Invalid("nothing to change")
	}
	updated := u
	var err error
	if name != "" {
		if updated, err = s.store.UpdateDisplayName(ctx, u.ID, name); err != nil {
			return storeErr(err)
		}
	}
	if req.GetSetStatus() {
		if updated, err = s.store.SetStatus(ctx, u.ID, status); err != nil {
			return storeErr(err)
		}
	}
	c.reply(requestID, &litecomv1.ServerFrame{Kind: &litecomv1.ServerFrame_Ok{Ok: &litecomv1.Ok{}}})
	s.UserUpdated(updated)
	return nil
}

// UserProto is the public view of a user; it omits email and credentials.
func UserProto(u store.User) *litecomv1.User {
	p := &litecomv1.User{
		Id: u.ID, Username: u.Username, DisplayName: u.DisplayName, Role: litecomv1.UserRole(u.Role), AvatarVersion: u.AvatarVersion,
		StatusEmoji: u.Status.Emoji, StatusText: u.Status.Text,
	}
	if !u.Status.Expires.IsZero() {
		p.StatusExpiresUnixMs = u.Status.Expires.UnixMilli()
	}
	return p
}
