package chat_test

import (
	"testing"

	litecomv1 "github.com/dankennedy/litecom/gen/litecom/v1"
	"github.com/dankennedy/litecom/internal/chat"
)

// Clients load the user directory once per connection, so accounts created later must be pushed.
func TestNewAccountsReachConnectedClients(t *testing.T) {
	e := newEnv(t, chat.Config{})
	root := e.connect("root", 0, false)
	admin, err := e.auth.Authenticate(t.Context(), e.tokens["root"])
	if err != nil {
		t.Fatal(err)
	}
	inv, err := e.auth.CreateInvite(t.Context(), admin, "carol@example.com")
	if err != nil {
		t.Fatal(err)
	}
	res := e.http("POST", "/v1/auth/register", "", "application/json",
		[]byte(`{"inviteToken":"`+inv.Token+`","username":"carol","displayName":"Carol","password":"long enough"}`))
	if res.StatusCode != 201 {
		t.Fatalf("register: %d", res.StatusCode)
	}
	root.await("newcomer announced", func(f *litecomv1.ServerFrame) bool { return f.GetUserUpdated().GetUser().GetUsername() == "carol" })

	var created litecomv1.BotTokenResponse
	e.adminPost("/v1/integrations/bots", &litecomv1.CreateBotRequest{Name: "Deploy bot"}, &created, e.tokens["root"])
	root.await("bot announced", func(f *litecomv1.ServerFrame) bool {
		return f.GetUserUpdated().GetUser().GetDisplayName() == "Deploy bot"
	})
}
