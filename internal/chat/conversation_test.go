package chat_test

import (
	"slices"
	"testing"

	litecomv1 "github.com/dankennedy/litecom/gen/litecom/v1"
	"github.com/dankennedy/litecom/internal/chat"
)

func sendFrame(ch int64, id string, root int64, body any) *litecomv1.ClientFrame {
	s := &litecomv1.Send{ChannelId: ch, ClientMsgId: id, ThreadRootSeq: root}
	switch b := body.(type) {
	case *litecomv1.MessagePosted:
		s.Body = &litecomv1.Send_MessagePosted{MessagePosted: b}
	case *litecomv1.MessageEdited:
		s.Body = &litecomv1.Send_MessageEdited{MessageEdited: b}
	case *litecomv1.MessageDeleted:
		s.Body = &litecomv1.Send_MessageDeleted{MessageDeleted: b}
	case *litecomv1.ReactionAdded:
		s.Body = &litecomv1.Send_ReactionAdded{ReactionAdded: b}
	case *litecomv1.ReactionRemoved:
		s.Body = &litecomv1.Send_ReactionRemoved{ReactionRemoved: b}
	}
	return &litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_Send{Send: s}}
}

func (c *client) ack(f *litecomv1.ClientFrame) *litecomv1.SendAck {
	c.t.Helper()
	r := c.reply(c.send(f))
	if r.GetSendAck() == nil {
		c.t.Fatalf("expected an ack, got %v", r)
	}
	return r.GetSendAck()
}

func TestThreads(t *testing.T) {
	e := newEnv(t, chat.Config{}, "bob")
	root, bob := e.connect("root", 0, false), e.connect("bob", 0, false)
	ch := root.createChannel("general", litecomv1.ChannelKind_CHANNEL_KIND_PUBLIC)
	bob.join(ch)
	top := root.post(ch, "top", "question?")
	root.post(ch, "noise", "unrelated")

	reply := bob.ack(sendFrame(ch, "r1", top.GetSeq(), &litecomv1.MessagePosted{Text: "answer"}))
	ev, _ := root.await("reply", isMessage("answer"))
	if ev.GetEvent().GetEvent().GetThreadRootSeq() != top.GetSeq() {
		t.Fatalf("reply event: %v", ev.GetEvent().GetEvent())
	}
	bob.expectError(bob.send(sendFrame(ch, "r2", reply.GetSeq(), &litecomv1.MessagePosted{Text: "nested"})), litecomv1.ErrorCode_ERROR_CODE_INVALID)
	bob.expectError(bob.send(sendFrame(ch, "r3", 999, &litecomv1.MessagePosted{Text: "orphan"})), litecomv1.ErrorCode_ERROR_CODE_NOT_FOUND)

	edit := bob.ack(sendFrame(ch, "e1", 0, &litecomv1.MessageEdited{TargetSeq: reply.GetSeq(), Text: "better answer"}))
	react := root.ack(sendFrame(ch, "x1", 0, &litecomv1.ReactionAdded{TargetSeq: reply.GetSeq(), Emoji: ":+1:"}))

	f := root.reply(root.send(&litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_FetchThread{FetchThread: &litecomv1.FetchThread{ChannelId: ch, RootSeq: top.GetSeq()}}}))
	var seqs []int64
	for _, ev := range f.GetEventBatch().GetEvents() {
		seqs = append(seqs, ev.GetSeq())
		if ev.GetSeq() != top.GetSeq() && ev.GetThreadRootSeq() != top.GetSeq() {
			t.Fatalf("thread event %d does not carry the root: %v", ev.GetSeq(), ev)
		}
	}
	if want := []int64{top.GetSeq(), reply.GetSeq(), edit.GetSeq(), react.GetSeq()}; !slices.Equal(seqs, want) {
		t.Fatalf("thread seqs %v, want %v", seqs, want)
	}
	root.expectError(root.send(&litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_FetchThread{FetchThread: &litecomv1.FetchThread{ChannelId: ch, RootSeq: 999}}}), litecomv1.ErrorCode_ERROR_CODE_NOT_FOUND)
}

func TestReactions(t *testing.T) {
	e := newEnv(t, chat.Config{}, "bob")
	root, bob := e.connect("root", 0, false), e.connect("bob", 0, false)
	ch := root.createChannel("general", litecomv1.ChannelKind_CHANNEL_KIND_PUBLIC)
	bob.join(ch)
	msg := root.post(ch, "m", "react to me")

	bob.ack(sendFrame(ch, "a1", 0, &litecomv1.ReactionAdded{TargetSeq: msg.GetSeq(), Emoji: "🎉"}))
	root.await("reaction", func(f *litecomv1.ServerFrame) bool {
		return f.GetEvent().GetEvent().GetReactionAdded().GetEmoji() == "🎉"
	})
	bob.expectError(bob.send(sendFrame(ch, "a2", 0, &litecomv1.ReactionAdded{TargetSeq: msg.GetSeq(), Emoji: "🎉"})), litecomv1.ErrorCode_ERROR_CODE_INVALID)
	bob.expectError(bob.send(sendFrame(ch, "a3", 0, &litecomv1.ReactionRemoved{TargetSeq: msg.GetSeq(), Emoji: ":tada:"})), litecomv1.ErrorCode_ERROR_CODE_INVALID)
	bob.expectError(bob.send(sendFrame(ch, "a4", 0, &litecomv1.ReactionAdded{TargetSeq: msg.GetSeq(), Emoji: "not emoji"})), litecomv1.ErrorCode_ERROR_CODE_INVALID)
	bob.ack(sendFrame(ch, "a5", 0, &litecomv1.ReactionAdded{TargetSeq: msg.GetSeq(), Emoji: ":thumbs_up:"}))
	bob.ack(sendFrame(ch, "a6", 0, &litecomv1.ReactionRemoved{TargetSeq: msg.GetSeq(), Emoji: "🎉"}))
	// Retrying an accepted reaction is a duplicate, not "already reacted".
	if a := bob.ack(sendFrame(ch, "a1", 0, &litecomv1.ReactionAdded{TargetSeq: msg.GetSeq(), Emoji: "🎉"})); !a.GetDuplicate() {
		t.Fatalf("retried reaction: %v", a)
	}
	root.ack(sendFrame(ch, "d", 0, &litecomv1.MessageDeleted{TargetSeq: msg.GetSeq()}))
	bob.expectError(bob.send(sendFrame(ch, "a7", 0, &litecomv1.ReactionAdded{TargetSeq: msg.GetSeq(), Emoji: ":wave:"})), litecomv1.ErrorCode_ERROR_CODE_NOT_FOUND)
}

func TestMentions(t *testing.T) {
	e := newEnv(t, chat.Config{}, "bob", "carol", "dave")
	root, bob := e.connect("root", 0, false), e.connect("bob", 0, false)
	carol := e.connect("carol", 0, false)
	ch := root.createChannel("general", litecomv1.ChannelKind_CHANNEL_KIND_PUBLIC)
	bob.join(ch)
	carol.join(ch)
	carol.ws.CloseNow() // carol is offline for @here
	root.await("carol offline", func(f *litecomv1.ServerFrame) bool {
		return f.GetPresenceChanged().GetUserId() == e.ids["carol"] && f.GetPresenceChanged().GetPresence() == litecomv1.Presence_PRESENCE_OFFLINE
	})

	// Clients cannot set mentions themselves; the server fills them from the text.
	spoof := &litecomv1.MessagePosted{Text: "hi @Bob and @dave (not a member), mail me@root.example, not \\@carol", Mentions: &litecomv1.Mentions{UserIds: []int64{e.ids["carol"]}}}
	root.ack(sendFrame(ch, "m1", 0, spoof))
	f, _ := bob.await("mention", func(f *litecomv1.ServerFrame) bool { return f.GetEvent().GetEvent().GetMessagePosted() != nil })
	if got := f.GetEvent().GetEvent().GetMessagePosted().GetMentions(); !slices.Equal(got.GetUserIds(), []int64{e.ids["bob"]}) || got.GetChannel() || got.GetHere() {
		t.Fatalf("mentions: %v", got)
	}
	root.ack(sendFrame(ch, "m2", 0, &litecomv1.MessagePosted{Text: "@here standup"}))
	root.ack(sendFrame(ch, "m3", 0, &litecomv1.MessagePosted{Text: "@channel release is out"}))
	root.ack(sendFrame(ch, "m4", 0, &litecomv1.MessagePosted{Text: "@root talking to myself"}))

	// Counts arrive with the memberships on (re)connect: bob has all three, carol missed @here,
	// and root's own @channel and self-mention do not count.
	counts := func(name string) int64 {
		c := e.connect(name, 0, false)
		for _, m := range c.welcome.GetMemberships() {
			if m.GetChannel().GetId() == ch {
				return m.GetMentionCount()
			}
		}
		t.Fatalf("%s is not in the channel", name)
		return 0
	}
	if b, c, r := counts("bob"), counts("carol"), counts("root"); b != 3 || c != 1 || r != 0 {
		t.Fatalf("mention counts bob %d carol %d root %d; want 3, 1, 0", b, c, r)
	}
	// Reading clears them.
	marker := bob.reply(bob.send(&litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_MarkRead{MarkRead: &litecomv1.MarkRead{ChannelId: ch, Seq: 1000}}}))
	if marker.GetReadMarker().GetMentionCount() != 0 {
		t.Fatalf("after reading: %v", marker)
	}
}

func TestNotifyLevel(t *testing.T) {
	e := newEnv(t, chat.Config{})
	phone, laptop := e.connect("root", 0, false), e.connect("root", 0, false)
	ch := phone.createChannel("general", litecomv1.ChannelKind_CHANNEL_KIND_PUBLIC)
	set := &litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_SetNotifyLevel{SetNotifyLevel: &litecomv1.SetNotifyLevel{ChannelId: ch, Level: litecomv1.NotifyLevel_NOTIFY_LEVEL_MENTIONS}}}
	if f := phone.reply(phone.send(set)); f.GetMembership().GetNotifyLevel() != litecomv1.NotifyLevel_NOTIFY_LEVEL_MENTIONS {
		t.Fatalf("reply: %v", f)
	}
	laptop.await("pushed to the other device", func(f *litecomv1.ServerFrame) bool {
		return f.GetMembership().GetNotifyLevel() == litecomv1.NotifyLevel_NOTIFY_LEVEL_MENTIONS
	})
	phone.expectError(phone.send(&litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_SetNotifyLevel{SetNotifyLevel: &litecomv1.SetNotifyLevel{ChannelId: ch}}}), litecomv1.ErrorCode_ERROR_CODE_INVALID)
}

func TestClientsCannotSendIntegrationFields(t *testing.T) {
	e := newEnv(t, chat.Config{})
	root := e.connect("root", 0, false)
	ch := root.createChannel("general", litecomv1.ChannelKind_CHANNEL_KIND_PUBLIC)
	root.expectError(root.send(sendFrame(ch, "x", 0, &litecomv1.MessagePosted{Text: "hi", SenderName: "Not Me"})), litecomv1.ErrorCode_ERROR_CODE_INVALID)
	root.expectError(root.send(sendFrame(ch, "y", 0, &litecomv1.MessagePosted{Text: "hi", Attachments: []*litecomv1.Attachment{{ImageUrl: "http://x"}}})), litecomv1.ErrorCode_ERROR_CODE_INVALID)
}
