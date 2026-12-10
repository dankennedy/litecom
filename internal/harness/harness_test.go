// Package harness is the phase 1 exit test (plan 002 §8): many real clients send, edit and delete
// messages while the network is cut at random, acks are lost after commit, and the server
// restarts; afterwards every client's history must equal the server's exactly.
package harness

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/dankennedy/litecom/clients/go/client"
	litecomv1 "github.com/dankennedy/litecom/gen/litecom/v1"
	"github.com/dankennedy/litecom/internal/auth"
	"github.com/dankennedy/litecom/internal/chat"
	"github.com/dankennedy/litecom/internal/server"
	"github.com/dankennedy/litecom/internal/store"
	"github.com/dankennedy/litecom/internal/store/sqlite"
)

var (
	seed      = flag.Uint64("seed", 1, "random seed for the workload and faults; 0 picks one")
	users     = flag.Int("users", 20, "number of clients")
	perUser   = flag.Int("messages", 25, "messages each client posts")
	restarts  = flag.Int("restarts", 2, "server restarts during the run")
	lostAcks  = flag.Float64("lost-acks", 0.03, "fraction of appends after which every connection is cut before the ack")
	cutEvery  = flag.Duration("cut-every", 60*time.Millisecond, "mean interval between random connection cuts")
	converged = flag.Duration("converge-timeout", 90*time.Second, "how long clients get to catch up after the faults stop")
)

// lockedRand is a seeded source shared by goroutines.
type lockedRand struct {
	mu sync.Mutex
	r  *rand.Rand
}

func (l *lockedRand) float() float64 { l.mu.Lock(); defer l.mu.Unlock(); return l.r.Float64() }
func (l *lockedRand) intN(n int) int { l.mu.Lock(); defer l.mu.Unlock(); return l.r.IntN(n) }
func (l *lockedRand) cut(p *proxy, frac float64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	p.cut(frac, l.r)
}

// node is one running server instance over the shared database file.
type node struct {
	store store.Store
	chat  *chat.Service
	http  *http.Server
}

type cluster struct {
	t      *testing.T
	dbPath string
	proxy  *proxy
	rng    *lockedRand
	faults atomic.Bool
	// Counters proving the faults happened.
	restarted, ackCuts atomic.Int64
	mu                 sync.Mutex
	current            *node
}

func (c *cluster) start(ctx context.Context) error {
	st, err := sqlite.Open(ctx, c.dbPath)
	if err != nil {
		return err
	}
	quiet := slog.New(slog.DiscardHandler)
	a := auth.New(st, auth.Config{PublicURL: "http://harness", Log: quiet})
	cs, err := chat.New(ctx, st, a, chat.Config{
		Log:             quiet,
		PresenceGrace:   50 * time.Millisecond,
		OutboxPoll:      20 * time.Millisecond,
		OutboxBaseDelay: 20 * time.Millisecond,
		OutboxMaxDelay:  200 * time.Millisecond,
		// The hook runs after commit and before the ack: cutting every connection here is the
		// "ack lost" case, whose retry must come back as a duplicate.
		AfterAppend: func(store.Event) {
			if c.faults.Load() && c.rng.float() < *lostAcks {
				c.ackCuts.Add(1)
				c.rng.cut(c.proxy, 1)
			}
		},
	})
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: server.New(server.Deps{Store: st, Auth: a, Chat: cs, Log: quiet}).Handler()}
	go srv.Serve(ln)
	c.mu.Lock()
	c.current = &node{store: st, chat: cs, http: srv}
	c.mu.Unlock()
	c.proxy.setTarget(ln.Addr().String())
	return nil
}

func (c *cluster) stop() {
	c.mu.Lock()
	n := c.current
	c.mu.Unlock()
	n.chat.Close()
	n.http.Close()
	n.store.Close()
}

func (c *cluster) restart(ctx context.Context) error {
	c.restarted.Add(1)
	c.stop()
	return c.start(ctx)
}

func (c *cluster) store() store.Store {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.current.store
}

func (c *cluster) chat() *chat.Service {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.current.chat
}

// receiver is an outgoing webhook endpoint that fails some deliveries while faults run and asks
// the bot to reply to every fifth delivery.
type receiver struct {
	mu         sync.Mutex
	deliveries map[string][]map[string]any // delivery id -> every attempt that reached it
	failed     int
}

func (r *receiver) replies(id string) bool {
	n, _ := strconv.Atoi(id)
	return n%5 == 0
}

func (r *receiver) handler(cl *cluster) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var p map[string]any
		if err := json.NewDecoder(req.Body).Decode(&p); err != nil {
			w.WriteHeader(400)
			return
		}
		id := req.Header.Get(chat.HeaderDeliveryID)
		r.mu.Lock()
		if cl.faults.Load() && cl.rng.float() < 0.2 {
			r.failed++
			r.mu.Unlock()
			w.WriteHeader(503)
			return
		}
		r.deliveries[id] = append(r.deliveries[id], p)
		r.mu.Unlock()
		if r.replies(id) {
			fmt.Fprintf(w, `{"text":"bot reply to delivery %s"}`, id)
		}
	})
}

type participant struct {
	name   string
	id     int64
	client *client.Client
	sent   []string // client_msg_ids, in send order
	failed atomic.Int64
	// calls counts call starts and leaves; callErrs holds any that the server rejected.
	calls    int
	callErrs []error
}

func TestNoLossDuplicationOrReordering(t *testing.T) {
	if testing.Short() {
		t.Skip("fault-injection run")
	}
	s := *seed
	if s == 0 {
		s = rand.Uint64()
	}
	t.Logf("seed %d (rerun with -seed=%d; goroutine scheduling still varies between runs)", s, s)
	rng := &lockedRand{r: rand.New(rand.NewPCG(s, s^0x9e3779b97f4a7c15))}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	p, err := newProxy()
	if err != nil {
		t.Fatal(err)
	}
	defer p.close()
	cl := &cluster{t: t, dbPath: filepath.Join(t.TempDir(), "litecom.db"), proxy: p, rng: rng}
	if err := cl.start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { cl.stop() }()

	parts := createAccounts(t, ctx, cl, *users)
	url := "ws://" + p.addr() + "/v1/ws"
	var runs sync.WaitGroup
	for _, pt := range parts {
		pt.client = client.New(client.Config{URL: url, Token: tokens[pt.name], JSON: pt.id%2 == 0,
			OnSendFailed: func(id string, err error) {
				pt.failed.Add(1)
				t.Errorf("%s: send %s rejected: %v", pt.name, id, err)
			}})
		runs.Go(func() { pt.client.Run(ctx) })
	}
	defer runs.Wait()
	defer cancel()

	channels := setUpChannels(t, ctx, parts)
	rcv := &receiver{deliveries: map[string][]map[string]any{}}
	hookServer := httptest.NewServer(rcv.handler(cl))
	defer hookServer.Close()
	root, err := cl.store().UserByID(ctx, parts[0].id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cl.chat().CreateOutgoingWebhook(ctx, root, "Every public message", 0, nil, hookServer.URL); err != nil {
		t.Fatal(err)
	}

	// Workload and faults run together.
	cl.faults.Store(true)
	var work sync.WaitGroup
	for _, pt := range parts {
		work.Go(func() { workload(ctx, pt, channels[pt.name], rng) })
	}
	faultsDone := make(chan struct{})
	go func() {
		defer close(faultsDone)
		restartAt := map[int]bool{}
		for i := range *restarts {
			restartAt[3+i*5] = true
		}
		for tick := 0; ; tick++ {
			select {
			case <-ctx.Done():
				return
			case <-time.After(*cutEvery/2 + time.Duration(rng.intN(int(*cutEvery)))):
			}
			if !cl.faults.Load() {
				return
			}
			if restartAt[tick] {
				if err := cl.restart(ctx); err != nil {
					t.Errorf("restart: %v", err)
					return
				}
				continue
			}
			rng.cut(p, 0.3)
		}
	}()
	work.Wait()
	// Keep the faults going until every planned restart has happened and every send has been
	// acked under them. Stopping on a timer let slow machines deliver most sends after the faults
	// ended, so the run proved less than it claimed.
	faultCtx, faultCancel := context.WithTimeout(ctx, *converged)
	for cl.restarted.Load() < int64(*restarts) && faultCtx.Err() == nil {
		time.Sleep(10 * time.Millisecond)
	}
	for _, pt := range parts {
		pt.client.WaitFor(faultCtx, func(v client.View) bool { return v.Pending() == 0 })
	}
	faultCancel()
	cl.faults.Store(false)
	<-faultsDone
	t.Logf("faults: %d connections cut, all connections cut at %d lost-ack points, %d server restarts", p.cutCount(), cl.ackCuts.Load(), cl.restarted.Load())
	if cl.restarted.Load() != int64(*restarts) || (*lostAcks > 0 && cl.ackCuts.Load() == 0) {
		t.Fatal("the planned faults did not all happen; the run proves less than it claims")
	}

	waitCtx, waitCancel := context.WithTimeout(ctx, *converged)
	defer waitCancel()
	// Order matters: sends still draining create webhook deliveries, and deliveries create bot
	// replies, so wait for each stage before the next, and only then for clients to catch up.
	for _, pt := range parts {
		if err := pt.client.WaitFor(waitCtx, func(v client.View) bool { return v.Pending() == 0 }); err != nil {
			t.Fatalf("%s still has unacked sends", pt.name)
		}
	}
	for {
		n, err := cl.store().PendingOutbox(waitCtx)
		if err == nil && n == 0 {
			break
		}
		if waitCtx.Err() != nil {
			t.Fatalf("%d webhook deliveries still pending", n)
		}
		time.Sleep(20 * time.Millisecond)
	}
	for _, pt := range parts {
		if err := pt.client.WaitFor(waitCtx, func(v client.View) bool { return caughtUp(waitCtx, cl.store(), pt, v) }); err != nil {
			chans, _, _ := cl.store().ChannelsForUser(ctx, pt.id)
			pt.client.Inspect(func(v client.View) {
				for _, ch := range chans {
					if lastSeq(v.Log(ch.ID)) != ch.LastSeq {
						t.Errorf("%s channel %d: server last seq %d; %s", pt.name, ch.ID, ch.LastSeq, v.ChannelDebug(ch.ID))
					}
				}
				t.Fatalf("%s did not converge: %d pending, cursor %d", pt.name, v.Pending(), v.Cursor())
			})
		}
	}
	verify(t, ctx, cl.store(), parts)
	verifyWebhook(t, ctx, cl.store(), rcv)
}

// verifyWebhook checks at-least-once delivery: every message a person posted in a public channel
// reached the receiver, nothing else did, every delivery id always carried the same message, and
// each requested bot reply was posted exactly once.
func verifyWebhook(t *testing.T, ctx context.Context, st store.Store, rcv *receiver) {
	rcv.mu.Lock()
	defer rcv.mu.Unlock()
	delivered := map[string]bool{} // "channel/seq"
	redelivered := 0
	for id, attempts := range rcv.deliveries {
		key := fmt.Sprint(attempts[0]["channel_id"], "/", attempts[0]["seq"])
		for _, a := range attempts[1:] {
			if fmt.Sprint(a["channel_id"], "/", a["seq"]) != key || a["text"] != attempts[0]["text"] {
				t.Fatalf("delivery %s carried different messages: %v", id, attempts)
			}
		}
		redelivered += len(attempts) - 1
		delivered[key] = true
	}
	users, _ := st.ListUsers(ctx)
	role := map[int64]store.Role{}
	for _, u := range users {
		role[u.ID] = u.Role
	}
	chans, err := st.PublicChannels(ctx)
	if err != nil {
		t.Fatal(err)
	}
	wanted, replies := 0, map[string]int{}
	for _, ch := range chans {
		evs, _ := st.Events(ctx, ch.ID, 0, 1_000_000)
		for _, ev := range evs {
			if role[ev.AuthorID] == store.RoleBot {
				if id, ok := strings.CutPrefix(ev.ClientMsgID, "out-"); ok {
					replies[id]++
				}
				continue
			}
			pe, _ := decode(ev)
			if pe.GetMessagePosted() == nil {
				continue
			}
			wanted++
			if !delivered[fmt.Sprint(ev.ChannelID, "/", ev.Seq)] {
				t.Fatalf("message %d/%d was never delivered to the webhook", ev.ChannelID, ev.Seq)
			}
		}
	}
	if len(delivered) != wanted {
		t.Fatalf("%d messages delivered, want %d (deliveries for direct or bot messages?)", len(delivered), wanted)
	}
	for id := range rcv.deliveries {
		want := 0
		if rcv.replies(id) {
			want = 1
		}
		if replies[id] != want {
			t.Fatalf("delivery %s produced %d bot replies, want %d", id, replies[id], want)
		}
	}
	t.Logf("webhook: %d messages delivered at least once (%d redeliveries, %d failed attempts), %d bot replies each posted once", wanted, redelivered, rcv.failed, len(replies))
}

var tokens = map[string]string{}

func createAccounts(t *testing.T, ctx context.Context, cl *cluster, n int) []*participant {
	t.Helper()
	st := cl.store()
	a := auth.New(st, auth.Config{Log: slog.New(slog.DiscardHandler)})
	setup, err := a.PrepareSetup(ctx)
	if err != nil {
		t.Fatal(err)
	}
	root, err := a.Setup(ctx, &litecomv1.SetupRequest{SetupToken: setup, Username: "user00", Password: "long enough"})
	if err != nil {
		t.Fatal(err)
	}
	tokens["user00"] = root.Token
	parts := []*participant{{name: "user00", id: root.User.ID}}
	for i := 1; i < n; i++ {
		name := fmt.Sprintf("user%02d", i)
		inv, err := a.CreateInvite(ctx, root.User, name+"@example.com")
		if err != nil {
			t.Fatal(err)
		}
		res, err := a.Register(ctx, &litecomv1.RegisterRequest{InviteToken: inv.Token, Username: name, Password: "long enough"})
		if err != nil {
			t.Fatal(err)
		}
		tokens[name] = res.Token
		parts = append(parts, &participant{name: name, id: res.User.ID})
	}
	return parts
}

// request retries a request across reconnects; setup happens before faults start, but a
// client may still be connecting.
func request(ctx context.Context, c *client.Client, f *litecomv1.ClientFrame) (*litecomv1.ServerFrame, error) {
	for {
		r, err := c.Request(ctx, proto.CloneOf(f))
		if !errors.Is(err, client.ErrNotConnected) {
			return r, err
		}
	}
}

// setUpChannels creates three public channels everyone joins and a DM between each pair of
// neighbours, returning the channels each participant posts in.
func setUpChannels(t *testing.T, ctx context.Context, parts []*participant) map[string][]int64 {
	t.Helper()
	out := map[string][]int64{}
	var public []int64
	for i := range 3 {
		r, err := request(ctx, parts[0].client, &litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_CreateChannel{CreateChannel: &litecomv1.CreateChannel{
			Kind: litecomv1.ChannelKind_CHANNEL_KIND_PUBLIC, Name: fmt.Sprintf("room-%d", i),
		}}})
		if err != nil {
			t.Fatal(err)
		}
		public = append(public, r.GetMembership().GetChannel().GetId())
	}
	for _, pt := range parts {
		for _, ch := range public {
			if _, err := request(ctx, pt.client, &litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_JoinChannel{JoinChannel: &litecomv1.JoinChannel{ChannelId: ch}}}); err != nil {
				t.Fatalf("%s join: %v", pt.name, err)
			}
		}
		out[pt.name] = slices.Clone(public)
	}
	for i, pt := range parts {
		next := parts[(i+1)%len(parts)]
		r, err := request(ctx, pt.client, &litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_OpenDirect{OpenDirect: &litecomv1.OpenDirect{UserIds: []int64{next.id}}}})
		if err != nil {
			t.Fatalf("%s open DM: %v", pt.name, err)
		}
		dm := r.GetMembership().GetChannel().GetId()
		out[pt.name] = append(out[pt.name], dm)
		out[next.name] = append(out[next.name], dm)
	}
	return out
}

// workload posts messages at random intervals and sometimes edits, deletes, replies to or
// reacts to one of its own acked messages. Acting only on its own messages keeps every send
// valid regardless of what other clients do, so any rejection is a delivery bug. It also starts
// and leaves calls in the public channels (the first three), whose CallStarted and CallEnded
// events must reach every member exactly once like any other; it leaves its call at the end so
// no call ends on a timer while the run is being verified.
func workload(ctx context.Context, pt *participant, channels []int64, rng *lockedRand) {
	defer callStep(ctx, pt, 0, true)
	deleted := map[string]bool{}
	isReply := map[string]bool{}
	reacted := map[string]bool{}
	var posts []string
	for i := range *perUser {
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Duration(rng.intN(25)) * time.Millisecond):
		}
		if rng.float() < 0.08 {
			callStep(ctx, pt, channels[rng.intN(3)], false)
		}
		ch := channels[rng.intN(len(channels))]
		id := pt.client.Post(ch, fmt.Sprintf("%s message %d", pt.name, i))
		pt.sent = append(pt.sent, id)
		posts = append(posts, id)

		r := rng.float()
		if r >= 0.6 || len(posts) < 2 {
			continue
		}
		target := posts[rng.intN(len(posts)-1)]
		var ack *litecomv1.SendAck
		pt.client.Inspect(func(v client.View) { ack = v.Ack(target) })
		if ack == nil || deleted[target] {
			continue
		}
		s := &litecomv1.Send{ChannelId: ack.GetChannelId()}
		switch {
		case r < 0.15:
			s.Body = &litecomv1.Send_MessageEdited{MessageEdited: &litecomv1.MessageEdited{TargetSeq: ack.GetSeq(), Text: fmt.Sprintf("%s edit %d", pt.name, i)}}
		case r < 0.25:
			s.Body = &litecomv1.Send_MessageDeleted{MessageDeleted: &litecomv1.MessageDeleted{TargetSeq: ack.GetSeq()}}
			deleted[target] = true
		case r < 0.45:
			if isReply[target] {
				continue
			}
			s.ThreadRootSeq = ack.GetSeq()
			s.Body = &litecomv1.Send_MessagePosted{MessagePosted: &litecomv1.MessagePosted{Text: fmt.Sprintf("%s reply %d", pt.name, i)}}
		default:
			if reacted[target] {
				s.Body = &litecomv1.Send_ReactionRemoved{ReactionRemoved: &litecomv1.ReactionRemoved{TargetSeq: ack.GetSeq(), Emoji: ":+1:"}}
			} else {
				s.Body = &litecomv1.Send_ReactionAdded{ReactionAdded: &litecomv1.ReactionAdded{TargetSeq: ack.GetSeq(), Emoji: ":+1:"}}
			}
			reacted[target] = !reacted[target]
		}
		sent := pt.client.Send(s)
		pt.sent = append(pt.sent, sent)
		if s.ThreadRootSeq != 0 {
			posts = append(posts, sent)
			isReply[sent] = true
		}
	}
}

// callStep leaves the participant's call if it is in one (or must leave), and otherwise starts
// or joins the call in channelID. Requests are retried across reconnects; a start whose reply
// was lost joins the same call when retried, and leaving a call that already ended is fine.
func callStep(ctx context.Context, pt *participant, channelID int64, leaveOnly bool) {
	var mine string
	pt.client.Inspect(func(v client.View) { mine = v.MyCall() })
	if mine == "" && leaveOnly {
		return
	}
	for ctx.Err() == nil {
		var err error
		if mine != "" {
			err = pt.client.LeaveCall(ctx, mine)
		} else {
			_, err = pt.client.StartCall(ctx, channelID, false)
		}
		if errors.Is(err, client.ErrNotConnected) {
			continue
		}
		if err != nil && ctx.Err() == nil {
			pt.callErrs = append(pt.callErrs, err)
		}
		pt.calls++
		return
	}
}

func caughtUp(ctx context.Context, st store.Store, pt *participant, v client.View) bool {
	if v.Pending() > 0 {
		return false
	}
	chans, _, err := st.ChannelsForUser(ctx, pt.id)
	if err != nil {
		return false
	}
	for _, ch := range chans {
		if lastSeq(v.Log(ch.ID)) != ch.LastSeq {
			return false
		}
	}
	return true
}

func lastSeq(log []*litecomv1.Event) int64 {
	if len(log) == 0 {
		return 0
	}
	return log[len(log)-1].GetSeq()
}

func verify(t *testing.T, ctx context.Context, st store.Store, parts []*participant) {
	counts := map[string]int{} // author/client_msg_id -> stored events
	logs := map[int64][]store.Event{}
	users, _ := st.ListUsers(ctx)
	seen := map[int64]bool{}
	for _, u := range users {
		chans, _, _ := st.ChannelsForUser(ctx, u.ID)
		for _, ch := range chans {
			if seen[ch.ID] {
				continue
			}
			seen[ch.ID] = true
			evs, err := st.Events(ctx, ch.ID, 0, 1_000_000)
			if err != nil {
				t.Fatal(err)
			}
			for i, ev := range evs {
				if ev.Seq != int64(i+1) {
					t.Fatalf("channel %d: event %d has seq %d", ch.ID, i, ev.Seq)
				}
				if ev.ClientMsgID != "" {
					counts[fmt.Sprint(ev.AuthorID, "/", ev.ClientMsgID)]++
				}
			}
			logs[ch.ID] = evs
		}
	}

	total, duplicates, calls := 0, 0, 0
	for _, pt := range parts {
		if pt.failed.Load() > 0 {
			t.Fatalf("%s had %d sends rejected", pt.name, pt.failed.Load())
		}
		if len(pt.callErrs) > 0 {
			t.Fatalf("%s had call requests rejected: %v", pt.name, pt.callErrs)
		}
		calls += pt.calls
		for _, id := range pt.sent {
			if n := counts[fmt.Sprint(pt.id, "/", id)]; n != 1 {
				t.Fatalf("%s: message %s stored %d times", pt.name, id, n)
			}
		}
		total += len(pt.sent)
		pt.client.Inspect(func(v client.View) {
			for _, id := range pt.sent {
				if v.Ack(id).GetDuplicate() {
					duplicates++
				}
			}
			for _, chID := range v.Channels() {
				local, server := v.Log(chID), logs[chID]
				if len(local) != len(server) {
					t.Fatalf("%s channel %d: %d events locally, %d on the server", pt.name, chID, len(local), len(server))
				}
				for i, ev := range local {
					want, err := decode(server[i])
					if err != nil {
						t.Fatal(err)
					}
					if !proto.Equal(ev, want) {
						t.Fatalf("%s channel %d seq %d differs:\n local  %v\n server %v", pt.name, chID, i+1, ev, want)
					}
				}
			}
		})
	}
	t.Logf("%d clients sent %d messages, edits and deletes across %d channels; all delivered exactly once, in order", len(parts), total, len(logs))
	t.Logf("%d sends were retried after a lost ack and acknowledged as duplicates", duplicates)
	t.Logf("%d call starts and leaves; their events were checked with the rest", calls)
}

func decode(ev store.Event) (*litecomv1.Event, error) {
	var out litecomv1.Event
	if err := proto.Unmarshal(ev.Payload, &out); err != nil {
		return nil, err
	}
	out.ChannelId, out.Seq, out.Pos, out.AuthorId = ev.ChannelID, ev.Seq, ev.Pos, ev.AuthorID
	out.CreatedUnixMs, out.ClientMsgId, out.ThreadRootSeq = ev.CreatedAt.UnixMilli(), ev.ClientMsgID, ev.ThreadRootSeq
	return &out, nil
}
