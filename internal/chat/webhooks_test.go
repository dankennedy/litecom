package chat_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	litecomv1 "github.com/dankennedy/litecom/gen/litecom/v1"
	"github.com/dankennedy/litecom/internal/chat"
	"github.com/dankennedy/litecom/internal/signing"
)

func (e *env) adminPost(path string, req, resp proto.Message, token string) int {
	e.t.Helper()
	body, _ := proto.Marshal(req)
	res := e.http("POST", path, token, "application/x-protobuf", body)
	raw, _ := io.ReadAll(res.Body)
	if res.StatusCode < 300 {
		if err := proto.Unmarshal(raw, resp); err != nil {
			e.t.Fatal(err)
		}
	}
	return res.StatusCode
}

func (e *env) hook(path, contentType, idempotencyKey, body string) int {
	e.t.Helper()
	r, _ := http.NewRequest("POST", e.httpURL+path, strings.NewReader(body))
	r.Header.Set("Content-Type", contentType)
	if idempotencyKey != "" {
		r.Header.Set("Idempotency-Key", idempotencyKey)
	}
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		e.t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}

func TestIncomingWebhook(t *testing.T) {
	e := newEnv(t, chat.Config{PublicURL: "https://chat.example.com"}, "bob")
	root := e.connect("root", 0, false)
	ch := root.createChannel("alerts", litecomv1.ChannelKind_CHANNEL_KIND_PUBLIC)

	var created litecomv1.CreateIncomingWebhookResponse
	if status := e.adminPost("/v1/integrations/incoming", &litecomv1.CreateIncomingWebhookRequest{Name: "CI", ChannelId: ch}, &created, e.tokens["bob"]); status != 403 {
		t.Fatalf("member creating a webhook: %d", status)
	}
	if status := e.adminPost("/v1/integrations/incoming", &litecomv1.CreateIncomingWebhookRequest{Name: "CI", ChannelId: ch}, &created, e.tokens["root"]); status != 201 {
		t.Fatalf("create: %d", status)
	}
	path, ok := strings.CutPrefix(created.GetUrl(), "https://chat.example.com")
	if !ok || !strings.HasPrefix(path, "/hooks/") {
		t.Fatalf("webhook URL %q", created.GetUrl())
	}
	root.await("the bot joins", func(f *litecomv1.ServerFrame) bool {
		return f.GetEvent().GetEvent().GetMemberJoined().GetUserId() == created.GetWebhook().GetBotUserId()
	})

	payload := `{"text":"Build *passed*","username":"Jenkins","attachments":[{"title":"Build 7","title_link":"https://ci.example/7"}]}`
	for range 2 {
		if status := e.hook(path, "application/json", "build-7", payload); status != 200 {
			t.Fatalf("post: %d", status)
		}
	}
	f, _ := root.await("hook message", isMessage("Build *passed*"))
	ev := f.GetEvent().GetEvent()
	if ev.GetAuthorId() != created.GetWebhook().GetBotUserId() || ev.GetMessagePosted().GetSenderName() != "Jenkins" || len(ev.GetMessagePosted().GetAttachments()) != 1 {
		t.Fatalf("event: %v", ev)
	}
	if status := e.hook(path, "application/x-www-form-urlencoded", "", "payload="+`{"text":"from a form"}`); status != 200 {
		t.Fatalf("form post: %d", status)
	}
	_, skipped := root.await("form message", isMessage("from a form"))
	for _, f := range skipped {
		if isMessage("Build *passed*")(f) {
			t.Fatal("the retried post with the same Idempotency-Key was stored twice")
		}
	}
	if status := e.hook("/hooks/wrong", "application/json", "", payload); status != 404 {
		t.Fatalf("bad token: %d", status)
	}
	if status := e.hook(path, "application/json", "", `{"text":""}`); status != 400 {
		t.Fatalf("empty message: %d", status)
	}
	limited := false
	for range 15 {
		if e.hook(path, "application/json", "", `{"text":"flood"}`) == http.StatusTooManyRequests {
			limited = true
			break
		}
	}
	if !limited {
		t.Fatal("incoming posts were never rate limited")
	}
}

func TestOutgoingWebhook(t *testing.T) {
	var (
		mu         sync.Mutex
		deliveries []map[string]any
		fails      atomic.Int32
		secret     atomic.Value
	)
	fails.Store(1)
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if !signing.Verify(r.Header, secret.Load().(string), body, time.Now()) || r.Header.Get(chat.HeaderDeliveryID) == "" {
			t.Error("delivery not signed or missing its id")
		}
		var p map[string]any
		json.Unmarshal(body, &p)
		mu.Lock()
		deliveries = append(deliveries, p)
		mu.Unlock()
		if fails.Add(-1) >= 0 {
			w.WriteHeader(503)
			return
		}
		io.WriteString(w, `{"text":"on it"}`)
	}))
	defer receiver.Close()

	e := newEnv(t, chat.Config{OutboxPoll: 10 * time.Millisecond, OutboxBaseDelay: 10 * time.Millisecond}, "bob")
	root := e.connect("root", 0, false)
	ch := root.createChannel("ops", litecomv1.ChannelKind_CHANNEL_KIND_PUBLIC)
	var created litecomv1.CreateOutgoingWebhookResponse
	req := &litecomv1.CreateOutgoingWebhookRequest{Name: "Deployer", ChannelId: ch, TriggerWords: []string{"!Deploy"}, Url: receiver.URL}
	if status := e.adminPost("/v1/integrations/outgoing", req, &created, e.tokens["root"]); status != 201 {
		t.Fatalf("create: %d", status)
	}
	secret.Store(created.GetSigningSecret())

	root.post(ch, "m1", "just chatting")
	root.post(ch, "m2", "!deploy prod")
	reply, _ := root.await("the bot's reply", isMessage("on it"))
	if reply.GetEvent().GetEvent().GetAuthorId() != created.GetWebhook().GetBotUserId() {
		t.Fatalf("reply author: %v", reply.GetEvent().GetEvent())
	}
	// Give any wrongful extra deliveries (the non-matching message, the bot's own reply) time to happen.
	time.Sleep(200 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if len(deliveries) != 2 {
		t.Fatalf("%d deliveries, want 2 (one failed attempt and its retry): %v", len(deliveries), deliveries)
	}
	if d := deliveries[1]; d["text"] != "!deploy prod" || d["trigger_word"] != "!deploy" || d["user_name"] != "root" || d["channel_name"] != "ops" || d["delivery_id"] != deliveries[0]["delivery_id"] {
		t.Fatalf("delivery: %v", d)
	}
}
