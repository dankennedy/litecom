package chat_test

import (
	"testing"
	"time"

	litecomv1 "github.com/dankennedy/litecom/gen/litecom/v1"
	"github.com/dankennedy/litecom/internal/chat"
)

func TestTyping(t *testing.T) {
	e := newEnv(t, chat.Config{}, "bob")
	root, bob := e.connect("root", 0, false), e.connect("bob", 0, false)
	ch := root.createChannel("general", litecomv1.ChannelKind_CHANNEL_KIND_PUBLIC)
	bob.join(ch)
	typing := &litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_SetTyping{SetTyping: &litecomv1.SetTyping{ChannelId: ch}}}
	root.send(typing)
	root.send(typing) // within two seconds: dropped
	f, _ := bob.await("typing", func(f *litecomv1.ServerFrame) bool { return f.GetTypingChanged() != nil })
	if f.GetTypingChanged().GetUserId() != e.ids["root"] {
		t.Fatalf("typing: %v", f)
	}
	root.send(&litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_Ping{Ping: &litecomv1.Ping{}}})
	_, skipped := root.await("pong", func(f *litecomv1.ServerFrame) bool { return f.GetPong() != nil })
	for _, f := range skipped {
		if f.GetTypingChanged() != nil {
			t.Fatal("the typist was told about their own typing")
		}
	}
	bob.post(ch, "m", "marker")
	_, skipped = bob.await("marker", isMessage("marker"))
	for _, f := range skipped {
		if f.GetTypingChanged() != nil {
			t.Fatal("a second typing report within two seconds was not dropped")
		}
	}
}

func TestCustomStatus(t *testing.T) {
	e := newEnv(t, chat.Config{StatusSweep: 20 * time.Millisecond}, "bob")
	root, bob := e.connect("root", 0, false), e.connect("bob", 0, false)
	set := &litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_UpdateProfile{UpdateProfile: &litecomv1.UpdateProfile{
		SetStatus: true, StatusEmoji: "🌴", StatusText: "On holiday", StatusExpiresUnixMs: time.Now().Add(300 * time.Millisecond).UnixMilli(),
	}}}
	if f := root.reply(root.send(set)); f.GetOk() == nil {
		t.Fatalf("set status: %v", f)
	}
	bob.await("status set", func(f *litecomv1.ServerFrame) bool {
		return f.GetUserUpdated().GetUser().GetStatusText() == "On holiday"
	})
	bob.await("status expired", func(f *litecomv1.ServerFrame) bool {
		u := f.GetUserUpdated().GetUser()
		return u != nil && u.GetId() == e.ids["root"] && u.GetStatusText() == "" && u.GetStatusEmoji() == ""
	})
	root.expectError(root.send(&litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_UpdateProfile{UpdateProfile: &litecomv1.UpdateProfile{SetStatus: true, StatusEmoji: "not an emoji"}}}), litecomv1.ErrorCode_ERROR_CODE_INVALID)
	root.expectError(root.send(&litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_UpdateProfile{UpdateProfile: &litecomv1.UpdateProfile{}}}), litecomv1.ErrorCode_ERROR_CODE_INVALID)
}

func TestAlsoInChannelIsForReplies(t *testing.T) {
	e := newEnv(t, chat.Config{})
	root := e.connect("root", 0, false)
	ch := root.createChannel("general", litecomv1.ChannelKind_CHANNEL_KIND_PUBLIC)
	root.expectError(root.send(sendFrame(ch, "a", 0, &litecomv1.MessagePosted{Text: "x", AlsoInChannel: true})), litecomv1.ErrorCode_ERROR_CODE_INVALID)
	top := root.post(ch, "top", "root message")
	if a := root.ack(sendFrame(ch, "b", top.GetSeq(), &litecomv1.MessagePosted{Text: "broadcast reply", AlsoInChannel: true})); a.GetSeq() == 0 {
		t.Fatal("reply not stored")
	}
	f, _ := root.await("reply", isMessage("broadcast reply"))
	if !f.GetEvent().GetEvent().GetMessagePosted().GetAlsoInChannel() {
		t.Fatal("also_in_channel lost")
	}
}
