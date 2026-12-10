package chat_test

import (
	"testing"
	"time"

	litecomv1 "github.com/dankennedy/litecom/gen/litecom/v1"
	"github.com/dankennedy/litecom/internal/chat"
)

func TestRetention(t *testing.T) {
	e := newEnv(t, chat.Config{}, "bob")
	root, bob := e.connect("root", 0, false), e.connect("bob", 0, false)
	ch := root.createChannel("general", litecomv1.ChannelKind_CHANNEL_KIND_PUBLIC)
	keep := root.createChannel("archive", litecomv1.ChannelKind_CHANNEL_KIND_PUBLIC)
	bob.join(ch)
	set := func(c *client, days int32) uint64 {
		return c.send(&litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_SetRetention{SetRetention: &litecomv1.SetRetention{ChannelId: ch, Days: days}}})
	}
	bob.expectError(set(bob, 30), litecomv1.ErrorCode_ERROR_CODE_FORBIDDEN)
	root.expectError(set(root, -1), litecomv1.ErrorCode_ERROR_CODE_INVALID)
	if f := root.reply(set(root, 1)); f.GetOk() == nil {
		t.Fatalf("set retention: %v", f)
	}
	bob.await("members learn the retention", func(f *litecomv1.ServerFrame) bool { return f.GetMembership().GetChannel().GetRetentionDays() == 1 })
	root.expectError(root.send(sendFrame(ch, "x", 0, &litecomv1.MessagePosted{Text: "hi", Expired: true})), litecomv1.ErrorCode_ERROR_CODE_INVALID)

	old := root.post(ch, "old", "quarterly numbers")
	root.ack(sendFrame(ch, "edit", 0, &litecomv1.MessageEdited{TargetSeq: old.GetSeq(), Text: "quarterly numbers, revised"}))
	root.post(keep, "kept", "kept forever")

	// Two days on, the one-day channel's messages expire; the other channel keeps everything.
	if err := e.chat.ExpireOldMessages(t.Context(), time.Now().Add(48*time.Hour)); err != nil {
		t.Fatal(err)
	}
	f := bob.reply(bob.send(&litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_FetchEvents{FetchEvents: &litecomv1.FetchEvents{ChannelId: ch}}}))
	for _, ev := range f.GetEventBatch().GetEvents() {
		if mp := ev.GetMessagePosted(); mp != nil && (!mp.GetExpired() || mp.GetText() != "") {
			t.Fatalf("message not expired: %v", ev)
		}
		if me := ev.GetMessageEdited(); me != nil && me.GetText() != "" {
			t.Fatalf("edit text kept: %v", ev)
		}
	}
	if hits := root.search("quarterly").GetSearchResults().GetHits(); len(hits) != 0 {
		t.Fatalf("expired message still searchable: %v", hits)
	}
	if hits := root.search("forever").GetSearchResults().GetHits(); len(hits) != 1 {
		t.Fatalf("the default (keep everything) applies to other channels: %v", hits)
	}
	root.expectError(root.send(sendFrame(ch, "edit2", 0, &litecomv1.MessageEdited{TargetSeq: old.GetSeq(), Text: "again"})), litecomv1.ErrorCode_ERROR_CODE_NOT_FOUND)
	// A second run finds nothing new and does not fail.
	if err := e.chat.ExpireOldMessages(t.Context(), time.Now().Add(48*time.Hour)); err != nil {
		t.Fatal(err)
	}
}
