package chat_test

import (
	"testing"

	litecomv1 "github.com/dankennedy/litecom/gen/litecom/v1"
	"github.com/dankennedy/litecom/internal/chat"
)

func defaultMembership(w *litecomv1.Welcome) *litecomv1.Membership {
	for _, m := range w.GetMemberships() {
		if m.GetChannel().GetIsDefault() {
			return m
		}
	}
	return nil
}

func TestDefaultChannel(t *testing.T) {
	e := newEnv(t, chat.Config{DefaultChannel: "general"}, "bob")
	root, bob := e.connect("root", 0, false), e.connect("bob", 0, false)
	general := defaultMembership(bob.welcome)
	if general == nil || general.GetChannel().GetName() != "general" || defaultMembership(root.welcome) == nil {
		t.Fatalf("existing accounts not in #general: %v", bob.welcome.GetMemberships())
	}
	ch := general.GetChannel().GetId()

	bob.expectError(bob.send(&litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_LeaveChannel{LeaveChannel: &litecomv1.LeaveChannel{ChannelId: ch}}}),
		litecomv1.ErrorCode_ERROR_CODE_INVALID)

	// A newcomer is added when they register, and members see them join.
	admin, err := e.auth.Authenticate(t.Context(), e.tokens["root"])
	if err != nil {
		t.Fatal(err)
	}
	inv, err := e.auth.CreateInvite(t.Context(), admin, "carol@example.com")
	if err != nil {
		t.Fatal(err)
	}
	res := e.http("POST", "/v1/auth/register", "", "application/json",
		[]byte(`{"inviteToken":"`+inv.Token+`","username":"carol","password":"long enough"}`))
	if res.StatusCode != 201 {
		t.Fatalf("register: %d", res.StatusCode)
	}
	bob.await("carol joins #general", func(f *litecomv1.ServerFrame) bool {
		return f.GetEvent().GetEvent().GetChannelId() == ch && f.GetEvent().GetEvent().GetMemberJoined() != nil
	})

	// Bots are not added.
	var bot litecomv1.BotTokenResponse
	e.adminPost("/v1/integrations/bots", &litecomv1.CreateBotRequest{Name: "CI"}, &bot, e.tokens["root"])
	b, err := e.dial(bot.GetToken(), 0, false)
	if err != nil {
		t.Fatal(err)
	}
	if defaultMembership(b.welcome) != nil {
		t.Fatal("bot was added to #general")
	}
}
