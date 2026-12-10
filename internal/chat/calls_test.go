package chat_test

import (
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	litecomv1 "github.com/dankennedy/litecom/gen/litecom/v1"
	"github.com/dankennedy/litecom/internal/chat"
	"github.com/dankennedy/litecom/internal/store"
)

func startCall(ch int64, video bool) *litecomv1.ClientFrame {
	return &litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_StartCall{StartCall: &litecomv1.StartCall{ChannelId: ch, Video: video}}}
}

func joinCall(id string) *litecomv1.ClientFrame {
	return &litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_JoinCall{JoinCall: &litecomv1.JoinCall{CallId: id}}}
}

func leaveCall(id string) *litecomv1.ClientFrame {
	return &litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_LeaveCall{LeaveCall: &litecomv1.LeaveCall{CallId: id}}}
}

func declineCall(id string) *litecomv1.ClientFrame {
	return &litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_DeclineCall{DeclineCall: &litecomv1.DeclineCall{CallId: id}}}
}

// callReply sends a StartCall or JoinCall and returns the CallState reply.
func (c *client) callReply(f *litecomv1.ClientFrame) *litecomv1.CallState {
	c.t.Helper()
	r := c.reply(c.send(f))
	if r.GetCallState() == nil {
		c.t.Fatalf("expected CallState, got %v", r)
	}
	return r.GetCallState()
}

func (c *client) ok(f *litecomv1.ClientFrame) {
	c.t.Helper()
	if r := c.reply(c.send(f)); r.GetOk() == nil {
		c.t.Fatalf("expected Ok, got %v", r)
	}
}

func participantIDs(st *litecomv1.CallState) []int64 {
	var ids []int64
	for _, p := range st.GetParticipants() {
		ids = append(ids, p.GetUserId())
	}
	return ids
}

// awaitState waits for a pushed CallState for the call that satisfies pred.
func (c *client) awaitState(what, callID string, pred func(*litecomv1.CallState) bool) *litecomv1.CallState {
	c.t.Helper()
	f, _ := c.await(what, func(f *litecomv1.ServerFrame) bool {
		st := f.GetCallState()
		return st != nil && st.GetCall().GetId() == callID && pred(st)
	})
	return f.GetCallState()
}

func (c *client) awaitEnded(callID string) *litecomv1.CallEnded {
	c.t.Helper()
	f, _ := c.await("CallEnded", func(f *litecomv1.ServerFrame) bool {
		return f.GetEvent().GetEvent().GetCallEnded().GetCallId() == callID
	})
	return f.GetEvent().GetEvent().GetCallEnded()
}

func (e *env) openDirect(c *client, names ...string) int64 {
	e.t.Helper()
	var ids []int64
	for _, n := range names {
		ids = append(ids, e.ids[n])
	}
	f := c.reply(c.send(&litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_OpenDirect{OpenDirect: &litecomv1.OpenDirect{UserIds: ids}}}))
	return f.GetMembership().GetChannel().GetId()
}

func TestOneToOneCall(t *testing.T) {
	e := newEnv(t, chat.Config{}, "bob")
	root := e.connect("root", 0, false)
	bobPhone, bobLaptop := e.connect("bob", 0, false), e.connect("bob", 0, false)
	if !root.welcome.GetCallsEnabled() {
		t.Fatal("Welcome should say calls are enabled")
	}
	dm := e.openDirect(root, "bob")

	st := root.callReply(startCall(dm, true))
	id := st.GetCall().GetId()
	if id == "" || st.GetCall().GetStartedBy() != e.ids["root"] || !st.GetCall().GetVideo() || !slices.Equal(participantIDs(st), []int64{e.ids["root"]}) {
		t.Fatalf("start: %v", st)
	}
	for _, bob := range []*client{bobPhone, bobLaptop} {
		bob.await("CallStarted", func(f *litecomv1.ServerFrame) bool {
			return f.GetEvent().GetEvent().GetCallStarted().GetCallId() == id && f.GetEvent().GetEvent().GetSeq() == st.GetCall().GetStartedSeq()
		})
		ring, _ := bob.await("ringing", func(f *litecomv1.ServerFrame) bool { return f.GetCallRinging() != nil })
		if ring.GetCallRinging().GetCallerId() != e.ids["root"] || ring.GetCallRinging().GetCall().GetId() != id {
			t.Fatalf("ringing: %v", ring)
		}
	}

	st = bobLaptop.callReply(joinCall(id))
	if !slices.Equal(participantIDs(st), []int64{e.ids["root"], e.ids["bob"]}) {
		t.Fatalf("after answering: %v", st)
	}
	// The answering connection got its ring-stopped before the reply; check the other one.
	for _, bob := range []*client{bobPhone} {
		f, _ := bob.await("ring stopped", func(f *litecomv1.ServerFrame) bool { return f.GetCallRingStopped() != nil })
		if f.GetCallRingStopped().GetReason() != litecomv1.CallRingStopReason_CALL_RING_STOP_REASON_ANSWERED {
			t.Fatalf("ring stopped: %v", f)
		}
	}
	root.awaitState("bob joined", id, func(st *litecomv1.CallState) bool { return len(st.GetParticipants()) == 2 })

	// Either person hanging up ends a one-to-one call.
	root.ok(leaveCall(id))
	f, _ := bobLaptop.await("CallLeft", func(f *litecomv1.ServerFrame) bool { return f.GetCallLeft() != nil })
	if f.GetCallLeft().GetReason() != litecomv1.CallLeftReason_CALL_LEFT_REASON_ENDED {
		t.Fatalf("bob's CallLeft: %v", f)
	}
	ended := bobPhone.awaitEnded(id)
	if ended.GetReason() != litecomv1.CallEndReason_CALL_END_REASON_ENDED || ended.GetStartedSeq() != st.GetCall().GetStartedSeq() ||
		!slices.Equal(ended.GetParticipantIds(), []int64{e.ids["root"], e.ids["bob"]}) || ended.GetDurationMs() < 0 {
		t.Fatalf("CallEnded: %v", ended)
	}
	bobPhone.awaitState("ended state", id, func(st *litecomv1.CallState) bool { return st.GetEnded() })

	// The call is in history, and a new connection gets no state for it.
	again := e.connect("bob", 0, false)
	again.send(&litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_Ping{Ping: &litecomv1.Ping{}}})
	_, skipped := again.await("pong", func(f *litecomv1.ServerFrame) bool { return f.GetPong() != nil })
	for _, f := range skipped {
		if f.GetCallState() != nil || f.GetCallRinging() != nil {
			t.Fatalf("ended call in a new connection's snapshot: %v", f)
		}
	}
	batch := again.reply(again.send(&litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_FetchEvents{FetchEvents: &litecomv1.FetchEvents{ChannelId: dm}}})).GetEventBatch()
	var kinds []string
	for _, ev := range batch.GetEvents() {
		switch {
		case ev.GetCallStarted() != nil:
			kinds = append(kinds, "started")
		case ev.GetCallEnded() != nil:
			kinds = append(kinds, "ended")
		}
	}
	if !slices.Equal(kinds, []string{"started", "ended"}) {
		t.Fatalf("history: %v", kinds)
	}
}

func TestMissedCallCountsAsMention(t *testing.T) {
	e := newEnv(t, chat.Config{CallRingTimeout: 300 * time.Millisecond}, "bob")
	root := e.connect("root", 0, false)
	dm := e.openDirect(root, "bob")
	id := root.callReply(startCall(dm, false)).GetCall().GetId()

	// A client connecting while the call rings is told about it after Welcome.
	bob := e.connect("bob", 0, false)
	bob.await("snapshot state", func(f *litecomv1.ServerFrame) bool { return f.GetCallState().GetCall().GetId() == id })
	bob.await("snapshot ringing", func(f *litecomv1.ServerFrame) bool { return f.GetCallRinging().GetCall().GetId() == id })

	ended := bob.awaitEnded(id)
	if ended.GetReason() != litecomv1.CallEndReason_CALL_END_REASON_MISSED || !slices.Equal(ended.GetParticipantIds(), []int64{e.ids["root"]}) {
		t.Fatalf("CallEnded: %v", ended)
	}
	f, _ := bob.await("ring stopped", func(f *litecomv1.ServerFrame) bool { return f.GetCallRingStopped() != nil })
	if f.GetCallRingStopped().GetReason() != litecomv1.CallRingStopReason_CALL_RING_STOP_REASON_ENDED {
		t.Fatalf("ring stopped: %v", f)
	}
	root.awaitEnded(id)

	later := e.connect("bob", 0, false)
	for _, m := range later.welcome.GetMemberships() {
		if m.GetChannel().GetId() == dm && m.GetMentionCount() != 1 {
			t.Fatalf("missed call mention count %d, want 1", m.GetMentionCount())
		}
	}
	callerView := e.connect("root", 0, false)
	for _, m := range callerView.welcome.GetMemberships() {
		if m.GetChannel().GetId() == dm && m.GetMentionCount() != 0 {
			t.Fatalf("the caller's own missed call counted as their mention")
		}
	}
}

func TestCallerHangingUpBeforeAnswerIsMissed(t *testing.T) {
	e := newEnv(t, chat.Config{}, "bob")
	root, bob := e.connect("root", 0, false), e.connect("bob", 0, false)
	dm := e.openDirect(root, "bob")
	id := root.callReply(startCall(dm, false)).GetCall().GetId()
	bob.await("ringing", func(f *litecomv1.ServerFrame) bool { return f.GetCallRinging() != nil })
	root.ok(leaveCall(id))
	if r := bob.awaitEnded(id).GetReason(); r != litecomv1.CallEndReason_CALL_END_REASON_MISSED {
		t.Fatalf("reason %v, want missed", r)
	}
}

func TestDeclineEndsOneToOneCall(t *testing.T) {
	e := newEnv(t, chat.Config{}, "bob")
	root, bob := e.connect("root", 0, false), e.connect("bob", 0, false)
	dm := e.openDirect(root, "bob")
	id := root.callReply(startCall(dm, true)).GetCall().GetId()
	bob.await("ringing", func(f *litecomv1.ServerFrame) bool { return f.GetCallRinging() != nil })
	bob.ok(declineCall(id))
	// The event comes first, then the caller's connection learns it is out of the call.
	ev, _ := root.await("CallEnded", func(f *litecomv1.ServerFrame) bool { return f.GetEvent().GetEvent().GetCallEnded() != nil })
	if ev.GetEvent().GetEvent().GetCallEnded().GetReason() != litecomv1.CallEndReason_CALL_END_REASON_DECLINED || ev.GetEvent().GetEvent().GetAuthorId() != e.ids["bob"] {
		t.Fatalf("CallEnded: %v", ev)
	}
	f, _ := root.await("CallLeft", func(f *litecomv1.ServerFrame) bool { return f.GetCallLeft() != nil })
	if f.GetCallLeft().GetReason() != litecomv1.CallLeftReason_CALL_LEFT_REASON_ENDED {
		t.Fatalf("CallLeft: %v", f)
	}
	// Declining again, or joining the ended call, is harmless or not found.
	bob.ok(declineCall(id))
	bob.expectError(bob.send(joinCall(id)), litecomv1.ErrorCode_ERROR_CODE_NOT_FOUND)
}

func TestGroupDirectCallRingsEveryoneAndSurvivesOneDecline(t *testing.T) {
	e := newEnv(t, chat.Config{}, "bob", "carol")
	root, bob, carol := e.connect("root", 0, false), e.connect("bob", 0, false), e.connect("carol", 0, false)
	dm := e.openDirect(root, "bob", "carol")
	id := root.callReply(startCall(dm, false)).GetCall().GetId()
	bob.await("bob rings", func(f *litecomv1.ServerFrame) bool { return f.GetCallRinging() != nil })
	carol.await("carol rings", func(f *litecomv1.ServerFrame) bool { return f.GetCallRinging() != nil })
	bob.ok(declineCall(id))
	carol.callReply(joinCall(id))
	// Two people left in a group DM call keep going after the caller leaves.
	root.ok(leaveCall(id))
	st := carol.awaitState("root left", id, func(st *litecomv1.CallState) bool { return len(st.GetParticipants()) == 1 })
	if st.GetEnded() || participantIDs(st)[0] != e.ids["carol"] {
		t.Fatalf("after root left: %v", st)
	}
	carol.ok(leaveCall(id))
	if r := bob.awaitEnded(id).GetReason(); r != litecomv1.CallEndReason_CALL_END_REASON_ENDED {
		t.Fatalf("reason %v, want ended", r)
	}
}

func TestChannelCalls(t *testing.T) {
	e := newEnv(t, chat.Config{}, "bob", "carol")
	root, bob := e.connect("root", 0, false), e.connect("bob", 0, false)
	ch := root.createChannel("standup", litecomv1.ChannelKind_CHANNEL_KIND_PUBLIC)
	bob.join(ch)
	id := root.callReply(startCall(ch, false)).GetCall().GetId()

	// Starting a call where one is active joins it, so two people pressing call at once meet.
	st := bob.callReply(startCall(ch, true))
	if st.GetCall().GetId() != id || len(st.GetParticipants()) != 2 {
		t.Fatalf("second start: %v", st)
	}
	bob.ok(&litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_SetCallMedia{SetCallMedia: &litecomv1.SetCallMedia{CallId: id, Video: true}}})
	st = root.awaitState("bob's media", id, func(st *litecomv1.CallState) bool {
		return len(st.GetParticipants()) == 2 && st.GetParticipants()[1].GetVideo()
	})
	if p := st.GetParticipants()[1]; p.GetUserId() != e.ids["bob"] || p.GetAudio() {
		t.Fatalf("bob's media: %v", p)
	}

	// Channel calls do not ring; a member who joins the channel later sees the call after Welcome.
	carol := e.connect("carol", 0, false)
	carol.join(ch)
	late := e.connect("carol", 0, false)
	late.awaitState("snapshot", id, func(st *litecomv1.CallState) bool { return len(st.GetParticipants()) == 2 })

	// Not a member, not found.
	priv := root.createChannel("secret", litecomv1.ChannelKind_CHANNEL_KIND_PRIVATE)
	carol.expectError(carol.send(startCall(priv, false)), litecomv1.ErrorCode_ERROR_CODE_NOT_FOUND)

	root.ok(leaveCall(id))
	bob.awaitState("root left", id, func(st *litecomv1.CallState) bool { return len(st.GetParticipants()) == 1 })
	bob.ok(leaveCall(id))
	if r := carol.awaitEnded(id).GetReason(); r != litecomv1.CallEndReason_CALL_END_REASON_ENDED {
		t.Fatalf("reason %v", r)
	}
	for _, f := range []*client{carol, late} {
		_, skipped := f.await("ended state", func(f *litecomv1.ServerFrame) bool { return f.GetCallState().GetEnded() })
		for _, s := range skipped {
			if s.GetCallRinging() != nil {
				t.Fatal("a channel call rang")
			}
		}
	}
}

func TestReconnectGrace(t *testing.T) {
	e := newEnv(t, chat.Config{CallGrace: 300 * time.Millisecond}, "bob")
	root, bob := e.connect("root", 0, false), e.connect("bob", 0, false)
	ch := root.createChannel("standup", litecomv1.ChannelKind_CHANNEL_KIND_PUBLIC)
	bob.join(ch)
	id := root.callReply(startCall(ch, false)).GetCall().GetId()
	bob.callReply(joinCall(id))

	bob.ws.CloseNow()
	root.awaitState("bob reconnecting", id, func(st *litecomv1.CallState) bool {
		return len(st.GetParticipants()) == 2 && st.GetParticipants()[1].GetReconnecting()
	})
	bob = e.connect("bob", 0, false)
	st := bob.callReply(joinCall(id))
	if len(st.GetParticipants()) != 2 || st.GetParticipants()[1].GetReconnecting() {
		t.Fatalf("after rejoining: %v", st)
	}
	time.Sleep(400 * time.Millisecond) // past the grace period: the old timer must not fire
	bob.ok(&litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_SetCallMedia{SetCallMedia: &litecomv1.SetCallMedia{CallId: id, Audio: true}}})

	bob.ws.CloseNow()
	st = root.awaitState("bob timed out", id, func(st *litecomv1.CallState) bool { return len(st.GetParticipants()) == 1 })
	if participantIDs(st)[0] != e.ids["root"] {
		t.Fatalf("after timeout: %v", st)
	}
}

func TestOneCallPerUser(t *testing.T) {
	e := newEnv(t, chat.Config{}, "bob")
	desk, phone, bob := e.connect("root", 0, false), e.connect("root", 0, false), e.connect("bob", 0, false)
	a := desk.createChannel("alpha", litecomv1.ChannelKind_CHANNEL_KIND_PUBLIC)
	b := desk.createChannel("beta", litecomv1.ChannelKind_CHANNEL_KIND_PUBLIC)
	bob.join(a)
	first := desk.callReply(startCall(a, false)).GetCall().GetId()
	bob.callReply(joinCall(first))

	// Joining from another device moves the call there.
	st := phone.callReply(joinCall(first))
	if len(st.GetParticipants()) != 2 {
		t.Fatalf("after moving: %v", st)
	}
	f, _ := desk.await("CallLeft", func(f *litecomv1.ServerFrame) bool { return f.GetCallLeft() != nil })
	if f.GetCallLeft().GetReason() != litecomv1.CallLeftReason_CALL_LEFT_REASON_MOVED {
		t.Fatalf("desk CallLeft: %v", f)
	}

	// Starting another call leaves the first; CallLeft for it arrives before the reply.
	req := phone.send(startCall(b, false))
	reply, skipped := phone.await("start reply", func(f *litecomv1.ServerFrame) bool { return f.GetRequestId() == req })
	if reply.GetCallState().GetCall().GetId() == first {
		t.Fatalf("second start: %v", reply)
	}
	movedOut := false
	for _, f := range skipped {
		if f.GetCallLeft().GetCallId() == first && f.GetCallLeft().GetReason() == litecomv1.CallLeftReason_CALL_LEFT_REASON_MOVED {
			movedOut = true
		}
	}
	if !movedOut {
		t.Fatalf("no CallLeft for the first call before the reply: %v", skipped)
	}
	st = bob.awaitState("root left alpha", first, func(st *litecomv1.CallState) bool { return len(st.GetParticipants()) == 1 })
	if participantIDs(st)[0] != e.ids["bob"] {
		t.Fatalf("alpha after root left: %v", st)
	}

	// Leaving the channel leaves its call.
	if r := bob.reply(bob.send(&litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_LeaveChannel{LeaveChannel: &litecomv1.LeaveChannel{ChannelId: a}}})); r.GetMembershipRemoved() == nil {
		t.Fatalf("leave channel: %v", r)
	}
	f, _ = bob.await("CallLeft", func(f *litecomv1.ServerFrame) bool { return f.GetCallLeft() != nil })
	if f.GetCallLeft().GetReason() != litecomv1.CallLeftReason_CALL_LEFT_REASON_LEFT_CHANNEL {
		t.Fatalf("bob CallLeft: %v", f)
	}
	desk.awaitEnded(first)
}

func TestCallLimitsAndSwitch(t *testing.T) {
	e := newEnv(t, chat.Config{MaxCallParticipants: 1}, "bob")
	root, bob := e.connect("root", 0, false), e.connect("bob", 0, false)
	ch := root.createChannel("standup", litecomv1.ChannelKind_CHANNEL_KIND_PUBLIC)
	bob.join(ch)
	id := root.callReply(startCall(ch, false)).GetCall().GetId()
	bob.expectError(bob.send(joinCall(id)), litecomv1.ErrorCode_ERROR_CODE_FORBIDDEN)

	off := newEnv(t, chat.Config{CallsDisabled: true})
	c := off.connect("root", 0, false)
	if c.welcome.GetCallsEnabled() {
		t.Fatal("Welcome should say calls are off")
	}
	general := c.createChannel("x", litecomv1.ChannelKind_CHANNEL_KIND_PUBLIC)
	c.expectError(c.send(startCall(general, false)), litecomv1.ErrorCode_ERROR_CODE_FORBIDDEN)
}

func TestRestartEndsCalls(t *testing.T) {
	e := newEnv(t, chat.Config{}, "bob")
	root, bob := e.connect("root", 0, false), e.connect("bob", 0, false)
	ch := root.createChannel("standup", litecomv1.ChannelKind_CHANNEL_KIND_PUBLIC)
	bob.join(ch)
	st := root.callReply(startCall(ch, false))
	bob.callReply(joinCall(st.GetCall().GetId()))
	other := root.createChannel("other", litecomv1.ChannelKind_CHANNEL_KIND_PUBLIC)

	// A graceful stop ends the call with what it knows.
	e.chat.Close()
	evs, err := e.store.Events(t.Context(), ch, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	last := decode(t, evs[len(evs)-1]).GetCallEnded()
	if last.GetReason() != litecomv1.CallEndReason_CALL_END_REASON_SERVER_RESTART || len(last.GetParticipantIds()) != 2 || last.GetDurationMs() < 0 {
		t.Fatalf("graceful stop: %v", last)
	}
	if calls, err := e.store.ActiveCalls(t.Context()); err != nil || len(calls) != 0 {
		t.Fatalf("active calls after stop: %v, %v", calls, err)
	}

	// A crash leaves a call the store still holds as active; the next start ends it.
	if _, _, err := e.store.AppendEvent(t.Context(), store.NewEvent{ChannelID: other, AuthorID: e.ids["root"], Kind: 20,
		Change: &store.ChannelChange{StartCall: &store.ActiveCall{ID: "crashed"}}}); err != nil {
		t.Fatal(err)
	}
	restarted, err := chat.New(t.Context(), e.store, e.auth, chat.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	evs, err = e.store.Events(t.Context(), other, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	end := decode(t, evs[len(evs)-1]).GetCallEnded()
	if end.GetCallId() != "crashed" || end.GetReason() != litecomv1.CallEndReason_CALL_END_REASON_SERVER_RESTART || end.GetDurationMs() != 0 {
		t.Fatalf("after a crash: %v", end)
	}
}

func decode(t *testing.T, ev store.Event) *litecomv1.Event {
	t.Helper()
	var out litecomv1.Event
	if err := proto.Unmarshal(ev.Payload, &out); err != nil {
		t.Fatal(err)
	}
	return &out
}
