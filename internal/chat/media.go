package chat

import (
	"context"

	litecomv1 "github.com/dankennedy/litecom/gen/litecom/v1"
	"github.com/dankennedy/litecom/internal/apierr"
	"github.com/dankennedy/litecom/internal/store"
)

// MediaServer is the media relay for calls (package rtc). The chat service calls it from the
// sequencer and never while holding callsMu, because the relay calls back into MediaEvents,
// which takes callsMu.
type MediaServer interface {
	// Signal handles a participant's signalling; the service has checked they are in the call.
	Signal(callID string, userID int64, sig *litecomv1.RtcSignal) error
	// Leave ends a participant's media session; End ends a call's.
	Leave(callID string, userID int64)
	End(callID string)
}

// MediaEvents is what the media relay reports back: signalling for clients, media sessions
// connecting and ending, and active speakers. It satisfies rtc.Sink.
type MediaEvents struct{ s *Service }

// MediaEvents returns the sink to give the media relay.
func (s *Service) MediaEvents() MediaEvents { return MediaEvents{s} }

// participantLocked returns a participant in a call, or nil. Callers hold callsMu.
func (s *Service) participantLocked(callID string, userID int64) *participant {
	if cl := s.calls.byID[callID]; cl != nil {
		return cl.participants[userID]
	}
	return nil
}

// Signal sends signalling to the connection holding the user's place in the call.
func (m MediaEvents) Signal(callID string, userID int64, sig *litecomv1.RtcSignal) {
	m.s.calls.mu.Lock()
	defer m.s.calls.mu.Unlock()
	if p := m.s.participantLocked(callID, userID); p != nil {
		p.conn.enqueue(outbound{frame: newFrame(&litecomv1.ServerFrame{Kind: &litecomv1.ServerFrame_RtcSignal{RtcSignal: sig}})})
	}
}

// MediaConnected records whether a participant's media session is up and tells the channel.
func (m MediaEvents) MediaConnected(callID string, userID int64, connected bool) {
	m.s.calls.mu.Lock()
	defer m.s.calls.mu.Unlock()
	p := m.s.participantLocked(callID, userID)
	if p == nil || p.media == connected {
		return
	}
	p.media = connected
	m.s.pushCallState(m.s.calls.byID[callID], false, nil)
}

// ActiveSpeakers tells the call's participants who is speaking.
func (m MediaEvents) ActiveSpeakers(callID string, userIDs []int64) {
	m.s.calls.mu.Lock()
	defer m.s.calls.mu.Unlock()
	cl := m.s.calls.byID[callID]
	if cl == nil {
		return
	}
	frame := newFrame(&litecomv1.ServerFrame{Kind: &litecomv1.ServerFrame_ActiveSpeakers{ActiveSpeakers: &litecomv1.ActiveSpeakers{CallId: callID, UserIds: userIDs}}})
	for _, p := range cl.participants {
		p.conn.enqueue(outbound{frame: frame})
	}
}

// mediaLeave ends a participant's media session (sequencer only, without callsMu).
func (s *Service) mediaLeave(callID string, userID int64) {
	if s.cfg.Media != nil {
		s.cfg.Media.Leave(callID, userID)
	}
}

// rtcSignal passes a participant's signalling to the media relay. Only the connection holding
// the user's place in the call may signal for it.
func (s *Service) rtcSignal(ctx context.Context, c *conn, requestID uint64, u store.User, sig *litecomv1.RtcSignal) error {
	if s.cfg.Media == nil {
		return apierr.New(litecomv1.ErrorCode_ERROR_CODE_UNAVAILABLE, "this server has no media relay")
	}
	return s.inSequence(ctx, func() error {
		s.calls.mu.Lock()
		p := s.participantLocked(sig.GetCallId(), u.ID)
		s.calls.mu.Unlock()
		if p == nil {
			return errNoCall
		}
		if p.conn != c {
			return apierr.Invalid("the call is on another connection; send JoinCall to move it here")
		}
		if err := s.cfg.Media.Signal(sig.GetCallId(), u.ID, sig); err != nil {
			return apierr.Invalid("%v", err)
		}
		if requestID != 0 {
			c.reply(requestID, okFrame())
		}
		return nil
	})
}
