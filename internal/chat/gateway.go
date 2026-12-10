package chat

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/time/rate"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	litecomv1 "github.com/dankennedy/litecom/gen/litecom/v1"
	"github.com/dankennedy/litecom/internal/apierr"
	"github.com/dankennedy/litecom/internal/auth"
	"github.com/dankennedy/litecom/internal/store"
)

const (
	SubprotocolProto = "litecom.v1.proto"
	SubprotocolJSON  = "litecom.v1.json"

	// CloseUnauthenticated is the WebSocket close code for a missing, invalid or expired session.
	// Clients stop reconnecting on it; every other close is worth a retry.
	CloseUnauthenticated websocket.StatusCode = 4001

	maxFrameBytes = 64 << 10
	helloTimeout  = 10 * time.Second
	writeTimeout  = 10 * time.Second
	pingInterval  = 30 * time.Second
	replayBatch   = 500
)

// ServeHTTP upgrades GET /v1/ws to a client connection.
func (s *Service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{SubprotocolProto, SubprotocolJSON}})
	if err != nil {
		return
	}
	defer ws.CloseNow()
	json := ws.Subprotocol() == SubprotocolJSON
	if !json && ws.Subprotocol() != SubprotocolProto {
		ws.Close(websocket.StatusPolicyViolation, "offer subprotocol "+SubprotocolProto+" or "+SubprotocolJSON)
		return
	}
	ws.SetReadLimit(maxFrameBytes)

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	c, u, err := s.handshake(ctx, ws, json)
	if err != nil {
		code, reason := websocket.StatusInternalError, "internal error"
		if e := apierr.As(err); e != nil {
			code, reason = websocket.StatusPolicyViolation, e.Message
			if e.Code == litecomv1.ErrorCode_ERROR_CODE_UNAUTHENTICATED {
				code = CloseUnauthenticated
			}
		}
		ws.Close(code, reason)
		return
	}
	defer s.hub.unregister(c)
	defer s.callConnClosed(c)

	go s.writeLoop(ctx, ws, c)
	go s.pingLoop(ctx, ws, c)
	go s.readLoop(ctx, ws, c, u)

	select {
	case <-c.closed:
	case <-s.stopped:
		c.kill("server shutting down")
	}
	cancel()
	status := websocket.StatusNormalClosure
	if c.reason == "server shutting down" {
		status = websocket.StatusGoingAway
	}
	ws.Close(status, c.reason)
}

// handshake authenticates the Hello, registers the connection, sends Welcome and replays missed
// events. Registering before reading head_pos means every event after head_pos is already queued
// for live delivery; the writer skips queued events the replay covered (plan 002 §5).
func (s *Service) handshake(ctx context.Context, ws *websocket.Conn, json bool) (*conn, store.User, error) {
	helloCtx, cancel := context.WithTimeout(ctx, helloTimeout)
	defer cancel()
	var first litecomv1.ClientFrame
	if err := readFrame(helloCtx, ws, json, &first); err != nil {
		return nil, store.User{}, apierr.Invalid("expected Hello")
	}
	hello := first.GetHello()
	if hello == nil {
		return nil, store.User{}, apierr.Invalid("the first frame must be Hello")
	}
	u, err := s.auth.Authenticate(ctx, hello.GetSessionToken())
	if err != nil {
		return nil, store.User{}, err
	}
	c := newConn(u.ID, auth.HashToken(hello.GetSessionToken()), json)
	s.hub.register(c)
	s.callSnapshot(c)
	fail := func(err error) (*conn, store.User, error) {
		s.hub.unregister(c)
		return nil, store.User{}, err
	}

	head, err := s.store.HeadPos(ctx)
	if err != nil {
		return fail(err)
	}
	chans, members, err := s.store.ChannelsForUser(ctx, u.ID)
	if err != nil {
		return fail(err)
	}
	welcome := &litecomv1.Welcome{User: UserProto(u), ServerVersion: s.cfg.Version, HeadPos: head, Presence: s.hub.presenceSnapshot(), CallsEnabled: !s.cfg.CallsDisabled}
	for i, ch := range chans {
		welcome.Memberships = append(welcome.Memberships, s.membershipProto(ch, members[i]))
	}
	after := hello.GetResumeAfterPos()
	welcome.ResumeTruncated = !hello.GetSkipReplay() && (after > head || head-after > s.cfg.ReplayLimit)
	if hello.GetSkipReplay() {
		after = head
	}
	reply := &litecomv1.ServerFrame{RequestId: first.GetRequestId(), Kind: &litecomv1.ServerFrame_Welcome{Welcome: welcome}}
	if err := writeFrame(ctx, ws, json, reply); err != nil {
		return fail(err)
	}

	// Replay batches answer the Hello (same request_id), so a client can tell them from live
	// events; the last has more=false, and is sent even when empty, to mark the end.
	if !welcome.ResumeTruncated {
		for {
			evs, err := s.store.EventsSince(ctx, u.ID, after, replayBatch)
			if err != nil {
				return fail(err)
			}
			batch := &litecomv1.EventBatch{}
			for _, ev := range evs {
				if ev.Pos > head {
					break
				}
				pe, err := decodeEvent(ev)
				if err != nil {
					return fail(err)
				}
				batch.Events = append(batch.Events, pe)
				after = ev.Pos
			}
			batch.More = len(batch.Events) == replayBatch && after < head
			frame := &litecomv1.ServerFrame{RequestId: first.GetRequestId(), Kind: &litecomv1.ServerFrame_EventBatch{EventBatch: batch}}
			if err := writeFrame(ctx, ws, json, frame); err != nil {
				return fail(err)
			}
			if !batch.More {
				break
			}
		}
	}
	c.replayedTo = head
	return c, u, nil
}

func (s *Service) writeLoop(ctx context.Context, ws *websocket.Conn, c *conn) {
	for {
		select {
		case <-c.closed:
			return
		case <-ctx.Done():
			return
		case o := <-c.queue:
			if o.pos != 0 && o.pos <= c.replayedTo {
				continue
			}
			wctx, cancel := context.WithTimeout(ctx, writeTimeout)
			err := ws.Write(wctx, messageType(c.json), o.frame.bytes(c.json))
			cancel()
			if err != nil {
				c.kill("write failed")
				return
			}
		}
	}
}

// pingLoop closes connections that stop answering, which TCP alone can take hours to notice.
func (s *Service) pingLoop(ctx context.Context, ws *websocket.Conn, c *conn) {
	t := time.NewTicker(pingInterval)
	defer t.Stop()
	for {
		select {
		case <-c.closed:
			return
		case <-ctx.Done():
			return
		case <-t.C:
			pctx, cancel := context.WithTimeout(ctx, pingInterval)
			err := ws.Ping(pctx)
			cancel()
			if err != nil {
				c.kill("ping timeout")
				return
			}
		}
	}
}

func (s *Service) readLoop(ctx context.Context, ws *websocket.Conn, c *conn, u store.User) {
	limiter := rate.NewLimiter(rate.Limit(s.cfg.SendRate), s.cfg.SendBurst)
	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			var ce websocket.CloseError
			if errors.As(err, &ce) || errors.Is(err, context.Canceled) {
				c.kill("closed by client")
			} else {
				c.kill("connection lost")
			}
			return
		}
		var f litecomv1.ClientFrame
		if err := unmarshalFrame(data, c.json, &f); err != nil {
			c.reply(0, errorFrame(apierr.Invalid("malformed frame")))
			continue
		}
		// Sends over the rate are delayed, not rejected. Rejecting one while accepting the next
		// would let a client's messages overtake each other when it retries; waiting keeps them
		// in order and pushes back on a flooding client through TCP.
		if f.GetSend() != nil || f.GetRunCommand() != nil || f.GetStartCall() != nil || f.GetJoinCall() != nil || f.GetDeclineCall() != nil {
			if err := limiter.Wait(ctx); err != nil {
				return
			}
		}
		if err := s.handle(ctx, c, u, &f); err != nil {
			e := apierr.As(err)
			if e == nil {
				if ctx.Err() != nil {
					return
				}
				s.log.Error("request failed", "user_id", u.ID, "error", err)
				e = apierr.New(litecomv1.ErrorCode_ERROR_CODE_UNAVAILABLE, "internal error; retry")
			}
			c.reply(f.GetRequestId(), errorFrame(e))
		}
	}
}

func (s *Service) handle(ctx context.Context, c *conn, u store.User, f *litecomv1.ClientFrame) error {
	id := f.GetRequestId()
	switch k := f.GetKind().(type) {
	case *litecomv1.ClientFrame_Send:
		return s.send(ctx, c, id, u, k.Send)
	case *litecomv1.ClientFrame_FetchEvents:
		return s.replyWith(c, id)(s.fetchEvents(ctx, u, k.FetchEvents))
	case *litecomv1.ClientFrame_MarkRead:
		return s.markRead(ctx, c, id, u, k.MarkRead)
	case *litecomv1.ClientFrame_Ping:
		c.reply(id, &litecomv1.ServerFrame{Kind: &litecomv1.ServerFrame_Pong{Pong: &litecomv1.Pong{}}})
		return nil
	case *litecomv1.ClientFrame_CreateChannel:
		return s.createChannel(ctx, c, id, u, k.CreateChannel)
	case *litecomv1.ClientFrame_JoinChannel:
		return s.joinChannel(ctx, c, id, u, k.JoinChannel.GetChannelId())
	case *litecomv1.ClientFrame_LeaveChannel:
		return s.leaveChannel(ctx, c, id, u, k.LeaveChannel.GetChannelId())
	case *litecomv1.ClientFrame_AddMembers:
		return s.addMembers(ctx, c, id, u, k.AddMembers)
	case *litecomv1.ClientFrame_OpenDirect:
		return s.openDirect(ctx, c, id, u, k.OpenDirect)
	case *litecomv1.ClientFrame_UpdateChannel:
		return s.updateChannel(ctx, c, id, u, k.UpdateChannel)
	case *litecomv1.ClientFrame_FetchThread:
		return s.replyWith(c, id)(s.fetchThread(ctx, u, k.FetchThread))
	case *litecomv1.ClientFrame_SetNotifyLevel:
		return s.setNotifyLevel(ctx, c, id, u, k.SetNotifyLevel)
	case *litecomv1.ClientFrame_UpdateProfile:
		return s.updateProfile(ctx, c, id, u, k.UpdateProfile)
	case *litecomv1.ClientFrame_RunCommand:
		return s.runCommand(ctx, c, id, u, k.RunCommand)
	case *litecomv1.ClientFrame_ListPins:
		return s.replyWith(c, id)(s.listPins(ctx, u, k.ListPins))
	case *litecomv1.ClientFrame_ListThreads:
		return s.replyWith(c, id)(s.listThreads(ctx, u))
	case *litecomv1.ClientFrame_MarkThreadRead:
		return s.markThreadRead(ctx, c, id, u, k.MarkThreadRead)
	case *litecomv1.ClientFrame_SetThreadFollow:
		return s.setThreadFollow(ctx, c, id, u, k.SetThreadFollow)
	case *litecomv1.ClientFrame_SetRetention:
		return s.setRetention(ctx, c, id, u, k.SetRetention)
	case *litecomv1.ClientFrame_Search:
		return s.replyWith(c, id)(s.search(ctx, u, k.Search))
	case *litecomv1.ClientFrame_SetTyping:
		return s.typing(c, u, k.SetTyping)
	case *litecomv1.ClientFrame_StartCall:
		return s.startCall(ctx, c, id, u, k.StartCall)
	case *litecomv1.ClientFrame_JoinCall:
		return s.joinCall(ctx, c, id, u, k.JoinCall)
	case *litecomv1.ClientFrame_LeaveCall:
		return s.leaveCall(ctx, c, id, u, k.LeaveCall)
	case *litecomv1.ClientFrame_DeclineCall:
		return s.declineCall(ctx, c, id, u, k.DeclineCall)
	case *litecomv1.ClientFrame_SetCallMedia:
		return s.setCallMedia(ctx, c, id, u, k.SetCallMedia)
	case *litecomv1.ClientFrame_RtcSignal:
		return s.rtcSignal(ctx, c, id, u, k.RtcSignal)
	case *litecomv1.ClientFrame_ListCommands:
		c.reply(id, &litecomv1.ServerFrame{Kind: &litecomv1.ServerFrame_CommandList{CommandList: &litecomv1.CommandList{Commands: s.commandList()}}})
		return nil
	case *litecomv1.ClientFrame_ListChannels:
		return s.replyWith(c, id)(s.listChannels(ctx))
	case *litecomv1.ClientFrame_ListUsers:
		return s.replyWith(c, id)(s.listUsers(ctx))
	case *litecomv1.ClientFrame_SetPresence:
		p := k.SetPresence.GetPresence()
		if p != litecomv1.Presence_PRESENCE_ONLINE && p != litecomv1.Presence_PRESENCE_AWAY {
			return apierr.Invalid("presence must be online or away")
		}
		s.hub.setPresence(u.ID, p)
		c.reply(id, &litecomv1.ServerFrame{Kind: &litecomv1.ServerFrame_Ok{Ok: &litecomv1.Ok{}}})
		return nil
	case *litecomv1.ClientFrame_Hello:
		return apierr.Invalid("already said hello")
	default:
		return apierr.Invalid("unknown request")
	}
}

func (s *Service) replyWith(c *conn, requestID uint64) func(*litecomv1.ServerFrame, error) error {
	return func(f *litecomv1.ServerFrame, err error) error {
		if err != nil {
			return err
		}
		c.reply(requestID, f)
		return nil
	}
}

func errorFrame(e *apierr.Error) *litecomv1.ServerFrame {
	return &litecomv1.ServerFrame{Kind: &litecomv1.ServerFrame_Error{Error: &litecomv1.Error{Code: e.Code, Message: e.Message}}}
}

func messageType(json bool) websocket.MessageType {
	if json {
		return websocket.MessageText
	}
	return websocket.MessageBinary
}

func readFrame(ctx context.Context, ws *websocket.Conn, json bool, f *litecomv1.ClientFrame) error {
	_, data, err := ws.Read(ctx)
	if err != nil {
		return err
	}
	return unmarshalFrame(data, json, f)
}

func unmarshalFrame(data []byte, json bool, f *litecomv1.ClientFrame) error {
	if json {
		return protojson.Unmarshal(data, f)
	}
	return proto.Unmarshal(data, f)
}

func writeFrame(ctx context.Context, ws *websocket.Conn, json bool, f *litecomv1.ServerFrame) error {
	wctx, cancel := context.WithTimeout(ctx, writeTimeout)
	defer cancel()
	return ws.Write(wctx, messageType(json), newFrame(f).bytes(json))
}
