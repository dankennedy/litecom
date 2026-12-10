// Package chat is the realtime core: the sequencer that orders every event-producing change, the
// hub that fans events out, and the WebSocket gateway (plan 002).
package chat

import (
	"context"
	"errors"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"

	litecomv1 "github.com/dankennedy/litecom/gen/litecom/v1"
	"github.com/dankennedy/litecom/internal/apierr"
	"github.com/dankennedy/litecom/internal/auth"
	"github.com/dankennedy/litecom/internal/store"
)

const (
	MaxTextBytes      = 16 << 10 // Q-27
	maxTopicRunes     = 250
	maxDirectMembers  = 8
	defaultFetchLimit = 100
	maxFetchLimit     = 500
)

var channelNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,39}$`)

// Event kinds stored with each event are the protocol's Event body field numbers.
const (
	kindPosted         store.EventKind = 10
	kindEdited         store.EventKind = 11
	kindDeleted        store.EventKind = 12
	kindMemberJoined   store.EventKind = 15
	kindMemberLeft     store.EventKind = 16
	kindChannelUpdated store.EventKind = 17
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
	// AfterAppend, when set, runs in the sequencer after an event is committed and before it is
	// acked or published. Tests use it to inject failures at that point.
	AfterAppend func(store.Event)
}

type Service struct {
	store   store.Store
	auth    *auth.Service
	hub     *hub
	log     *slog.Logger
	cfg     Config
	work    chan func()
	stop    chan struct{}
	stopped chan struct{}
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
	svc := &Service{
		store: s, auth: a, hub: newHub(cfg.PresenceGrace), log: cfg.Log, cfg: cfg,
		work: make(chan func()), stop: make(chan struct{}), stopped: make(chan struct{}),
	}
	if err := svc.hub.load(ctx, s); err != nil {
		return nil, err
	}
	go svc.sequence()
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

// Close disconnects every client and stops the sequencer.
func (s *Service) Close() {
	s.hub.closeAll("server shutting down")
	close(s.stop)
	<-s.stopped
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
	if req.GetClientMsgId() == "" || len(req.GetClientMsgId()) > 64 {
		return apierr.Invalid("client_msg_id is required, up to 64 characters")
	}
	if req.GetThreadRootSeq() != 0 {
		return apierr.Invalid("threads are not supported yet")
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
		switch b := req.GetBody().(type) {
		case *litecomv1.Send_MessagePosted:
			if err := checkText(b.MessagePosted.GetText()); err != nil {
				return err
			}
			n.Kind, body.Body = kindPosted, &litecomv1.Event_MessagePosted{MessagePosted: b.MessagePosted}
		case *litecomv1.Send_MessageEdited:
			if err := checkText(b.MessageEdited.GetText()); err != nil {
				return err
			}
			if err := s.checkTarget(ctx, n.ChannelID, b.MessageEdited.GetTargetSeq(), u, false); err != nil {
				return err
			}
			n.Kind, n.TargetSeq, body.Body = kindEdited, b.MessageEdited.GetTargetSeq(), &litecomv1.Event_MessageEdited{MessageEdited: b.MessageEdited}
		case *litecomv1.Send_MessageDeleted:
			if err := s.checkTarget(ctx, n.ChannelID, b.MessageDeleted.GetTargetSeq(), u, true); err != nil {
				return err
			}
			n.Kind, n.TargetSeq, body.Body = kindDeleted, b.MessageDeleted.GetTargetSeq(), &litecomv1.Event_MessageDeleted{MessageDeleted: b.MessageDeleted}
		case nil:
			return apierr.Invalid("send has no body")
		default:
			return apierr.Invalid("reactions are not supported yet")
		}
		ev, dup, err := s.append(ctx, n, body)
		if err != nil {
			return storeErr(err)
		}
		c.reply(requestID, &litecomv1.ServerFrame{Kind: &litecomv1.ServerFrame_SendAck{SendAck: &litecomv1.SendAck{
			ClientMsgId: req.GetClientMsgId(), ChannelId: ev.GetChannelId(), Seq: ev.GetSeq(), Pos: ev.GetPos(), Duplicate: dup,
		}}})
		if !dup {
			s.hub.publish(ev)
		}
		return nil
	})
}

// checkTarget allows an edit or delete only of a live message by the same author; admins may also
// delete others' messages.
func (s *Service) checkTarget(ctx context.Context, channelID, seq int64, u store.User, deleting bool) error {
	target, err := s.store.EventBySeq(ctx, channelID, seq)
	if errors.Is(err, store.ErrNotFound) || (err == nil && target.Kind != kindPosted) {
		return apierr.New(litecomv1.ErrorCode_ERROR_CODE_NOT_FOUND, "no such message")
	}
	if err != nil {
		return err
	}
	if target.AuthorID != u.ID && !(deleting && u.Role == store.RoleAdmin) {
		return apierr.Forbidden
	}
	later, err := s.store.EventsTargeting(ctx, channelID, seq)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(later, func(e store.Event) bool { return e.Kind == kindDeleted }) {
		return apierr.New(litecomv1.ErrorCode_ERROR_CODE_NOT_FOUND, "that message was deleted")
	}
	return nil
}

func (s *Service) membership(ctx context.Context, channelID, userID int64) (*litecomv1.Membership, error) {
	c, err := s.store.ChannelByID(ctx, channelID)
	if err != nil {
		return nil, err
	}
	var readSeq int64
	if ms, err := s.store.Members(ctx, channelID); err == nil {
		for _, m := range ms {
			if m.UserID == userID {
				readSeq = m.ReadSeq
			}
		}
	}
	ids := s.hub.memberIDs(channelID)
	slices.Sort(ids)
	return &litecomv1.Membership{Channel: channelProto(c), ReadSeq: readSeq, MemberIds: ids}, nil
}

func channelProto(c store.Channel) *litecomv1.Channel {
	return &litecomv1.Channel{Id: c.ID, Kind: litecomv1.ChannelKind(c.Kind), Name: c.Name, Topic: c.Topic, LastSeq: c.LastSeq}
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
		return nil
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
	marker := &litecomv1.ServerFrame{Kind: &litecomv1.ServerFrame_ReadMarker{ReadMarker: &litecomv1.ReadMarker{ChannelId: req.GetChannelId(), Seq: seq}}}
	c.reply(requestID, proto.CloneOf(marker))
	s.hub.sendToUser(u.ID, marker, c)
	return nil
}

func (s *Service) listChannels(ctx context.Context) (*litecomv1.ServerFrame, error) {
	chans, err := s.store.PublicChannels(ctx)
	if err != nil {
		return nil, err
	}
	list := &litecomv1.ChannelList{}
	for _, ch := range chans {
		list.Channels = append(list.Channels, channelProto(ch))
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

// UserProto is the public view of a user; it omits email and credentials.
func UserProto(u store.User) *litecomv1.User {
	return &litecomv1.User{Id: u.ID, Username: u.Username, DisplayName: u.DisplayName, Role: litecomv1.UserRole(u.Role), AvatarVersion: u.AvatarVersion}
}
