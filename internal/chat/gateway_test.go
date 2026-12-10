package chat_test

import (
	"context"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	litecomv1 "github.com/dankennedy/litecom/gen/litecom/v1"
	"github.com/dankennedy/litecom/internal/auth"
	"github.com/dankennedy/litecom/internal/blob"
	"github.com/dankennedy/litecom/internal/chat"
	"github.com/dankennedy/litecom/internal/server"
	"github.com/dankennedy/litecom/internal/store/sqlite"
)

type env struct {
	t       *testing.T
	url     string
	httpURL string
	auth    *auth.Service
	chat    *chat.Service
	store   *sqlite.Store
	tokens  map[string]string
	ids     map[string]int64
}

// newEnv starts a server with an admin "root" and members for each extra name.
func newEnv(t *testing.T, cfg chat.Config, names ...string) *env {
	t.Helper()
	st, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "litecom.db"))
	if err != nil {
		t.Fatal(err)
	}
	a := auth.New(st, auth.Config{PublicURL: "http://test"})
	setup, _ := a.PrepareSetup(t.Context())
	root, err := a.Setup(t.Context(), &litecomv1.SetupRequest{SetupToken: setup, Username: "root", Password: "long enough"})
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, auth: a, store: st, tokens: map[string]string{"root": root.Token}, ids: map[string]int64{"root": root.User.ID}}
	for _, name := range names {
		inv, err := a.CreateInvite(t.Context(), root.User, name+"@example.com")
		if err != nil {
			t.Fatal(err)
		}
		res, err := a.Register(t.Context(), &litecomv1.RegisterRequest{InviteToken: inv.Token, Username: name, Password: "long enough"})
		if err != nil {
			t.Fatal(err)
		}
		e.tokens[name], e.ids[name] = res.Token, res.User.ID
	}
	if cfg.PresenceGrace == 0 {
		cfg.PresenceGrace = 20 * time.Millisecond
	}
	blobs, err := blob.NewDir(filepath.Join(t.TempDir(), "blobs"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Blobs == nil {
		cfg.Blobs = blobs
	}
	e.chat, err = chat.New(t.Context(), st, a, cfg)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(server.New(server.Deps{Store: st, Auth: a, Chat: e.chat, Blobs: cfg.Blobs}).Handler())
	e.url = "ws" + strings.TrimPrefix(srv.URL, "http") + "/v1/ws"
	e.httpURL = srv.URL
	t.Cleanup(func() {
		e.chat.Close()
		srv.Close()
		st.Close()
	})
	return e
}

type client struct {
	t       *testing.T
	ws      *websocket.Conn
	json    bool
	welcome *litecomv1.Welcome
	frames  chan *litecomv1.ServerFrame
	closed  chan error
	mu      sync.Mutex
	nextID  uint64
}

func (e *env) connect(name string, resumeAfter int64, json bool) *client {
	e.t.Helper()
	c, err := e.dial(e.tokens[name], resumeAfter, json)
	if err != nil {
		e.t.Fatalf("connect %s: %v", name, err)
	}
	return c
}

func (e *env) dial(token string, resumeAfter int64, json bool) (*client, error) {
	sub := chat.SubprotocolProto
	if json {
		sub = chat.SubprotocolJSON
	}
	ws, _, err := websocket.Dial(e.t.Context(), e.url, &websocket.DialOptions{Subprotocols: []string{sub}})
	if err != nil {
		return nil, err
	}
	ws.SetReadLimit(1 << 20)
	c := &client{t: e.t, ws: ws, json: json, frames: make(chan *litecomv1.ServerFrame, 10_000), closed: make(chan error, 1)}
	e.t.Cleanup(func() { ws.CloseNow() })
	c.send(&litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_Hello{Hello: &litecomv1.Hello{SessionToken: token, ResumeAfterPos: resumeAfter}}})
	go c.readLoop()
	f, err := c.next(2 * time.Second)
	if err != nil {
		return nil, err
	}
	if c.welcome = f.GetWelcome(); c.welcome == nil {
		return nil, fmt.Errorf("first frame was %v", f)
	}
	return c, nil
}

func (c *client) readLoop() {
	for {
		_, data, err := c.ws.Read(context.Background())
		if err != nil {
			c.closed <- err
			close(c.frames)
			return
		}
		var f litecomv1.ServerFrame
		if c.json {
			err = protojson.Unmarshal(data, &f)
		} else {
			err = proto.Unmarshal(data, &f)
		}
		if err != nil {
			c.t.Errorf("undecodable frame: %v", err)
			continue
		}
		c.frames <- &f
	}
}

func (c *client) send(f *litecomv1.ClientFrame) uint64 {
	c.mu.Lock()
	c.nextID++
	f.RequestId = c.nextID
	c.mu.Unlock()
	var data []byte
	typ := websocket.MessageBinary
	if c.json {
		data, _ = protojson.Marshal(f)
		typ = websocket.MessageText
	} else {
		data, _ = proto.Marshal(f)
	}
	if err := c.ws.Write(context.Background(), typ, data); err != nil {
		c.t.Logf("write: %v", err)
	}
	return f.RequestId
}

func (c *client) next(timeout time.Duration) (*litecomv1.ServerFrame, error) {
	select {
	case f, ok := <-c.frames:
		if !ok {
			return nil, fmt.Errorf("connection closed: %w", <-c.closed)
		}
		return f, nil
	case <-time.After(timeout):
		return nil, fmt.Errorf("no frame within %v", timeout)
	}
}

// await returns the first frame matching pred, failing the test after a timeout. Frames skipped
// on the way are returned too, so callers can check ordering.
func (c *client) await(what string, pred func(*litecomv1.ServerFrame) bool) (*litecomv1.ServerFrame, []*litecomv1.ServerFrame) {
	c.t.Helper()
	var skipped []*litecomv1.ServerFrame
	deadline := time.Now().Add(3 * time.Second)
	for {
		f, err := c.next(time.Until(deadline))
		if err != nil {
			c.t.Fatalf("waiting for %s: %v", what, err)
		}
		if pred(f) {
			return f, skipped
		}
		skipped = append(skipped, f)
	}
}

func (c *client) reply(id uint64) *litecomv1.ServerFrame {
	c.t.Helper()
	f, _ := c.await(fmt.Sprintf("reply to request %d", id), func(f *litecomv1.ServerFrame) bool { return f.GetRequestId() == id })
	return f
}

func (c *client) expectError(id uint64, code litecomv1.ErrorCode) {
	c.t.Helper()
	if f := c.reply(id); f.GetError().GetCode() != code {
		c.t.Fatalf("request %d: got %v, want error %v", id, f, code)
	}
}

func (c *client) createChannel(name string, kind litecomv1.ChannelKind) int64 {
	c.t.Helper()
	f := c.reply(c.send(&litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_CreateChannel{CreateChannel: &litecomv1.CreateChannel{Kind: kind, Name: name}}}))
	if f.GetMembership() == nil {
		c.t.Fatalf("create channel: %v", f)
	}
	return f.GetMembership().GetChannel().GetId()
}

func (c *client) join(channelID int64) {
	c.t.Helper()
	if f := c.reply(c.send(&litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_JoinChannel{JoinChannel: &litecomv1.JoinChannel{ChannelId: channelID}}})); f.GetMembership() == nil {
		c.t.Fatalf("join: %v", f)
	}
}

func post(channelID int64, clientMsgID, text string) *litecomv1.ClientFrame {
	return &litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_Send{Send: &litecomv1.Send{
		ChannelId: channelID, ClientMsgId: clientMsgID,
		Body: &litecomv1.Send_MessagePosted{MessagePosted: &litecomv1.MessagePosted{Text: text}},
	}}}
}

func (c *client) post(channelID int64, clientMsgID, text string) *litecomv1.SendAck {
	c.t.Helper()
	f := c.reply(c.send(post(channelID, clientMsgID, text)))
	if f.GetSendAck() == nil {
		c.t.Fatalf("send %s: %v", clientMsgID, f)
	}
	return f.GetSendAck()
}

func isMessage(text string) func(*litecomv1.ServerFrame) bool {
	return func(f *litecomv1.ServerFrame) bool {
		return f.GetEvent().GetEvent().GetMessagePosted().GetText() == text
	}
}

func TestSendAckBeforeFanOut(t *testing.T) {
	e := newEnv(t, chat.Config{}, "bob")
	root, bob := e.connect("root", 0, false), e.connect("bob", 0, true)
	ch := root.createChannel("general", litecomv1.ChannelKind_CHANNEL_KIND_PUBLIC)
	bob.join(ch)

	id := root.send(post(ch, "m1", "hello"))
	ack, skipped := root.await("ack", func(f *litecomv1.ServerFrame) bool { return f.GetRequestId() == id })
	for _, f := range skipped {
		if isMessage("hello")(f) {
			t.Fatal("the sender got the event before its ack")
		}
	}
	if a := ack.GetSendAck(); a.GetSeq() != 3 || a.GetDuplicate() {
		// seq 1 and 2 are the two MemberJoined events.
		t.Fatalf("ack: %v", a)
	}
	f, _ := bob.await("bob's copy", isMessage("hello"))
	if ev := f.GetEvent().GetEvent(); ev.GetSeq() != 3 || ev.GetAuthorId() != e.ids["root"] || ev.GetClientMsgId() != "m1" {
		t.Fatalf("bob's event: %v", ev)
	}
	root.await("root's own copy", isMessage("hello"))
}

func TestRetriesAreIdempotent(t *testing.T) {
	e := newEnv(t, chat.Config{}, "bob")
	root, bob := e.connect("root", 0, false), e.connect("bob", 0, false)
	ch := root.createChannel("general", litecomv1.ChannelKind_CHANNEL_KIND_PUBLIC)
	bob.join(ch)
	first := root.post(ch, "same-id", "once")
	again := root.post(ch, "same-id", "once")
	if !again.GetDuplicate() || again.GetSeq() != first.GetSeq() || again.GetPos() != first.GetPos() {
		t.Fatalf("retry ack %v, first %v", again, first)
	}
	root.post(ch, "next", "marker")
	_, skipped := bob.await("marker", isMessage("marker"))
	count := 0
	for _, f := range skipped {
		if isMessage("once")(f) {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("bob received the message %d times", count)
	}
	// Reusing the id in another channel is a conflict, not a silent duplicate.
	other := root.createChannel("other", litecomv1.ChannelKind_CHANNEL_KIND_PUBLIC)
	root.expectError(root.send(post(other, "same-id", "x")), litecomv1.ErrorCode_ERROR_CODE_CONFLICT)
}

func TestResumeReplaysWhatWasMissed(t *testing.T) {
	e := newEnv(t, chat.Config{}, "bob")
	root := e.connect("root", 0, false)
	ch := root.createChannel("general", litecomv1.ChannelKind_CHANNEL_KIND_PUBLIC)
	bob := e.connect("bob", 0, false)
	bob.join(ch)
	last := root.post(ch, "m0", "before")
	bob.await("before", isMessage("before"))
	bob.ws.Close(websocket.StatusNormalClosure, "")

	for i := 1; i <= 3; i++ {
		root.post(ch, fmt.Sprint("m", i), fmt.Sprint("missed ", i))
	}
	bob = e.connect("bob", last.GetPos(), false)
	if bob.welcome.GetResumeTruncated() {
		t.Fatal("resume unexpectedly truncated")
	}
	f, _ := bob.await("replay", func(f *litecomv1.ServerFrame) bool { return f.GetEventBatch() != nil })
	evs := f.GetEventBatch().GetEvents()
	if len(evs) != 3 || f.GetEventBatch().GetMore() {
		t.Fatalf("replayed %d events (more=%v), want 3", len(evs), f.GetEventBatch().GetMore())
	}
	for i, ev := range evs {
		if want := fmt.Sprint("missed ", i+1); ev.GetMessagePosted().GetText() != want || ev.GetSeq() != last.GetSeq()+int64(i)+1 {
			t.Fatalf("replayed event %d: %v", i, ev)
		}
	}
	root.post(ch, "m4", "live")
	bob.await("live after replay", isMessage("live"))
}

// TestResumeUnderLoadHasNoGapsOrDuplicates connects while messages are being sent, the case the
// register-then-replay ordering exists for.
func TestResumeUnderLoadHasNoGapsOrDuplicates(t *testing.T) {
	e := newEnv(t, chat.Config{SendRate: 1e6, SendBurst: 1e6}, "bob")
	root := e.connect("root", 0, false)
	ch := root.createChannel("general", litecomv1.ChannelKind_CHANNEL_KIND_PUBLIC)
	bob := e.connect("bob", 0, false)
	bob.join(ch)
	bob.ws.Close(websocket.StatusNormalClosure, "")

	const total = 300
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := range total {
			root.send(post(ch, fmt.Sprint("load-", i), fmt.Sprint("load ", i)))
		}
	}()
	time.Sleep(5 * time.Millisecond)
	bob = e.connect("bob", 0, false)

	seen := map[int64]int{}
	for {
		f, err := bob.next(5 * time.Second)
		if err != nil {
			t.Fatalf("after %d events: %v", len(seen), err)
		}
		var evs []*litecomv1.Event
		if b := f.GetEventBatch(); b != nil {
			evs = b.GetEvents()
		} else if ev := f.GetEvent().GetEvent(); ev != nil {
			evs = []*litecomv1.Event{ev}
		}
		for _, ev := range evs {
			if ev.GetChannelId() == ch {
				seen[ev.GetSeq()]++
			}
		}
		if seen[total+2] > 0 { // two MemberJoined events precede the messages
			break
		}
	}
	<-done
	for seq := int64(1); seq <= total+2; seq++ {
		if seen[seq] != 1 {
			t.Fatalf("seq %d delivered %d times", seq, seen[seq])
		}
	}
}

func TestTruncatedResume(t *testing.T) {
	e := newEnv(t, chat.Config{ReplayLimit: 5})
	root := e.connect("root", 0, false)
	ch := root.createChannel("general", litecomv1.ChannelKind_CHANNEL_KIND_PUBLIC)
	for i := range 10 {
		root.post(ch, fmt.Sprint(i), "x")
	}
	again := e.connect("root", 0, false)
	if !again.welcome.GetResumeTruncated() || again.welcome.GetHeadPos() != 11 {
		t.Fatalf("welcome: %v", again.welcome)
	}
	again.send(&litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_Ping{Ping: &litecomv1.Ping{}}})
	if f, _ := again.await("pong", func(f *litecomv1.ServerFrame) bool { return f.GetPong() != nil }); f == nil {
		t.Fatal("no pong")
	}
}

func TestPrivateChannelsAndMembership(t *testing.T) {
	e := newEnv(t, chat.Config{}, "bob", "carol")
	root, bob, carol := e.connect("root", 0, false), e.connect("bob", 0, false), e.connect("carol", 0, false)
	ch := root.createChannel("secret", litecomv1.ChannelKind_CHANNEL_KIND_PRIVATE)

	bob.expectError(bob.send(&litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_JoinChannel{JoinChannel: &litecomv1.JoinChannel{ChannelId: ch}}}), litecomv1.ErrorCode_ERROR_CODE_NOT_FOUND)
	bob.expectError(bob.send(&litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_FetchEvents{FetchEvents: &litecomv1.FetchEvents{ChannelId: ch}}}), litecomv1.ErrorCode_ERROR_CODE_NOT_FOUND)
	bob.expectError(bob.send(post(ch, "x", "intrude")), litecomv1.ErrorCode_ERROR_CODE_NOT_FOUND)

	ok := root.reply(root.send(&litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_AddMembers{AddMembers: &litecomv1.AddMembers{ChannelId: ch, UserIds: []int64{e.ids["bob"]}}}}))
	if ok.GetOk() == nil {
		t.Fatalf("add members: %v", ok)
	}
	m, _ := bob.await("membership push", func(f *litecomv1.ServerFrame) bool { return f.GetMembership() != nil })
	if m.GetMembership().GetChannel().GetName() != "secret" || len(m.GetMembership().GetMemberIds()) != 2 {
		t.Fatalf("bob's membership: %v", m.GetMembership())
	}
	bob.await("bob's join event", func(f *litecomv1.ServerFrame) bool {
		return f.GetEvent().GetEvent().GetMemberJoined().GetUserId() == e.ids["bob"]
	})

	if f := bob.reply(bob.send(&litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_LeaveChannel{LeaveChannel: &litecomv1.LeaveChannel{ChannelId: ch}}})); f.GetMembershipRemoved().GetChannelId() != ch {
		t.Fatalf("leave: %v", f)
	}
	root.await("root sees bob leave", func(f *litecomv1.ServerFrame) bool { return f.GetEvent().GetEvent().GetMemberLeft() != nil })
	root.post(ch, "after", "after bob left")
	// The directory lists public channels only.
	list := carol.reply(carol.send(&litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_ListChannels{ListChannels: &litecomv1.ListChannels{}}}))
	if n := len(list.GetChannelList().GetChannels()); n != 0 {
		t.Fatalf("directory lists %d channels, want 0", n)
	}
	// Bob is no longer routed the channel's events.
	bob.send(&litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_Ping{Ping: &litecomv1.Ping{}}})
	_, skipped := bob.await("pong", func(f *litecomv1.ServerFrame) bool { return f.GetPong() != nil })
	for _, f := range skipped {
		if isMessage("after bob left")(f) {
			t.Fatal("bob received an event after leaving")
		}
	}
}

func TestDirectChannels(t *testing.T) {
	e := newEnv(t, chat.Config{}, "bob")
	root, bob := e.connect("root", 0, false), e.connect("bob", 0, false)
	open := &litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_OpenDirect{OpenDirect: &litecomv1.OpenDirect{UserIds: []int64{e.ids["bob"]}}}}
	first := root.reply(root.send(open)).GetMembership().GetChannel()
	if first.GetKind() != litecomv1.ChannelKind_CHANNEL_KIND_DIRECT {
		t.Fatalf("open direct: %v", first)
	}
	bob.await("bob learns of the DM", func(f *litecomv1.ServerFrame) bool { return f.GetMembership().GetChannel().GetId() == first.GetId() })
	fromBob := bob.reply(bob.send(&litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_OpenDirect{OpenDirect: &litecomv1.OpenDirect{UserIds: []int64{e.ids["root"]}}}}))
	if fromBob.GetMembership().GetChannel().GetId() != first.GetId() {
		t.Fatal("opening the same pair from the other side made a second channel")
	}
	root.post(first.GetId(), "dm", "psst")
	bob.await("dm", isMessage("psst"))
	root.expectError(root.send(&litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_LeaveChannel{LeaveChannel: &litecomv1.LeaveChannel{ChannelId: first.GetId()}}}), litecomv1.ErrorCode_ERROR_CODE_INVALID)
}

func TestEditAndDeleteRules(t *testing.T) {
	e := newEnv(t, chat.Config{}, "bob")
	root, bob := e.connect("root", 0, false), e.connect("bob", 0, false)
	ch := root.createChannel("general", litecomv1.ChannelKind_CHANNEL_KIND_PUBLIC)
	bob.join(ch)
	msg := bob.post(ch, "b1", "typo")
	edit := func(c *client, id string, seq int64) uint64 {
		return c.send(&litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_Send{Send: &litecomv1.Send{ChannelId: ch, ClientMsgId: id,
			Body: &litecomv1.Send_MessageEdited{MessageEdited: &litecomv1.MessageEdited{TargetSeq: seq, Text: "fixed"}}}}})
	}
	del := func(c *client, id string, seq int64) uint64 {
		return c.send(&litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_Send{Send: &litecomv1.Send{ChannelId: ch, ClientMsgId: id,
			Body: &litecomv1.Send_MessageDeleted{MessageDeleted: &litecomv1.MessageDeleted{TargetSeq: seq}}}}})
	}
	root.expectError(edit(root, "r-edit", msg.GetSeq()), litecomv1.ErrorCode_ERROR_CODE_FORBIDDEN)
	if f := bob.reply(edit(bob, "b-edit", msg.GetSeq())); f.GetSendAck() == nil {
		t.Fatalf("author edit: %v", f)
	}
	bob.expectError(edit(bob, "b-edit2", 1), litecomv1.ErrorCode_ERROR_CODE_NOT_FOUND) // seq 1 is MemberJoined
	if f := root.reply(del(root, "r-del", msg.GetSeq())); f.GetSendAck() == nil {
		t.Fatalf("admin delete: %v", f)
	}
	bob.expectError(edit(bob, "b-edit3", msg.GetSeq()), litecomv1.ErrorCode_ERROR_CODE_NOT_FOUND)
	// Retrying the delete after it succeeded (a lost ack) is a duplicate, not an error.
	if f := root.reply(del(root, "r-del", msg.GetSeq())); !f.GetSendAck().GetDuplicate() {
		t.Fatalf("retried delete: %v", f)
	}
	bob.expectError(bob.send(post(ch, "big", strings.Repeat("x", chat.MaxTextBytes+1))), litecomv1.ErrorCode_ERROR_CODE_INVALID)
}

func TestReadMarkersReachOtherDevices(t *testing.T) {
	e := newEnv(t, chat.Config{})
	phone, laptop := e.connect("root", 0, false), e.connect("root", 0, true)
	ch := phone.createChannel("general", litecomv1.ChannelKind_CHANNEL_KIND_PUBLIC)
	laptop.await("membership on the other device", func(f *litecomv1.ServerFrame) bool { return f.GetMembership() != nil })
	mark := func(seq int64) *litecomv1.ServerFrame {
		return phone.reply(phone.send(&litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_MarkRead{MarkRead: &litecomv1.MarkRead{ChannelId: ch, Seq: seq}}}))
	}
	if f := mark(5); f.GetReadMarker().GetSeq() != 5 {
		t.Fatalf("mark 5: %v", f)
	}
	laptop.await("marker on the other device", func(f *litecomv1.ServerFrame) bool { return f.GetReadMarker().GetSeq() == 5 })
	if f := mark(2); f.GetReadMarker().GetSeq() != 5 {
		t.Fatalf("marker moved backwards: %v", f)
	}
}

func TestPresence(t *testing.T) {
	e := newEnv(t, chat.Config{}, "bob")
	root := e.connect("root", 0, false)
	bob := e.connect("bob", 0, false)
	isPresence := func(p litecomv1.Presence) func(*litecomv1.ServerFrame) bool {
		return func(f *litecomv1.ServerFrame) bool {
			return f.GetPresenceChanged().GetUserId() == e.ids["bob"] && f.GetPresenceChanged().GetPresence() == p
		}
	}
	root.await("bob online", isPresence(litecomv1.Presence_PRESENCE_ONLINE))
	bob.reply(bob.send(&litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_SetPresence{SetPresence: &litecomv1.SetPresence{Presence: litecomv1.Presence_PRESENCE_AWAY}}}))
	root.await("bob away", isPresence(litecomv1.Presence_PRESENCE_AWAY))
	bob.ws.Close(websocket.StatusNormalClosure, "")
	root.await("bob offline after the grace period", isPresence(litecomv1.Presence_PRESENCE_OFFLINE))
}

func TestSendsOverTheRateAreDelayedInOrder(t *testing.T) {
	e := newEnv(t, chat.Config{SendRate: 20, SendBurst: 2})
	root := e.connect("root", 0, false)
	ch := root.createChannel("general", litecomv1.ChannelKind_CHANNEL_KIND_PUBLIC)
	start := time.Now()
	var ids []uint64
	for i := range 6 {
		ids = append(ids, root.send(post(ch, fmt.Sprint(i), fmt.Sprint("burst ", i))))
	}
	var last int64
	for _, id := range ids {
		ack := root.reply(id).GetSendAck()
		if ack == nil || ack.GetSeq() <= last {
			t.Fatalf("send %d: ack %v after seq %d", id, ack, last)
		}
		last = ack.GetSeq()
	}
	// Two go through at once; the other four wait 50 ms each.
	if elapsed := time.Since(start); elapsed < 180*time.Millisecond {
		t.Fatalf("6 sends at 20/s with a burst of 2 took %v; they were not paced", elapsed)
	}
}

func TestBadTokenIsRejected(t *testing.T) {
	e := newEnv(t, chat.Config{})
	if _, err := e.dial("not-a-token", 0, false); err == nil || websocket.CloseStatus(err) != chat.CloseUnauthenticated {
		t.Fatalf("got %v, want close code %d", err, chat.CloseUnauthenticated)
	}
}

func TestLogoutClosesConnections(t *testing.T) {
	e := newEnv(t, chat.Config{})
	c := e.connect("root", 0, false)
	if err := e.auth.Logout(t.Context(), e.tokens["root"]); err != nil {
		t.Fatal(err)
	}
	e.chat.CloseSession(e.tokens["root"])
	select {
	case <-c.closed:
	case <-time.After(2 * time.Second):
		t.Fatal("connection stayed open after logout")
	}
}

func TestSkipReplay(t *testing.T) {
	e := newEnv(t, chat.Config{})
	root := e.connect("root", 0, false)
	ch := root.createChannel("general", litecomv1.ChannelKind_CHANNEL_KIND_PUBLIC)
	root.post(ch, "m1", "history")

	ws, _, err := websocket.Dial(t.Context(), e.url, &websocket.DialOptions{Subprotocols: []string{chat.SubprotocolProto}})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	c := &client{t: t, ws: ws, frames: make(chan *litecomv1.ServerFrame, 100), closed: make(chan error, 1)}
	c.send(&litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_Hello{Hello: &litecomv1.Hello{SessionToken: e.tokens["root"], SkipReplay: true}}})
	go c.readLoop()
	if f, err := c.next(2 * time.Second); err != nil || f.GetWelcome() == nil || f.GetWelcome().GetResumeTruncated() {
		t.Fatalf("welcome: %v, %v", f, err)
	}
	f, err := c.next(2 * time.Second)
	if err != nil || f.GetEventBatch() == nil || len(f.GetEventBatch().GetEvents()) != 0 || f.GetEventBatch().GetMore() || f.GetRequestId() != 1 {
		t.Fatalf("expected one empty final replay batch, got %v, %v", f, err)
	}
	root.post(ch, "m2", "live")
	c.await("live event after the skipped replay", isMessage("live"))
}
