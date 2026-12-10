// Package client is a Go client for the litecom protocol. It implements the delivery rules in
// protocol/README.md: an outbox retried by client_msg_id until acked, per-channel ordering with
// gap fill, resume by position across reconnects, and authoritative memberships. Terminal clients
// and bots build on it.
package client

import (
	"context"
	crand "crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/coder/websocket"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	litecomv1 "github.com/dankennedy/litecom/gen/litecom/v1"
)

// closeUnauthenticated mirrors the server's close code for a bad session.
const closeUnauthenticated websocket.StatusCode = 4001

// ErrNotConnected is returned by requests made while the client is between connections.
var ErrNotConnected = errors.New("client: not connected")

// ServerError is an Error frame returned for a request.
type ServerError struct {
	Code    litecomv1.ErrorCode
	Message string
}

func (e *ServerError) Error() string { return fmt.Sprintf("%s: %s", e.Code, e.Message) }

type Config struct {
	// URL is the WebSocket endpoint, for example "wss://chat.example.com/v1/ws".
	URL   string
	Token string
	// JSON selects the JSON encoding instead of binary protobuf.
	JSON bool
	// OnEvent is called for each event applied to the local log, in order per channel. It runs
	// on the client's receive goroutine and must not block.
	OnEvent func(*litecomv1.Event)
	// OnSendFailed is called when the server rejects a send permanently (not for retryable errors).
	OnSendFailed func(clientMsgID string, err error)
	// OnCall is called for each call frame (CallState, CallRinging, CallRingStopped, CallLeft)
	// after it is applied. It runs on the receive goroutine with the client locked and must not
	// block or call back into the client.
	OnCall func(*litecomv1.ServerFrame)
	// DialOptions are passed to the WebSocket dialer, for example to set an HTTP client.
	DialOptions *websocket.DialOptions
}

type pending struct {
	id   string
	send *litecomv1.Send
	// retryAt delays a resend after a rate-limit or unavailable error.
	retryAt time.Time
}

type channelState struct {
	membership *litecomv1.Membership
	log        []*litecomv1.Event
	// filling is true while a FetchEvents for a gap is in flight; events that arrive meanwhile
	// wait in held so the log stays in order.
	filling bool
	held    []*litecomv1.Event
}

func (c *channelState) lastSeq() int64 {
	if len(c.log) == 0 {
		return 0
	}
	return c.log[len(c.log)-1].GetSeq()
}

type Client struct {
	cfg Config

	mu       sync.Mutex
	ws       *websocket.Conn
	nextID   uint64
	waiting  map[uint64]chan *litecomv1.ServerFrame
	user     *litecomv1.User
	channels map[int64]*channelState
	cursor   int64 // highest pos applied
	outbox   []*pending
	inFlight map[string]uint64 // client_msg_id -> request id of the latest attempt
	acks     map[string]*litecomv1.SendAck
	ready    chan struct{} // closed while a connection has finished its replay
	changed  chan struct{} // closed and replaced whenever state changes, for WaitFor
	helloID  uint64
	calls    callState
}

func New(cfg Config) *Client {
	return &Client{
		cfg:      cfg,
		waiting:  map[uint64]chan *litecomv1.ServerFrame{},
		channels: map[int64]*channelState{},
		inFlight: map[string]uint64{},
		acks:     map[string]*litecomv1.SendAck{},
		ready:    make(chan struct{}),
		changed:  make(chan struct{}),
		calls:    callState{active: map[string]*litecomv1.CallState{}, ringing: map[string]*litecomv1.CallRinging{}},
	}
}

// NewClientMsgID returns a random id for Send.
func NewClientMsgID() string {
	b := make([]byte, 16)
	_, _ = crand.Read(b)
	return hex.EncodeToString(b)
}

// Run connects and keeps reconnecting, with jittered backoff, until ctx ends.
func (c *Client) Run(ctx context.Context) error {
	backoff := 100 * time.Millisecond
	for {
		connected, err := c.session(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var se *ServerError
		if errors.As(err, &se) && se.Code == litecomv1.ErrorCode_ERROR_CODE_UNAUTHENTICATED {
			return err
		}
		if connected {
			backoff = 100 * time.Millisecond
		}
		wait := backoff/2 + time.Duration(rand.Int64N(int64(backoff)))
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
		backoff = min(backoff*2, 5*time.Second)
	}
}

// session runs one connection until it fails. connected reports whether Welcome was received.
func (c *Client) session(ctx context.Context) (connected bool, err error) {
	opts := &websocket.DialOptions{}
	if c.cfg.DialOptions != nil {
		*opts = *c.cfg.DialOptions
	}
	opts.Subprotocols = []string{"litecom.v1.proto"}
	if c.cfg.JSON {
		opts.Subprotocols = []string{"litecom.v1.json"}
	}
	dialCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	ws, _, err := websocket.Dial(dialCtx, c.cfg.URL, opts)
	cancel()
	if err != nil {
		return false, err
	}
	ws.SetReadLimit(1 << 20)
	sessCtx, stop := context.WithCancel(ctx)
	defer stop()
	defer ws.CloseNow()

	c.mu.Lock()
	c.ws = ws
	c.nextID++
	c.helloID = c.nextID
	hello := &litecomv1.ClientFrame{RequestId: c.helloID, Kind: &litecomv1.ClientFrame_Hello{Hello: &litecomv1.Hello{
		SessionToken: c.cfg.Token, ResumeAfterPos: c.cursor, ClientName: "litecom-go",
	}}}
	c.mu.Unlock()
	defer c.disconnected()
	if err := c.write(sessCtx, ws, hello); err != nil {
		return false, err
	}

	go c.resendLoop(sessCtx)
	for {
		_, data, err := ws.Read(sessCtx)
		if err != nil {
			if websocket.CloseStatus(err) == closeUnauthenticated {
				var ce websocket.CloseError
				errors.As(err, &ce)
				return connected, &ServerError{Code: litecomv1.ErrorCode_ERROR_CODE_UNAUTHENTICATED, Message: ce.Reason}
			}
			return connected, err
		}
		var f litecomv1.ServerFrame
		if c.cfg.JSON {
			err = protojson.Unmarshal(data, &f)
		} else {
			err = proto.Unmarshal(data, &f)
		}
		if err != nil {
			return connected, fmt.Errorf("client: undecodable frame: %w", err)
		}
		if f.GetWelcome() != nil {
			connected = true
		}
		c.receive(sessCtx, ws, &f)
	}
}

// disconnected fails outstanding requests; unacked sends stay in the outbox for the next
// connection.
func (c *Client) disconnected() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ws = nil
	for id, ch := range c.waiting {
		close(ch)
		delete(c.waiting, id)
	}
	clear(c.inFlight)
	for _, st := range c.channels {
		st.filling, st.held = false, nil
	}
	select {
	case <-c.ready:
		c.ready = make(chan struct{})
	default:
	}
	c.notifyLocked()
}

func (c *Client) notifyLocked() {
	close(c.changed)
	c.changed = make(chan struct{})
}

func (c *Client) write(ctx context.Context, ws *websocket.Conn, f *litecomv1.ClientFrame) error {
	var data []byte
	typ := websocket.MessageBinary
	if c.cfg.JSON {
		data, _ = protojson.Marshal(f)
		typ = websocket.MessageText
	} else {
		data, _ = proto.Marshal(f)
	}
	wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return ws.Write(wctx, typ, data)
}

func (c *Client) receive(ctx context.Context, ws *websocket.Conn, f *litecomv1.ServerFrame) {
	c.mu.Lock()
	defer c.mu.Unlock()
	defer c.notifyLocked()
	id := f.GetRequestId()

	switch k := f.GetKind().(type) {
	case *litecomv1.ServerFrame_Welcome:
		c.welcomeLocked(k.Welcome)
		if k.Welcome.GetResumeTruncated() {
			// Nothing is replayed after a truncated Welcome, so fill every channel now.
			c.replayDoneLocked(ctx, ws)
		}
		return
	case *litecomv1.ServerFrame_EventBatch:
		if id == c.helloID {
			for _, ev := range k.EventBatch.GetEvents() {
				c.applyLocked(ctx, ws, ev)
			}
			if !k.EventBatch.GetMore() {
				c.replayDoneLocked(ctx, ws)
			}
			return
		}
	case *litecomv1.ServerFrame_Event:
		c.applyLocked(ctx, ws, k.Event.GetEvent())
		return
	case *litecomv1.ServerFrame_Membership:
		c.membershipLocked(k.Membership)
	case *litecomv1.ServerFrame_MembershipRemoved:
		delete(c.channels, k.MembershipRemoved.GetChannelId())
	case *litecomv1.ServerFrame_ReadMarker:
		if st := c.channels[k.ReadMarker.GetChannelId()]; st != nil && st.membership != nil {
			st.membership.ReadSeq = max(st.membership.ReadSeq, k.ReadMarker.GetSeq())
		}
	case *litecomv1.ServerFrame_SendAck:
		c.ackLocked(k.SendAck)
	case *litecomv1.ServerFrame_Error:
		c.sendErrorLocked(id, k.Error)
	default:
		c.callFrameLocked(f)
	}
	if ch, ok := c.waiting[id]; ok && id != 0 {
		delete(c.waiting, id)
		ch <- f
	}
}

// welcomeLocked applies the authoritative membership list (or resets after a truncated resume).
func (c *Client) welcomeLocked(w *litecomv1.Welcome) {
	c.user = w.GetUser()
	c.callWelcomeLocked(w)
	keep := map[int64]bool{}
	for _, m := range w.GetMemberships() {
		keep[m.GetChannel().GetId()] = true
		c.membershipLocked(m)
	}
	for id := range c.channels {
		if !keep[id] {
			delete(c.channels, id)
		}
	}
	if w.GetResumeTruncated() {
		for _, st := range c.channels {
			st.log = nil
		}
		c.cursor = w.GetHeadPos()
	}
}

func (c *Client) membershipLocked(m *litecomv1.Membership) {
	st := c.channels[m.GetChannel().GetId()]
	if st == nil {
		st = &channelState{}
		c.channels[m.GetChannel().GetId()] = st
	}
	st.membership = m
}

// replayDoneLocked fills any channel still behind its last known seq, then marks the client ready.
func (c *Client) replayDoneLocked(ctx context.Context, ws *websocket.Conn) {
	for id, st := range c.channels {
		if !st.filling && st.lastSeq() < st.membership.GetChannel().GetLastSeq() {
			c.fillLocked(ctx, ws, id, st)
		}
	}
	c.rejoinCallLocked(ctx, ws)
	select {
	case <-c.ready:
	default:
		close(c.ready)
	}
}

// applyLocked appends an event in seq order, ignoring duplicates and filling gaps.
func (c *Client) applyLocked(ctx context.Context, ws *websocket.Conn, ev *litecomv1.Event) {
	st := c.channels[ev.GetChannelId()]
	if st == nil {
		// An event for a channel we have not been told about; Membership always precedes it, so
		// this is a channel we just left. Ignore it.
		return
	}
	c.cursor = max(c.cursor, ev.GetPos())
	if st.filling {
		st.held = append(st.held, ev)
		return
	}
	switch last := st.lastSeq(); {
	case ev.GetSeq() <= last:
		return
	case ev.GetSeq() == last+1:
		st.log = append(st.log, ev)
		if c.cfg.OnEvent != nil {
			c.cfg.OnEvent(ev)
		}
	default:
		st.held = append(st.held, ev)
		c.fillLocked(ctx, ws, ev.GetChannelId(), st)
	}
}

// fillLocked fetches the events after the channel's last seq and applies them, then anything held.
func (c *Client) fillLocked(ctx context.Context, ws *websocket.Conn, channelID int64, st *channelState) {
	st.filling = true
	c.nextID++
	id := c.nextID
	reply := make(chan *litecomv1.ServerFrame, 1)
	c.waiting[id] = reply
	req := &litecomv1.ClientFrame{RequestId: id, Kind: &litecomv1.ClientFrame_FetchEvents{FetchEvents: &litecomv1.FetchEvents{
		ChannelId: channelID, AfterSeq: st.lastSeq(), Limit: 500,
	}}}
	go func() {
		if err := c.write(ctx, ws, req); err != nil {
			return
		}
		f, ok := <-reply
		c.mu.Lock()
		defer c.mu.Unlock()
		defer c.notifyLocked()
		cur := c.channels[channelID]
		if cur != st || c.ws != ws {
			return
		}
		st.filling = false
		if !ok {
			return
		}
		if f.GetEventBatch() == nil {
			// The fetch failed on a live connection: retry shortly so held events are not
			// stranded when no further event arrives to trigger another fill.
			st.filling = true
			go func() {
				time.Sleep(500 * time.Millisecond)
				c.mu.Lock()
				defer c.mu.Unlock()
				if c.channels[channelID] == st && c.ws == ws && st.filling {
					c.fillLocked(ctx, ws, channelID, st)
				}
			}()
			return
		}
		held := st.held
		st.held = nil
		for _, ev := range f.GetEventBatch().GetEvents() {
			c.applyLocked(ctx, ws, ev)
		}
		for _, ev := range held {
			c.applyLocked(ctx, ws, ev)
		}
		if f.GetEventBatch().GetMore() && !st.filling {
			c.fillLocked(ctx, ws, channelID, st)
		}
	}()
}

func (c *Client) ackLocked(a *litecomv1.SendAck) {
	c.acks[a.GetClientMsgId()] = a
	delete(c.inFlight, a.GetClientMsgId())
	for i, p := range c.outbox {
		if p.id == a.GetClientMsgId() {
			c.outbox = append(c.outbox[:i], c.outbox[i+1:]...)
			return
		}
	}
}

// sendErrorLocked handles an Error replying to a send: retryable errors schedule a resend,
// others drop the message and report it.
func (c *Client) sendErrorLocked(requestID uint64, e *litecomv1.Error) {
	for msgID, rid := range c.inFlight {
		if rid != requestID {
			continue
		}
		delete(c.inFlight, msgID)
		for i, p := range c.outbox {
			if p.id != msgID {
				continue
			}
			switch e.GetCode() {
			case litecomv1.ErrorCode_ERROR_CODE_RATE_LIMITED, litecomv1.ErrorCode_ERROR_CODE_UNAVAILABLE:
				p.retryAt = time.Now().Add(500*time.Millisecond + time.Duration(rand.Int64N(int64(500*time.Millisecond))))
			default:
				c.outbox = append(c.outbox[:i], c.outbox[i+1:]...)
				if c.cfg.OnSendFailed != nil {
					c.cfg.OnSendFailed(msgID, &ServerError{Code: e.GetCode(), Message: e.GetMessage()})
				}
			}
			return
		}
	}
}

// resendLoop sends outbox entries that have no attempt on the current connection, once the
// replay has finished, in outbox order.
func (c *Client) resendLoop(ctx context.Context) {
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		c.mu.Lock()
		ready, ws, changed := c.ready, c.ws, c.changed
		var due []*litecomv1.ClientFrame
		isReady := false
		select {
		case <-ready:
			isReady = true
		default:
		}
		if isReady && ws != nil {
			now := time.Now()
			for _, p := range c.outbox {
				if _, sent := c.inFlight[p.id]; sent {
					continue
				}
				// Nothing overtakes a send waiting to retry, so messages stay in the order sent.
				if now.Before(p.retryAt) {
					break
				}
				c.nextID++
				c.inFlight[p.id] = c.nextID
				due = append(due, &litecomv1.ClientFrame{RequestId: c.nextID, Kind: &litecomv1.ClientFrame_Send{Send: p.send}})
			}
		}
		c.mu.Unlock()
		for _, f := range due {
			if err := c.write(ctx, ws, f); err != nil {
				return
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-changed:
		case <-tick.C:
		}
	}
}

// Send queues a send and returns its client_msg_id. It is delivered exactly once, across
// reconnects, unless the server rejects it (see Config.OnSendFailed).
func (c *Client) Send(s *litecomv1.Send) string {
	if s.GetClientMsgId() == "" {
		s.ClientMsgId = NewClientMsgID()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.outbox = append(c.outbox, &pending{id: s.GetClientMsgId(), send: s})
	c.notifyLocked()
	return s.GetClientMsgId()
}

// Post queues a new message.
func (c *Client) Post(channelID int64, text string) string {
	return c.Send(&litecomv1.Send{ChannelId: channelID, Body: &litecomv1.Send_MessagePosted{MessagePosted: &litecomv1.MessagePosted{Text: text}}})
}

// Request sends a non-send request and waits for its reply. It fails with ErrNotConnected when
// the connection drops first; callers retry.
func (c *Client) Request(ctx context.Context, f *litecomv1.ClientFrame) (*litecomv1.ServerFrame, error) {
	if err := c.WaitReady(ctx); err != nil {
		return nil, err
	}
	c.mu.Lock()
	ws := c.ws
	if ws == nil {
		c.mu.Unlock()
		return nil, ErrNotConnected
	}
	c.nextID++
	f.RequestId = c.nextID
	reply := make(chan *litecomv1.ServerFrame, 1)
	c.waiting[f.RequestId] = reply
	c.mu.Unlock()
	if err := c.write(ctx, ws, f); err != nil {
		return nil, ErrNotConnected
	}
	select {
	case r, ok := <-reply:
		if !ok {
			return nil, ErrNotConnected
		}
		if e := r.GetError(); e != nil {
			return nil, &ServerError{Code: e.GetCode(), Message: e.GetMessage()}
		}
		return r, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// WaitReady blocks until a connection is established and its replay has been applied.
func (c *Client) WaitReady(ctx context.Context) error {
	for {
		c.mu.Lock()
		ready, changed := c.ready, c.changed
		c.mu.Unlock()
		select {
		case <-ready:
			return nil
		case <-changed:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// WaitFor blocks until cond (called with the client's state locked) returns true.
func (c *Client) WaitFor(ctx context.Context, cond func(View) bool) error {
	for {
		c.mu.Lock()
		ok := cond(View{c})
		changed := c.changed
		c.mu.Unlock()
		if ok {
			return nil
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// View reads client state inside WaitFor or Inspect.
type View struct{ c *Client }

func (v View) User() *litecomv1.User { return v.c.user }
func (v View) Cursor() int64         { return v.c.cursor }
func (v View) Pending() int          { return len(v.c.outbox) }

// Channels returns the ids of the channels the user belongs to.
func (v View) Channels() []int64 {
	ids := make([]int64, 0, len(v.c.channels))
	for id := range v.c.channels {
		ids = append(ids, id)
	}
	return ids
}

func (v View) Membership(channelID int64) *litecomv1.Membership {
	if st := v.c.channels[channelID]; st != nil {
		return st.membership
	}
	return nil
}

// Log returns the channel's events held locally, in seq order. Do not modify it.
func (v View) Log(channelID int64) []*litecomv1.Event {
	if st := v.c.channels[channelID]; st != nil {
		return st.log
	}
	return nil
}

// ChannelDebug describes a channel's sync state, for diagnosing a client that is behind.
func (v View) ChannelDebug(channelID int64) string {
	st := v.c.channels[channelID]
	if st == nil {
		return "not a member"
	}
	return fmt.Sprintf("local last seq %d, membership last seq %d, filling %v, %d held", st.lastSeq(), st.membership.GetChannel().GetLastSeq(), st.filling, len(st.held))
}

func (v View) Ack(clientMsgID string) *litecomv1.SendAck { return v.c.acks[clientMsgID] }

// Inspect calls fn with the client's state locked.
func (c *Client) Inspect(fn func(View)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	fn(View{c})
}
