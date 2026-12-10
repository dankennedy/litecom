package chat_test

import (
	"testing"

	litecomv1 "github.com/dankennedy/litecom/gen/litecom/v1"
	"github.com/dankennedy/litecom/internal/chat"
)

func TestPins(t *testing.T) {
	e := newEnv(t, chat.Config{}, "bob")
	root, bob := e.connect("root", 0, false), e.connect("bob", 0, false)
	ch := root.createChannel("general", litecomv1.ChannelKind_CHANNEL_KIND_PUBLIC)
	bob.join(ch)
	msg := root.post(ch, "m", "release checklist v1")
	root.ack(sendFrame(ch, "e", 0, &litecomv1.MessageEdited{TargetSeq: msg.GetSeq(), Text: "release checklist v2"}))

	pin := func(c *client, id string, on bool) uint64 {
		s := &litecomv1.Send{ChannelId: ch, ClientMsgId: id}
		if on {
			s.Body = &litecomv1.Send_MessagePinned{MessagePinned: &litecomv1.MessagePinned{TargetSeq: msg.GetSeq()}}
		} else {
			s.Body = &litecomv1.Send_MessageUnpinned{MessageUnpinned: &litecomv1.MessageUnpinned{TargetSeq: msg.GetSeq()}}
		}
		return c.send(&litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_Send{Send: s}})
	}
	if f := bob.reply(pin(bob, "p1", true)); f.GetSendAck() == nil {
		t.Fatalf("any member can pin: %v", f)
	}
	root.expectError(pin(root, "p2", true), litecomv1.ErrorCode_ERROR_CODE_INVALID)
	list := func() []*litecomv1.Pin {
		return root.reply(root.send(&litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_ListPins{ListPins: &litecomv1.ListPins{ChannelId: ch}}})).GetPinList().GetPins()
	}
	if pins := list(); len(pins) != 1 || pins[0].GetMessage().GetMessagePosted().GetText() != "release checklist v2" || pins[0].GetPinnedBy() != e.ids["bob"] {
		t.Fatalf("pins show the current text and who pinned: %v", pins)
	}
	root.ack(sendFrame(ch, "d", 0, &litecomv1.MessageDeleted{TargetSeq: msg.GetSeq()}))
	if pins := list(); len(pins) != 0 {
		t.Fatalf("a deleted message stays pinned: %v", pins)
	}
	root.expectError(pin(root, "p3", false), litecomv1.ErrorCode_ERROR_CODE_NOT_FOUND)
}

func TestThreadFollowAndUnread(t *testing.T) {
	e := newEnv(t, chat.Config{}, "bob", "carol")
	root, bob, carol := e.connect("root", 0, false), e.connect("bob", 0, false), e.connect("carol", 0, false)
	ch := root.createChannel("general", litecomv1.ChannelKind_CHANNEL_KIND_PUBLIC)
	bob.join(ch)
	carol.join(ch)
	top := root.post(ch, "top", "who can review?")
	threads := func(c *client) []*litecomv1.ThreadSummary {
		return c.reply(c.send(&litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_ListThreads{ListThreads: &litecomv1.ListThreads{}}})).GetThreadList().GetThreads()
	}
	if got := threads(root); len(got) != 0 {
		t.Fatalf("a thread without replies is listed: %v", got)
	}
	r1 := bob.ack(sendFrame(ch, "r1", top.GetSeq(), &litecomv1.MessagePosted{Text: "me, and @carol too"}))
	bob.ack(sendFrame(ch, "r2", top.GetSeq(), &litecomv1.MessagePosted{Text: "starting now"}))

	// The starter, the replier and the mentioned all follow; the replier has read their own replies.
	if got := threads(root); len(got) != 1 || got[0].GetUnreadCount() != 2 || got[0].GetReplyCount() != 2 || got[0].GetRoot().GetSeq() != top.GetSeq() {
		t.Fatalf("root's threads: %v", got)
	}
	if got := threads(bob); len(got) != 1 || got[0].GetUnreadCount() != 0 {
		t.Fatalf("bob's threads: %v", got)
	}
	if got := threads(carol); len(got) != 1 || got[0].GetUnreadCount() != 2 {
		t.Fatalf("carol was mentioned, so follows: %v", got)
	}

	root.reply(root.send(&litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_MarkThreadRead{MarkThreadRead: &litecomv1.MarkThreadRead{ChannelId: ch, RootSeq: top.GetSeq(), Seq: r1.GetSeq()}}}))
	if got := threads(root); got[0].GetUnreadCount() != 1 {
		t.Fatalf("after reading the first reply: %v", got)
	}
	carol.reply(carol.send(&litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_SetThreadFollow{SetThreadFollow: &litecomv1.SetThreadFollow{ChannelId: ch, RootSeq: top.GetSeq(), Follow: false}}}))
	bob.ack(sendFrame(ch, "r3", top.GetSeq(), &litecomv1.MessagePosted{Text: "@carol done"}))
	if got := threads(carol); len(got) != 0 {
		t.Fatalf("unfollowing should stick even when mentioned again: %v", got)
	}
}
