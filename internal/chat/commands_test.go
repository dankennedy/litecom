package chat_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	litecomv1 "github.com/dankennedy/litecom/gen/litecom/v1"
	"github.com/dankennedy/litecom/internal/chat"
	"github.com/dankennedy/litecom/internal/signing"
)

func command(ch int64, id, text string) *litecomv1.ClientFrame {
	return &litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_RunCommand{RunCommand: &litecomv1.RunCommand{ChannelId: ch, ClientMsgId: id, Text: text}}}
}

func TestBuiltinCommands(t *testing.T) {
	e := newEnv(t, chat.Config{}, "bob")
	root, bob := e.connect("root", 0, false), e.connect("bob", 0, false)
	ch := root.createChannel("general", litecomv1.ChannelKind_CHANNEL_KIND_PUBLIC)

	if f := root.reply(root.send(command(ch, "", "/help"))); !strings.Contains(f.GetEphemeral().GetText(), "/giphy <search>") {
		t.Fatalf("/help: %v", f)
	}
	me := root.reply(root.send(command(ch, "me-1", "/me waves")))
	if me.GetSendAck() == nil {
		t.Fatalf("/me: %v", me)
	}
	ev, _ := root.await("action message", isMessage("waves"))
	if !ev.GetEvent().GetEvent().GetMessagePosted().GetAction() {
		t.Fatal("/me did not post an action")
	}
	if again := root.reply(root.send(command(ch, "me-1", "/me waves"))); !again.GetSendAck().GetDuplicate() {
		t.Fatalf("retried /me: %v", again)
	}
	if f := root.reply(root.send(command(ch, "", "/topic Release planning"))); f.GetOk() == nil {
		t.Fatalf("/topic: %v", f)
	}
	if f := root.reply(root.send(command(ch, "", "/invite @bob"))); f.GetOk() == nil {
		t.Fatalf("/invite: %v", f)
	}
	bob.await("bob invited", func(f *litecomv1.ServerFrame) bool { return f.GetMembership().GetChannel().GetId() == ch })
	if f := bob.reply(bob.send(command(ch, "", "/mute"))); f.GetMembership().GetNotifyLevel() != litecomv1.NotifyLevel_NOTIFY_LEVEL_NONE {
		t.Fatalf("/mute: %v", f)
	}
	if f := bob.reply(bob.send(command(ch, "", "/leave"))); f.GetMembershipRemoved() == nil {
		t.Fatalf("/leave: %v", f)
	}
	root.expectError(root.send(command(ch, "", "/nope")), litecomv1.ErrorCode_ERROR_CODE_INVALID)
	root.expectError(root.send(command(ch, "x", "/me")), litecomv1.ErrorCode_ERROR_CODE_INVALID)
	root.expectError(root.send(command(ch, "", "not a command")), litecomv1.ErrorCode_ERROR_CODE_INVALID)
}

func TestGiphy(t *testing.T) {
	var status atomic.Int32
	status.Store(200)
	giphy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("api_key") != "key" || r.URL.Query().Get("rating") != "g" {
			t.Errorf("giphy request %v", r.URL)
		}
		w.WriteHeader(int(status.Load()))
		io.WriteString(w, `{"data":[{"url":"https://giphy.com/gifs/cat","title":"Cat GIF","images":{"fixed_height":{"url":"https://media.giphy.com/cat.gif"}}}]}`)
	}))
	defer giphy.Close()

	off := newEnv(t, chat.Config{})
	c := off.connect("root", 0, false)
	ch := c.createChannel("general", litecomv1.ChannelKind_CHANNEL_KIND_PUBLIC)
	if f := c.reply(c.send(command(ch, "g0", "/giphy cats"))); !strings.Contains(f.GetEphemeral().GetText(), "not set up") {
		t.Fatalf("/giphy without a key: %v", f)
	}

	e := newEnv(t, chat.Config{GiphyAPIKey: "key", GiphyBaseURL: giphy.URL})
	root := e.connect("root", 0, false)
	ch = root.createChannel("general", litecomv1.ChannelKind_CHANNEL_KIND_PUBLIC)
	if f := root.reply(root.send(command(ch, "g1", "/giphy cats"))); f.GetSendAck() == nil {
		t.Fatalf("/giphy: %v", f)
	}
	ev, _ := root.await("gif", func(f *litecomv1.ServerFrame) bool {
		return len(f.GetEvent().GetEvent().GetMessagePosted().GetAttachments()) > 0
	})
	if a := ev.GetEvent().GetEvent().GetMessagePosted().GetAttachments()[0]; a.GetImageUrl() != "https://media.giphy.com/cat.gif" {
		t.Fatalf("attachment: %v", a)
	}
	status.Store(500)
	if f := root.reply(root.send(command(ch, "g2", "/giphy dogs"))); !strings.Contains(f.GetEphemeral().GetText(), "HTTP 500") {
		t.Fatalf("/giphy with Giphy failing: %v", f)
	}
}

func TestExtensionCommands(t *testing.T) {
	var secret atomic.Value
	var calls atomic.Int32
	var mode atomic.Value
	mode.Store("in_channel")
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		body, _ := io.ReadAll(r.Body)
		if s, _ := secret.Load().(string); !signing.Verify(r.Header, s, body, time.Now()) {
			t.Error("extension request signature did not verify")
		}
		form, _ := url.ParseQuery(string(body))
		if form.Get("command") != "/deploy" || form.Get("text") != "prod" || form.Get("user_name") != "root" || form.Get("channel_name") != "general" {
			t.Errorf("form: %v", form)
		}
		switch mode.Load() {
		case "fail":
			w.WriteHeader(500)
		case "ephemeral":
			io.WriteString(w, `{"text":"only you can see this"}`)
		default:
			io.WriteString(w, `{"response_type":"in_channel","text":"Deploying prod","attachments":[{"title":"Build 42","title_link":"https://ci.example/42","color":"#36a64f"}]}`)
		}
	}))
	defer receiver.Close()

	e := newEnv(t, chat.Config{}, "bob")
	create := func(token, name string) (int, *litecomv1.CreateCommandResponse) {
		body, _ := proto.Marshal(&litecomv1.CreateCommandRequest{Name: name, Url: receiver.URL, Description: "Deploy an environment"})
		res := e.http("POST", "/v1/integrations/commands", token, "application/x-protobuf", body)
		raw, _ := io.ReadAll(res.Body)
		var out litecomv1.CreateCommandResponse
		proto.Unmarshal(raw, &out)
		return res.StatusCode, &out
	}
	if status, _ := create(e.tokens["bob"], "deploy"); status != 403 {
		t.Fatalf("member creating a command: %d", status)
	}
	if status, _ := create(e.tokens["root"], "giphy"); status != 409 {
		t.Fatalf("shadowing a built-in: %d", status)
	}
	status, created := create(e.tokens["root"], "/Deploy")
	if status != 201 || created.GetCommand().GetName() != "deploy" || created.GetSigningSecret() == "" {
		t.Fatalf("create: %d %v", status, created)
	}
	secret.Store(created.GetSigningSecret())

	root := e.connect("root", 0, false)
	ch := root.createChannel("general", litecomv1.ChannelKind_CHANNEL_KIND_PUBLIC)
	list := root.reply(root.send(&litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_ListCommands{ListCommands: &litecomv1.ListCommands{}}}))
	found := false
	for _, c := range list.GetCommandList().GetCommands() {
		found = found || c.GetName() == "deploy"
	}
	if !found {
		t.Fatalf("command list: %v", list)
	}

	if f := root.reply(root.send(command(ch, "d1", "/deploy prod"))); f.GetSendAck() == nil {
		t.Fatalf("in_channel response: %v", f)
	}
	ev, _ := root.await("posted response", isMessage("Deploying prod"))
	if a := ev.GetEvent().GetEvent().GetMessagePosted().GetAttachments(); len(a) != 1 || a[0].GetTitleUrl() != "https://ci.example/42" {
		t.Fatalf("attachments: %v", a)
	}
	// A retry returns the stored result and does not call the extension again.
	if f := root.reply(root.send(command(ch, "d1", "/deploy prod"))); !f.GetSendAck().GetDuplicate() || calls.Load() != 1 {
		t.Fatalf("retry: %v, %d calls", f, calls.Load())
	}
	mode.Store("ephemeral")
	if f := root.reply(root.send(command(ch, "d2", "/deploy prod"))); f.GetEphemeral().GetText() != "only you can see this" {
		t.Fatalf("ephemeral response: %v", f)
	}
	mode.Store("fail")
	if f := root.reply(root.send(command(ch, "d3", "/deploy prod"))); !strings.Contains(f.GetEphemeral().GetText(), "HTTP 500") {
		t.Fatalf("failing extension: %v", f)
	}

	if res := e.http("DELETE", "/v1/integrations/commands/"+itoa(created.GetCommand().GetId()), e.tokens["root"], "", nil); res.StatusCode != 204 {
		t.Fatalf("delete: %d", res.StatusCode)
	}
	root.expectError(root.send(command(ch, "d4", "/deploy prod")), litecomv1.ErrorCode_ERROR_CODE_INVALID)
}
