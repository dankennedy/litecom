package client_test

import (
	"context"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/dankennedy/litecom/clients/go/client"
	litecomv1 "github.com/dankennedy/litecom/gen/litecom/v1"
	"github.com/dankennedy/litecom/internal/chat"
)

// cuttableDialer records the client's TCP connections so a test can drop them.
type cuttableDialer struct {
	mu    sync.Mutex
	conns []net.Conn
	dials atomic.Int32
}

func (d *cuttableDialer) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	c, err := (&net.Dialer{}).DialContext(ctx, network, addr)
	if err == nil {
		d.mu.Lock()
		d.conns = append(d.conns, c)
		d.mu.Unlock()
		d.dials.Add(1)
	}
	return c, err
}

func (d *cuttableDialer) cut() {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, c := range d.conns {
		c.Close()
	}
	d.conns = nil
}

// A client whose connection drops rejoins its call when it reconnects, so the server never
// drops it from the call.
func TestClientRejoinsItsCall(t *testing.T) {
	url, token := startServer(t, chat.Config{CallGrace: time.Minute})
	d := &cuttableDialer{}
	c := client.New(client.Config{URL: url, Token: token, DialOptions: &websocket.DialOptions{
		HTTPClient: &http.Client{Transport: &http.Transport{DialContext: d.dial}},
	}})
	run(t, c)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	r, err := c.Request(ctx, &litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_CreateChannel{CreateChannel: &litecomv1.CreateChannel{
		Kind: litecomv1.ChannelKind_CHANNEL_KIND_PUBLIC, Name: "standup",
	}}})
	if err != nil {
		t.Fatal(err)
	}
	st, err := c.StartCall(ctx, r.GetMembership().GetChannel().GetId(), false)
	if err != nil {
		t.Fatal(err)
	}
	id := st.GetCall().GetId()
	var enabled bool
	c.Inspect(func(v client.View) { enabled = v.CallsEnabled() })
	if !enabled {
		t.Fatal("CallsEnabled should be true")
	}

	settled := func(v client.View) bool {
		cs := v.Call(id)
		return d.dials.Load() >= 2 && v.MyCall() == id && cs != nil && len(cs.GetParticipants()) == 1 && !cs.GetParticipants()[0].GetReconnecting()
	}
	d.cut()
	if err := c.WaitReady(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.WaitFor(ctx, settled); err != nil {
		t.Fatal(err)
	}
	// Without the rejoin, the server marks the participant reconnecting once it notices the
	// old connection is gone, which is immediate for a closed socket.
	time.Sleep(300 * time.Millisecond)
	c.Inspect(func(v client.View) {
		if !settled(v) {
			t.Fatalf("after reconnecting: my call %q, state %v", v.MyCall(), v.Call(id))
		}
	})

	if err := c.LeaveCall(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := c.WaitFor(ctx, func(v client.View) bool { return v.Call(id) == nil && v.MyCall() == "" }); err != nil {
		t.Fatal(err)
	}
}
