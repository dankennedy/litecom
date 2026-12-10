package chat_test

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	litecomv1 "github.com/dankennedy/litecom/gen/litecom/v1"
	"github.com/dankennedy/litecom/internal/chat"
	"github.com/dankennedy/litecom/internal/rtc"
	"github.com/dankennedy/litecom/internal/rtc/rtctest"
)

// mediaPump owns a client's incoming frames once media starts: it hands signalling to the
// WebRTC client and keeps the latest call state and active speakers.
type mediaPump struct {
	mu       sync.Mutex
	state    *litecomv1.CallState
	speakers []int64
	changed  chan struct{}
}

func pump(c *client, peer func() *rtctest.Client) *mediaPump {
	m := &mediaPump{changed: make(chan struct{})}
	go func() {
		for f := range c.frames {
			if sig := f.GetRtcSignal(); sig != nil {
				go peer().Handle(sig)
				continue
			}
			m.mu.Lock()
			if st := f.GetCallState(); st != nil {
				m.state = st
			}
			if sp := f.GetActiveSpeakers(); sp != nil {
				m.speakers = sp.GetUserIds()
			}
			close(m.changed)
			m.changed = make(chan struct{})
			m.mu.Unlock()
		}
	}()
	return m
}

func (m *mediaPump) waitFor(ctx context.Context, t *testing.T, what string, cond func(st *litecomv1.CallState, speakers []int64) bool) {
	t.Helper()
	for {
		m.mu.Lock()
		ok, ch := cond(m.state, m.speakers), m.changed
		m.mu.Unlock()
		if ok {
			return
		}
		select {
		case <-ch:
		case <-ctx.Done():
			t.Fatalf("waiting for %s: state %v, speakers %v", what, m.state, m.speakers)
		}
	}
}

func rtcFrame(sig *litecomv1.RtcSignal) *litecomv1.ClientFrame {
	return &litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_RtcSignal{RtcSignal: sig}}
}

func TestCallMediaEndToEnd(t *testing.T) {
	sfu, err := rtc.New(rtc.Config{TCPPort: -1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sfu.Close)
	e := newEnv(t, chat.Config{Media: sfu}, "bob")
	sfu.SetSink(e.chat.MediaEvents())
	root, bob := e.connect("root", 0, false), e.connect("bob", 0, false)
	ch := root.createChannel("standup", litecomv1.ChannelKind_CHANNEL_KIND_PUBLIC)
	bob.join(ch)
	id := root.callReply(startCall(ch, false)).GetCall().GetId()
	bob.callReply(joinCall(id))

	// A connection outside the call cannot signal for it.
	rootLaptop := e.connect("root", 0, false)
	rootLaptop.expectError(rootLaptop.send(rtcFrame(&litecomv1.RtcSignal{CallId: id, Kind: &litecomv1.RtcSignal_Connect{Connect: &litecomv1.RtcConnect{}}})),
		litecomv1.ErrorCode_ERROR_CODE_INVALID)

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	peers := map[string]*rtctest.Client{}
	var mu sync.Mutex
	pumps := map[string]*mediaPump{}
	for name, c := range map[string]*client{"root": root, "bob": bob} {
		pumps[name] = pump(c, func() *rtctest.Client { mu.Lock(); defer mu.Unlock(); return peers[name] })
		p := rtctest.New(t, id, rtctest.Options{}, func(sig *litecomv1.RtcSignal) { c.send(rtcFrame(sig)) })
		mu.Lock()
		peers[name] = p
		mu.Unlock()
		p.Connect()
	}
	go peers["root"].Speak(ctx, 15)
	go peers["bob"].Speak(ctx, 127)

	peers["bob"].WaitFor(ctx, "root's audio", func(rx map[string]int, _ int, _ string) bool { return rx[fmt.Sprintf("u%d", e.ids["root"])] > 20 })
	peers["root"].WaitFor(ctx, "bob's audio", func(rx map[string]int, _ int, _ string) bool { return rx[fmt.Sprintf("u%d", e.ids["bob"])] > 20 })
	pumps["bob"].waitFor(ctx, t, "both media sessions shown connected", func(st *litecomv1.CallState, _ []int64) bool {
		return st != nil && len(st.GetParticipants()) == 2 && st.GetParticipants()[0].GetMedia() && st.GetParticipants()[1].GetMedia()
	})
	pumps["bob"].waitFor(ctx, t, "root speaking", func(_ *litecomv1.CallState, sp []int64) bool { return slices.Equal(sp, []int64{e.ids["root"]}) })

	// Leaving the call ends the leaver's media; the other stops receiving it.
	root.send(leaveCall(id))
	pumps["bob"].waitFor(ctx, t, "root gone", func(st *litecomv1.CallState, _ []int64) bool { return len(st.GetParticipants()) == 1 })
	peers["bob"].WaitFor(ctx, "renegotiation", func(_ map[string]int, offers int, _ string) bool { return offers >= 3 })
	before := peers["bob"].Received(fmt.Sprintf("u%d", e.ids["root"]))
	time.Sleep(300 * time.Millisecond)
	if after := peers["bob"].Received(fmt.Sprintf("u%d", e.ids["root"])); after != before {
		t.Fatalf("bob still received root's audio after root left: %d then %d", before, after)
	}
	bob.send(leaveCall(id))
	deadline := time.Now().Add(5 * time.Second)
	for sfu.Rooms() != 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if sfu.Rooms() != 0 {
		t.Fatal("the call's media state outlived the call")
	}
}

func TestSignalWithoutMediaRelay(t *testing.T) {
	e := newEnv(t, chat.Config{}, "bob")
	root := e.connect("root", 0, false)
	ch := root.createChannel("standup", litecomv1.ChannelKind_CHANNEL_KIND_PUBLIC)
	id := root.callReply(startCall(ch, false)).GetCall().GetId()
	root.expectError(root.send(rtcFrame(&litecomv1.RtcSignal{CallId: id, Kind: &litecomv1.RtcSignal_Connect{Connect: &litecomv1.RtcConnect{}}})),
		litecomv1.ErrorCode_ERROR_CODE_UNAVAILABLE)
}
