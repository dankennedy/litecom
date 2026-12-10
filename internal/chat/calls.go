package chat

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"maps"
	"slices"
	"sync"
	"time"

	litecomv1 "github.com/dankennedy/litecom/gen/litecom/v1"
	"github.com/dankennedy/litecom/internal/apierr"
	"github.com/dankennedy/litecom/internal/store"
)

// Calls (plan 006, decision 0015). Every change to a call runs in the sequencer, so call state
// and the CallStarted and CallEnded events stay in one order. callsMu additionally guards the
// registry for readers outside the sequencer (a new connection's snapshot), and frames about
// calls are enqueued while holding it, so a snapshot can never be followed by an older state.

const (
	kindCallStarted store.EventKind = 20
	kindCallEnded   store.EventKind = 21
)

var errNoCall = apierr.New(litecomv1.ErrorCode_ERROR_CODE_NOT_FOUND, "no such call; it may have ended")

type call struct {
	info *litecomv1.Call
	// oneToOne is a call in a direct channel of two people: it ends when either leaves after
	// both were in it.
	oneToOne     bool
	started      time.Time
	participants map[int64]*participant
	everJoined   map[int64]bool
	ringing      map[int64]bool
	ringTimer    *time.Timer
}

type participant struct {
	userID       int64
	conn         *conn
	joined       time.Time
	audio        bool
	video        bool
	screen       bool
	reconnecting bool
	// media is whether the participant's media session with the relay is connected.
	media bool
	grace *time.Timer
}

type callRegistry struct {
	mu        sync.Mutex
	byID      map[string]*call
	byChannel map[int64]*call
	byUser    map[int64]*call
}

func newCallRegistry() callRegistry {
	return callRegistry{byID: map[string]*call{}, byChannel: map[int64]*call{}, byUser: map[int64]*call{}}
}

func (s *Service) callsEnabled() error {
	if s.cfg.CallsDisabled {
		return apierr.New(litecomv1.ErrorCode_ERROR_CODE_FORBIDDEN, "calls are turned off on this server")
	}
	return nil
}

func okFrame() *litecomv1.ServerFrame {
	return &litecomv1.ServerFrame{Kind: &litecomv1.ServerFrame_Ok{Ok: &litecomv1.Ok{}}}
}

func (cl *call) state(ended bool) *litecomv1.CallState {
	st := &litecomv1.CallState{Call: cl.info, Ended: ended}
	ps := slices.SortedFunc(maps.Values(cl.participants), func(a, b *participant) int {
		return cmp.Or(a.joined.Compare(b.joined), cmp.Compare(a.userID, b.userID))
	})
	for _, p := range ps {
		st.Participants = append(st.Participants, &litecomv1.CallParticipant{
			UserId: p.userID, JoinedUnixMs: p.joined.UnixMilli(),
			Audio: p.audio, Video: p.video, Screen: p.screen, Reconnecting: p.reconnecting, Media: p.media,
		})
	}
	return st
}

func callStateFrame(st *litecomv1.CallState) *litecomv1.ServerFrame {
	return &litecomv1.ServerFrame{Kind: &litecomv1.ServerFrame_CallState{CallState: st}}
}

func ringStoppedFrame(callID string, reason litecomv1.CallRingStopReason) *litecomv1.ServerFrame {
	return &litecomv1.ServerFrame{Kind: &litecomv1.ServerFrame_CallRingStopped{CallRingStopped: &litecomv1.CallRingStopped{CallId: callID, Reason: reason}}}
}

func callLeftFrame(callID string, reason litecomv1.CallLeftReason) *litecomv1.ServerFrame {
	return &litecomv1.ServerFrame{Kind: &litecomv1.ServerFrame_CallLeft{CallLeft: &litecomv1.CallLeft{CallId: callID, Reason: reason}}}
}

// pushCallState sends a call's state to every member of its channel except skip, which gets it
// as a reply instead. Callers hold callsMu.
func (s *Service) pushCallState(cl *call, ended bool, skip *conn) {
	frame := callStateFrame(cl.state(ended))
	for _, uid := range s.hub.memberIDs(cl.info.GetChannelId()) {
		s.hub.sendToUser(uid, frame, skip)
	}
}

// callSnapshot queues the state of every active call in the user's channels, and any call
// ringing them, on a new connection. Queued frames are written after Welcome and the replay.
func (s *Service) callSnapshot(c *conn) {
	s.calls.mu.Lock()
	defer s.calls.mu.Unlock()
	for _, cl := range s.calls.byID {
		if !s.hub.isMember(cl.info.GetChannelId(), c.userID) {
			continue
		}
		c.enqueue(outbound{frame: newFrame(callStateFrame(cl.state(false)))})
		if cl.ringing[c.userID] {
			c.enqueue(outbound{frame: newFrame(&litecomv1.ServerFrame{Kind: &litecomv1.ServerFrame_CallRinging{CallRinging: &litecomv1.CallRinging{
				Call: cl.info, CallerId: cl.info.GetStartedBy(),
			}}})})
		}
	}
}

func (s *Service) startCall(ctx context.Context, c *conn, requestID uint64, u store.User, req *litecomv1.StartCall) error {
	if err := s.callsEnabled(); err != nil {
		return err
	}
	return s.inSequence(ctx, func() error {
		channelID := req.GetChannelId()
		if err := s.requireMember(channelID, u.ID); err != nil {
			return err
		}
		if cl := s.calls.byChannel[channelID]; cl != nil {
			return s.joinCallLocked(ctx, c, requestID, u, cl)
		}
		ch, err := s.store.ChannelByID(ctx, channelID)
		if err != nil {
			return storeErr(err)
		}
		if err := s.leaveCurrentCall(ctx, u.ID); err != nil {
			return err
		}
		id := rand.Text()
		body := &litecomv1.Event{Body: &litecomv1.Event_CallStarted{CallStarted: &litecomv1.CallStarted{CallId: id, Video: req.GetVideo()}}}
		n := store.NewEvent{ChannelID: channelID, AuthorID: u.ID, Kind: kindCallStarted, Change: &store.ChannelChange{StartCall: &store.ActiveCall{ID: id, Video: req.GetVideo()}}}
		ev, _, err := s.append(ctx, n, body)
		if errors.Is(err, store.ErrExists) {
			// A call the store still holds as active but memory does not, after a failed end:
			// close it so the channel can call again.
			if err := s.endStoredCalls(ctx, channelID); err != nil {
				return err
			}
			ev, _, err = s.append(ctx, n, body)
		}
		if err != nil {
			return storeErr(err)
		}
		now := time.Now()
		members := s.hub.memberIDs(channelID)
		cl := &call{
			info: &litecomv1.Call{
				Id: id, ChannelId: channelID, StartedSeq: ev.GetSeq(), StartedBy: u.ID,
				StartedUnixMs: ev.GetCreatedUnixMs(), Video: req.GetVideo(),
			},
			oneToOne:     ch.Kind == store.ChannelDirect && len(members) == 2,
			started:      now,
			participants: map[int64]*participant{u.ID: {userID: u.ID, conn: c, joined: now, audio: true, video: req.GetVideo()}},
			everJoined:   map[int64]bool{u.ID: true},
			ringing:      map[int64]bool{},
		}
		s.hub.publish(ev)

		s.calls.mu.Lock()
		defer s.calls.mu.Unlock()
		s.calls.byID[id], s.calls.byChannel[channelID], s.calls.byUser[u.ID] = cl, cl, cl
		if ch.Kind == store.ChannelDirect {
			ring := &litecomv1.ServerFrame{Kind: &litecomv1.ServerFrame_CallRinging{CallRinging: &litecomv1.CallRinging{Call: cl.info, CallerId: u.ID}}}
			for _, uid := range members {
				if uid != u.ID {
					cl.ringing[uid] = true
					s.hub.sendToUser(uid, ring, nil)
				}
			}
			if len(cl.ringing) > 0 {
				cl.ringTimer = time.AfterFunc(s.cfg.CallRingTimeout, func() {
					_ = s.inSequence(context.Background(), func() error { return s.ringTimedOut(context.Background(), id) })
				})
			}
		}
		c.reply(requestID, callStateFrame(cl.state(false)))
		s.pushCallState(cl, false, c)
		return nil
	})
}

func (s *Service) joinCall(ctx context.Context, c *conn, requestID uint64, u store.User, req *litecomv1.JoinCall) error {
	if err := s.callsEnabled(); err != nil {
		return err
	}
	return s.inSequence(ctx, func() error {
		cl := s.calls.byID[req.GetCallId()]
		if cl == nil || !s.hub.isMember(cl.info.GetChannelId(), u.ID) {
			return errNoCall
		}
		return s.joinCallLocked(ctx, c, requestID, u, cl)
	})
}

// joinCallLocked adds the user to the call on connection c: a new participant, a rejoin after a
// dropped connection, or a move from another of the user's connections.
func (s *Service) joinCallLocked(ctx context.Context, c *conn, requestID uint64, u store.User, cl *call) error {
	if cl.participants[u.ID] == nil {
		if len(cl.participants) >= s.cfg.MaxCallParticipants {
			return apierr.New(litecomv1.ErrorCode_ERROR_CODE_FORBIDDEN, "the call is full (%d people)", s.cfg.MaxCallParticipants)
		}
		if err := s.leaveCurrentCall(ctx, u.ID); err != nil {
			return err
		}
	}
	if s.joinLocked(c, requestID, u, cl) {
		// The call moved from another live connection, whose media session goes with it; the
		// new connection starts its own. A connection that dropped keeps its media session,
		// which may still be flowing.
		s.mediaLeave(cl.info.GetId(), u.ID)
	}
	return nil
}

// joinLocked updates the call for joinCallLocked under callsMu and reports whether the call
// moved from another live connection.
func (s *Service) joinLocked(c *conn, requestID uint64, u store.User, cl *call) (moved bool) {
	s.calls.mu.Lock()
	defer s.calls.mu.Unlock()
	if p := cl.participants[u.ID]; p != nil {
		if p.conn != c {
			select {
			case <-p.conn.closed:
			default:
				moved = true
				p.media = false
			}
			p.conn.enqueue(outbound{frame: newFrame(callLeftFrame(cl.info.GetId(), litecomv1.CallLeftReason_CALL_LEFT_REASON_MOVED))})
			p.conn = c
		}
		if p.grace != nil {
			p.grace.Stop()
			p.grace = nil
		}
		p.reconnecting = false
	} else {
		cl.participants[u.ID] = &participant{userID: u.ID, conn: c, joined: time.Now(), audio: true, video: cl.info.GetVideo()}
		cl.everJoined[u.ID] = true
		s.calls.byUser[u.ID] = cl
	}
	if cl.ringing[u.ID] {
		delete(cl.ringing, u.ID)
		s.hub.sendToUser(u.ID, ringStoppedFrame(cl.info.GetId(), litecomv1.CallRingStopReason_CALL_RING_STOP_REASON_ANSWERED), nil)
	}
	c.reply(requestID, callStateFrame(cl.state(false)))
	s.pushCallState(cl, false, c)
	return moved
}

func (s *Service) leaveCall(ctx context.Context, c *conn, requestID uint64, u store.User, req *litecomv1.LeaveCall) error {
	return s.inSequence(ctx, func() error {
		cl := s.calls.byID[req.GetCallId()]
		if cl != nil && cl.participants[u.ID] != nil {
			if err := s.removeParticipant(ctx, cl, u.ID, litecomv1.CallLeftReason_CALL_LEFT_REASON_LEFT, c); err != nil {
				return err
			}
		}
		c.reply(requestID, okFrame())
		return nil
	})
}

// leaveCurrentCall takes the user out of whatever call they are in, before they start or join
// another; the connection that held it gets CallLeft.
func (s *Service) leaveCurrentCall(ctx context.Context, userID int64) error {
	cl := s.calls.byUser[userID]
	if cl == nil {
		return nil
	}
	return s.removeParticipant(ctx, cl, userID, litecomv1.CallLeftReason_CALL_LEFT_REASON_MOVED, nil)
}

// removeParticipant takes a user out of a call and ends the call if that leaves it empty, or
// leaves one person in a one-to-one call. The participant's connection gets CallLeft unless it
// is skip (the connection asking).
func (s *Service) removeParticipant(ctx context.Context, cl *call, userID int64, reason litecomv1.CallLeftReason, skip *conn) error {
	s.calls.mu.Lock()
	p := cl.participants[userID]
	delete(cl.participants, userID)
	delete(s.calls.byUser, userID)
	if p.grace != nil {
		p.grace.Stop()
	}
	if p.conn != skip {
		p.conn.enqueue(outbound{frame: newFrame(callLeftFrame(cl.info.GetId(), reason))})
	}
	ending := len(cl.participants) == 0 || (cl.oneToOne && len(cl.everJoined) >= 2)
	if !ending {
		s.pushCallState(cl, false, nil)
	}
	s.calls.mu.Unlock()
	s.mediaLeave(cl.info.GetId(), userID)
	if !ending {
		return nil
	}
	if len(cl.everJoined) == 1 && len(cl.ringing) > 0 {
		return s.endCall(ctx, cl, litecomv1.CallEndReason_CALL_END_REASON_MISSED, cl.info.GetStartedBy())
	}
	return s.endCall(ctx, cl, litecomv1.CallEndReason_CALL_END_REASON_ENDED, userID)
}

// endCall stores CallEnded and drops the call. A missed call mentions everyone still being rung,
// so it counts as unread for them.
func (s *Service) endCall(ctx context.Context, cl *call, reason litecomv1.CallEndReason, author int64) error {
	var mentions []int64
	if reason == litecomv1.CallEndReason_CALL_END_REASON_MISSED {
		mentions = slices.Sorted(maps.Keys(cl.ringing))
	}
	ended := &litecomv1.CallEnded{
		CallId: cl.info.GetId(), StartedSeq: cl.info.GetStartedSeq(), DurationMs: time.Since(cl.started).Milliseconds(),
		ParticipantIds: slices.Sorted(maps.Keys(cl.everJoined)), Reason: reason,
	}
	body := &litecomv1.Event{Body: &litecomv1.Event_CallEnded{CallEnded: ended}}
	ev, _, err := s.append(ctx, store.NewEvent{
		ChannelID: cl.info.GetChannelId(), AuthorID: author, Kind: kindCallEnded,
		Change: &store.ChannelChange{EndCall: cl.info.GetId(), Mentions: mentions},
	}, body)
	if err != nil {
		// The call is dropped from memory regardless; the store's record of it is closed by the
		// next StartCall in the channel or the next restart.
		s.log.Error("could not store the end of a call", "call", cl.info.GetId(), "error", err)
	} else {
		s.hub.publish(ev)
	}

	if s.cfg.Media != nil {
		s.cfg.Media.End(cl.info.GetId())
	}

	s.calls.mu.Lock()
	defer s.calls.mu.Unlock()
	delete(s.calls.byID, cl.info.GetId())
	delete(s.calls.byChannel, cl.info.GetChannelId())
	if cl.ringTimer != nil {
		cl.ringTimer.Stop()
	}
	for uid := range cl.ringing {
		s.hub.sendToUser(uid, ringStoppedFrame(cl.info.GetId(), litecomv1.CallRingStopReason_CALL_RING_STOP_REASON_ENDED), nil)
	}
	for uid, p := range cl.participants {
		delete(s.calls.byUser, uid)
		if p.grace != nil {
			p.grace.Stop()
		}
		p.conn.enqueue(outbound{frame: newFrame(callLeftFrame(cl.info.GetId(), litecomv1.CallLeftReason_CALL_LEFT_REASON_ENDED))})
	}
	s.pushCallState(cl, true, nil)
	return nil
}

func (s *Service) declineCall(ctx context.Context, c *conn, requestID uint64, u store.User, req *litecomv1.DeclineCall) error {
	return s.inSequence(ctx, func() error {
		cl := s.calls.byID[req.GetCallId()]
		if cl == nil || !cl.ringing[u.ID] {
			c.reply(requestID, okFrame())
			return nil
		}
		s.calls.mu.Lock()
		delete(cl.ringing, u.ID)
		s.hub.sendToUser(u.ID, ringStoppedFrame(cl.info.GetId(), litecomv1.CallRingStopReason_CALL_RING_STOP_REASON_DECLINED), nil)
		everyoneDeclined := len(cl.ringing) == 0 && len(cl.everJoined) == 1
		s.calls.mu.Unlock()
		if cl.oneToOne || everyoneDeclined {
			if err := s.endCall(ctx, cl, litecomv1.CallEndReason_CALL_END_REASON_DECLINED, u.ID); err != nil {
				return err
			}
		}
		c.reply(requestID, okFrame())
		return nil
	})
}

// ringTimedOut stops a call ringing; a call nobody answered ends as missed (sequencer only).
func (s *Service) ringTimedOut(ctx context.Context, callID string) error {
	cl := s.calls.byID[callID]
	if cl == nil || len(cl.ringing) == 0 {
		return nil
	}
	if len(cl.everJoined) == 1 {
		return s.endCall(ctx, cl, litecomv1.CallEndReason_CALL_END_REASON_MISSED, cl.info.GetStartedBy())
	}
	s.calls.mu.Lock()
	defer s.calls.mu.Unlock()
	for uid := range cl.ringing {
		s.hub.sendToUser(uid, ringStoppedFrame(callID, litecomv1.CallRingStopReason_CALL_RING_STOP_REASON_TIMEOUT), nil)
	}
	clear(cl.ringing)
	return nil
}

func (s *Service) setCallMedia(ctx context.Context, c *conn, requestID uint64, u store.User, req *litecomv1.SetCallMedia) error {
	return s.inSequence(ctx, func() error {
		cl := s.calls.byID[req.GetCallId()]
		if cl == nil || cl.participants[u.ID] == nil {
			return errNoCall
		}
		s.calls.mu.Lock()
		defer s.calls.mu.Unlock()
		p := cl.participants[u.ID]
		p.audio, p.video, p.screen = req.GetAudio(), req.GetVideo(), req.GetScreen()
		c.reply(requestID, okFrame())
		s.pushCallState(cl, false, nil)
		return nil
	})
}

// callConnClosed keeps a participant whose connection dropped in the call for the grace period,
// so a client that reconnects and sends JoinCall again carries on in the same call.
func (s *Service) callConnClosed(c *conn) {
	_ = s.inSequence(context.Background(), func() error {
		cl := s.calls.byUser[c.userID]
		if cl == nil {
			return nil
		}
		s.calls.mu.Lock()
		defer s.calls.mu.Unlock()
		p := cl.participants[c.userID]
		if p.conn != c || p.reconnecting {
			return nil
		}
		p.reconnecting = true
		p.grace = time.AfterFunc(s.cfg.CallGrace, func() {
			_ = s.inSequence(context.Background(), func() error {
				if cl.participants[c.userID] != p || !p.reconnecting {
					return nil
				}
				return s.removeParticipant(context.Background(), cl, c.userID, litecomv1.CallLeftReason_CALL_LEFT_REASON_TIMED_OUT, nil)
			})
		})
		s.pushCallState(cl, false, nil)
		return nil
	})
}

// callMemberLeft takes a user who left a channel out of its call and stops it ringing them
// (sequencer only, after the hub has removed the member).
func (s *Service) callMemberLeft(ctx context.Context, channelID, userID int64) error {
	cl := s.calls.byChannel[channelID]
	if cl == nil {
		return nil
	}
	s.calls.mu.Lock()
	if cl.ringing[userID] {
		delete(cl.ringing, userID)
		s.hub.sendToUser(userID, ringStoppedFrame(cl.info.GetId(), litecomv1.CallRingStopReason_CALL_RING_STOP_REASON_ENDED), nil)
	}
	s.calls.mu.Unlock()
	if cl.participants[userID] == nil {
		return nil
	}
	return s.removeParticipant(ctx, cl, userID, litecomv1.CallLeftReason_CALL_LEFT_REASON_LEFT_CHANNEL, nil)
}

// endAllCalls ends every active call, for a server shutting down.
func (s *Service) endAllCalls(ctx context.Context) {
	_ = s.inSequence(ctx, func() error {
		for _, cl := range slices.Collect(maps.Values(s.calls.byID)) {
			if err := s.endCall(ctx, cl, litecomv1.CallEndReason_CALL_END_REASON_SERVER_RESTART, cl.info.GetStartedBy()); err != nil {
				return err
			}
		}
		return nil
	})
}

// endInterruptedCalls ends the calls the store holds as active from before a restart; their
// participants and end time are unknown.
func (s *Service) endInterruptedCalls(ctx context.Context) error {
	return s.inSequence(ctx, func() error { return s.endStoredCalls(ctx, 0) })
}

// endStoredCalls writes CallEnded for calls the store holds as active and memory does not: in
// one channel, or in all of them when channelID is 0 (sequencer only).
func (s *Service) endStoredCalls(ctx context.Context, channelID int64) error {
	calls, err := s.store.ActiveCalls(ctx)
	if err != nil {
		return err
	}
	for _, a := range calls {
		if (channelID != 0 && a.ChannelID != channelID) || s.calls.byID[a.ID] != nil {
			continue
		}
		body := &litecomv1.Event{Body: &litecomv1.Event_CallEnded{CallEnded: &litecomv1.CallEnded{
			CallId: a.ID, StartedSeq: a.StartedSeq, Reason: litecomv1.CallEndReason_CALL_END_REASON_SERVER_RESTART,
		}}}
		ev, _, err := s.append(ctx, store.NewEvent{ChannelID: a.ChannelID, AuthorID: a.StartedBy, Kind: kindCallEnded, Change: &store.ChannelChange{EndCall: a.ID}}, body)
		if err != nil {
			return err
		}
		s.hub.publish(ev)
	}
	return nil
}
