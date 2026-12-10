package chat_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"google.golang.org/protobuf/proto"

	litecomv1 "github.com/dankennedy/litecom/gen/litecom/v1"
	"github.com/dankennedy/litecom/internal/chat"
)

func TestBotAccounts(t *testing.T) {
	e := newEnv(t, chat.Config{}, "bob")
	var created litecomv1.BotTokenResponse
	if status := e.adminPost("/v1/integrations/bots", &litecomv1.CreateBotRequest{Name: "Build bot"}, &created, e.tokens["bob"]); status != 403 {
		t.Fatalf("member creating a bot: %d", status)
	}
	if status := e.adminPost("/v1/integrations/bots", &litecomv1.CreateBotRequest{Name: "Build bot"}, &created, e.tokens["root"]); status != 201 || created.GetToken() == "" {
		t.Fatalf("create bot: %d %v", status, &created)
	}
	root := e.connect("root", 0, false)
	ch := root.createChannel("builds", litecomv1.ChannelKind_CHANNEL_KIND_PUBLIC)

	// The bot uses the same protocol as a person.
	bot, err := e.dial(created.GetToken(), 0, false)
	if err != nil {
		t.Fatal(err)
	}
	if bot.welcome.GetUser().GetRole() != litecomv1.UserRole_USER_ROLE_BOT {
		t.Fatalf("bot welcome: %v", bot.welcome.GetUser())
	}
	bot.join(ch)
	bot.post(ch, "b1", "build 42 passed")
	f, _ := root.await("bot message", isMessage("build 42 passed"))
	if f.GetEvent().GetEvent().GetAuthorId() != created.GetBot().GetId() {
		t.Fatal("wrong author")
	}
	// Bots cannot sign in with a password.
	res := e.http("POST", "/v1/auth/login", "", "application/json", []byte(`{"username":"`+created.GetBot().GetUsername()+`","password":"anything long"}`))
	if res.StatusCode != 401 {
		t.Fatalf("bot password login: %d", res.StatusCode)
	}

	// Replacing the token disconnects the old one and refuses it.
	var replaced litecomv1.BotTokenResponse
	res = e.http("POST", "/v1/integrations/bots/"+itoa(created.GetBot().GetId())+"/token", e.tokens["root"], "", nil)
	raw, _ := io.ReadAll(res.Body)
	if res.StatusCode != 200 || proto.Unmarshal(raw, &replaced) != nil || replaced.GetToken() == created.GetToken() {
		t.Fatalf("reissue: %d", res.StatusCode)
	}
	if err := <-bot.closed; err == nil {
		t.Fatal("old connection not closed")
	}
	if _, err := e.dial(created.GetToken(), 0, false); err == nil {
		t.Fatal("old token still works")
	}
	if _, err := e.dial(replaced.GetToken(), 0, false); err != nil {
		t.Fatalf("new token: %v", err)
	}
	if res := e.http("DELETE", "/v1/integrations/bots/"+itoa(created.GetBot().GetId())+"/token", e.tokens["root"], "", nil); res.StatusCode != 204 {
		t.Fatalf("revoke: %d", res.StatusCode)
	}
	if _, err := e.dial(replaced.GetToken(), 0, false); err == nil {
		t.Fatal("revoked token still works")
	}
}

func TestResponseURL(t *testing.T) {
	var responseURL atomic.Value
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		form, _ := url.ParseQuery(string(body))
		responseURL.Store(form.Get("response_url"))
		w.WriteHeader(200) // answers later, through the response URL
	}))
	defer receiver.Close()
	e := newEnv(t, chat.Config{PublicURL: "https://chat.example.com"})
	var created litecomv1.CreateCommandResponse
	e.adminPost("/v1/integrations/commands", &litecomv1.CreateCommandRequest{Name: "slow", Url: receiver.URL}, &created, e.tokens["root"])
	root := e.connect("root", 0, false)
	ch := root.createChannel("general", litecomv1.ChannelKind_CHANNEL_KIND_PUBLIC)
	if f := root.reply(root.send(command(ch, "s1", "/slow job"))); f.GetOk() == nil {
		t.Fatalf("command: %v", f)
	}
	path, ok := strings.CutPrefix(responseURL.Load().(string), "https://chat.example.com")
	if !ok {
		t.Fatalf("response_url %q", responseURL.Load())
	}
	post := func(body string) int {
		res := e.http("POST", path, "", "application/json", []byte(body))
		return res.StatusCode
	}
	if status := post(`{"response_type":"in_channel","text":"job finished"}`); status != 200 {
		t.Fatalf("in_channel follow-up: %d", status)
	}
	f, _ := root.await("follow-up", isMessage("job finished"))
	if f.GetEvent().GetEvent().GetAuthorId() != e.ids["root"] {
		t.Fatal("follow-up should post as the user who ran the command")
	}
	if status := post(`{"text":"only for you"}`); status != 200 {
		t.Fatalf("ephemeral follow-up: %d", status)
	}
	root.await("ephemeral", func(f *litecomv1.ServerFrame) bool { return f.GetEphemeral().GetText() == "only for you" })
	for range 3 {
		post(`{"text":"more"}`)
	}
	if status := post(`{"text":"one too many"}`); status != 404 {
		t.Fatalf("sixth use: %d", status)
	}
	if status := e.http("POST", "/hooks/response/unknown", "", "application/json", []byte(`{"text":"x"}`)).StatusCode; status != 404 {
		t.Fatalf("unknown token: %d", status)
	}
}
