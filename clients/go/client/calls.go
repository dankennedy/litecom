package client

import (
	"context"
	"errors"

	"github.com/coder/websocket"

	litecomv1 "github.com/dankennedy/litecom/gen/litecom/v1"
)

// Call signalling (plan 006). The client keeps the latest state of every active call in the
// user's channels and the calls ringing the user. After a reconnect it rejoins the call it was
// in, as the protocol requires within the server's grace period.

type callState struct {
	enabled bool
	active  map[string]*litecomv1.CallState
	ringing map[string]*litecomv1.CallRinging
	// mine is the call this client joined, empty when none.
	mine string
}

// callFrameLocked applies a call frame, pushed or a reply, and reports whether it was one.
func (c *Client) callFrameLocked(f *litecomv1.ServerFrame) bool {
	switch k := f.GetKind().(type) {
	case *litecomv1.ServerFrame_CallState:
		id := k.CallState.GetCall().GetId()
		if k.CallState.GetEnded() {
			delete(c.calls.active, id)
			delete(c.calls.ringing, id)
			if c.calls.mine == id {
				c.calls.mine = ""
			}
		} else {
			c.calls.active[id] = k.CallState
		}
	case *litecomv1.ServerFrame_CallRinging:
		c.calls.ringing[k.CallRinging.GetCall().GetId()] = k.CallRinging
	case *litecomv1.ServerFrame_CallRingStopped:
		delete(c.calls.ringing, k.CallRingStopped.GetCallId())
	case *litecomv1.ServerFrame_CallLeft:
		if c.calls.mine == k.CallLeft.GetCallId() {
			c.calls.mine = ""
		}
	default:
		return false
	}
	if c.cfg.OnCall != nil {
		c.cfg.OnCall(f)
	}
	return true
}

// callWelcomeLocked resets call state; the server sends the current calls after Welcome.
func (c *Client) callWelcomeLocked(w *litecomv1.Welcome) {
	c.calls.enabled = w.GetCallsEnabled()
	clear(c.calls.active)
	clear(c.calls.ringing)
}

// rejoinCallLocked sends JoinCall for the call this client was in before reconnecting. If the
// call ended meanwhile, the server answers not found and the client forgets it.
func (c *Client) rejoinCallLocked(ctx context.Context, ws *websocket.Conn) {
	id := c.calls.mine
	if id == "" {
		return
	}
	c.nextID++
	rid := c.nextID
	reply := make(chan *litecomv1.ServerFrame, 1)
	c.waiting[rid] = reply
	req := &litecomv1.ClientFrame{RequestId: rid, Kind: &litecomv1.ClientFrame_JoinCall{JoinCall: &litecomv1.JoinCall{CallId: id}}}
	go func() {
		if err := c.write(ctx, ws, req); err != nil {
			return
		}
		f, ok := <-reply
		if !ok || f.GetError() == nil {
			return
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		defer c.notifyLocked()
		if c.calls.mine == id && f.GetError().GetCode() == litecomv1.ErrorCode_ERROR_CODE_NOT_FOUND {
			c.calls.mine = ""
			if c.cfg.OnCall != nil {
				c.cfg.OnCall(&litecomv1.ServerFrame{Kind: &litecomv1.ServerFrame_CallLeft{CallLeft: &litecomv1.CallLeft{
					CallId: id, Reason: litecomv1.CallLeftReason_CALL_LEFT_REASON_ENDED,
				}}})
			}
		}
	}()
}

func (c *Client) callRequest(ctx context.Context, f *litecomv1.ClientFrame) (*litecomv1.CallState, error) {
	r, err := c.Request(ctx, f)
	if err != nil {
		return nil, err
	}
	st := r.GetCallState()
	if st == nil {
		return nil, errors.New("client: expected CallState")
	}
	c.mu.Lock()
	c.calls.mine = st.GetCall().GetId()
	c.mu.Unlock()
	return st, nil
}

// StartCall starts a call in the channel, or joins its active call.
func (c *Client) StartCall(ctx context.Context, channelID int64, video bool) (*litecomv1.CallState, error) {
	return c.callRequest(ctx, &litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_StartCall{StartCall: &litecomv1.StartCall{ChannelId: channelID, Video: video}}})
}

// JoinCall joins a call, answering it if it rings.
func (c *Client) JoinCall(ctx context.Context, callID string) (*litecomv1.CallState, error) {
	return c.callRequest(ctx, &litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_JoinCall{JoinCall: &litecomv1.JoinCall{CallId: callID}}})
}

// LeaveCall leaves a call.
func (c *Client) LeaveCall(ctx context.Context, callID string) error {
	c.mu.Lock()
	if c.calls.mine == callID {
		c.calls.mine = ""
	}
	c.mu.Unlock()
	_, err := c.Request(ctx, &litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_LeaveCall{LeaveCall: &litecomv1.LeaveCall{CallId: callID}}})
	return err
}

// DeclineCall stops a call ringing on all the user's devices.
func (c *Client) DeclineCall(ctx context.Context, callID string) error {
	_, err := c.Request(ctx, &litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_DeclineCall{DeclineCall: &litecomv1.DeclineCall{CallId: callID}}})
	return err
}

// SetCallMedia reports what this participant is sending.
func (c *Client) SetCallMedia(ctx context.Context, callID string, audio, video, screen bool) error {
	_, err := c.Request(ctx, &litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_SetCallMedia{SetCallMedia: &litecomv1.SetCallMedia{
		CallId: callID, Audio: audio, Video: video, Screen: screen,
	}}})
	return err
}

// CallsEnabled reports whether the server allows calls.
func (v View) CallsEnabled() bool { return v.c.calls.enabled }

// Call returns the latest state of an active call in one of the user's channels, or nil.
func (v View) Call(callID string) *litecomv1.CallState { return v.c.calls.active[callID] }

// CallIn returns the active call in a channel, or nil.
func (v View) CallIn(channelID int64) *litecomv1.CallState {
	for _, st := range v.c.calls.active {
		if st.GetCall().GetChannelId() == channelID {
			return st
		}
	}
	return nil
}

// Ringing returns the calls ringing the user. Do not modify it.
func (v View) Ringing() map[string]*litecomv1.CallRinging { return v.c.calls.ringing }

// MyCall returns the id of the call this client is in, or "".
func (v View) MyCall() string { return v.c.calls.mine }
