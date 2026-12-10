// Package rtctest is a WebRTC client for tests: a Pion peer that answers the server's offers,
// sends a synthetic microphone track with audio levels, and counts what it receives.
package rtctest

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/rtp"
	"github.com/pion/sdp/v3"
	"github.com/pion/webrtc/v4"

	litecomv1 "github.com/dankennedy/litecom/gen/litecom/v1"
)

type Client struct {
	t      testing.TB
	callID string
	PC     *webrtc.PeerConnection
	mic    *webrtc.TrackLocalStaticRTP
	send   func(*litecomv1.RtcSignal)
	// closing is set when the test ends, after which signalling still in flight is ignored.
	closing atomic.Bool

	mu       sync.Mutex
	received map[string]int // stream id -> packets
	total    int
	offers   int
	// levelID, seq and ts are the microphone's packet state, used by SendPacket only.
	levelID uint8
	seq     uint16
	ts      uint32
	closed  string
	changed chan struct{}
}

// Options choose the network the client may use.
type Options struct {
	// TCPOnly restricts the client to ICE over TCP, as on a network that blocks UDP.
	TCPOnly bool
}

// New creates a client that sends its signalling with send.
func New(t testing.TB, callID string, opts Options, send func(*litecomv1.RtcSignal)) *Client {
	t.Helper()
	m := &webrtc.MediaEngine{}
	if err := m.RegisterCodec(webrtc.RTPCodecParameters{
		RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2, SDPFmtpLine: "minptime=10;useinbandfec=1"},
		PayloadType:        111,
	}, webrtc.RTPCodecTypeAudio); err != nil {
		t.Fatal(err)
	}
	if err := m.RegisterHeaderExtension(webrtc.RTPHeaderExtensionCapability{URI: sdp.AudioLevelURI}, webrtc.RTPCodecTypeAudio); err != nil {
		t.Fatal(err)
	}
	reg := &interceptor.Registry{}
	if err := webrtc.RegisterDefaultInterceptors(m, reg); err != nil {
		t.Fatal(err)
	}
	se := webrtc.SettingEngine{}
	se.SetIncludeLoopbackCandidate(true)
	if opts.TCPOnly {
		se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeTCP4})
	} else {
		se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	}
	api := webrtc.NewAPI(webrtc.WithMediaEngine(m), webrtc.WithSettingEngine(se), webrtc.WithInterceptorRegistry(reg))
	pc, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	mic, err := webrtc.NewTrackLocalStaticRTP(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2}, "mic", "local")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pc.AddTrack(mic); err != nil {
		t.Fatal(err)
	}
	c := &Client{t: t, callID: callID, PC: pc, mic: mic, send: send, received: map[string]int{}, changed: make(chan struct{})}
	pc.OnTrack(func(remote *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		for {
			if _, _, err := remote.ReadRTP(); err != nil {
				return
			}
			c.mu.Lock()
			c.received[remote.StreamID()]++
			c.total++
			c.notifyLocked()
			c.mu.Unlock()
		}
	})
	t.Cleanup(func() {
		c.closing.Store(true)
		pc.Close()
	})
	return c
}

func (c *Client) notifyLocked() {
	close(c.changed)
	c.changed = make(chan struct{})
}

// Connect asks the server for a media session.
func (c *Client) Connect() {
	c.send(&litecomv1.RtcSignal{CallId: c.callID, Kind: &litecomv1.RtcSignal_Connect{Connect: &litecomv1.RtcConnect{}}})
}

// Handle applies signalling from the server: it answers offers and records closes.
func (c *Client) Handle(sig *litecomv1.RtcSignal) {
	fail := func(format string, args ...any) {
		if !c.closing.Load() {
			c.t.Errorf(format, args...)
		}
	}
	switch k := sig.GetKind().(type) {
	case *litecomv1.RtcSignal_Description:
		if err := c.PC.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: k.Description.GetSdp()}); err != nil {
			fail("applying offer: %v", err)
			return
		}
		answer, err := c.PC.CreateAnswer(nil)
		if err != nil {
			fail("creating answer: %v", err)
			return
		}
		gathered := webrtc.GatheringCompletePromise(c.PC)
		if err := c.PC.SetLocalDescription(answer); err != nil {
			fail("setting answer: %v", err)
			return
		}
		<-gathered
		c.mu.Lock()
		c.offers++
		c.notifyLocked()
		c.mu.Unlock()
		c.send(&litecomv1.RtcSignal{CallId: c.callID, Kind: &litecomv1.RtcSignal_Description{Description: &litecomv1.RtcDescription{
			Type: litecomv1.RtcDescriptionType_RTC_DESCRIPTION_TYPE_ANSWER, Sdp: c.PC.LocalDescription().SDP,
		}}})
	case *litecomv1.RtcSignal_Closed:
		c.mu.Lock()
		c.closed = k.Closed.GetReason()
		c.notifyLocked()
		c.mu.Unlock()
	}
}

// Speak sends a 20 ms Opus-sized packet every 20 ms at the given audio level (0 loudest, 127
// silent) until ctx ends.
func (c *Client) Speak(ctx context.Context, level uint8) {
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			c.SendPacket(level)
		}
	}
}

// SendPacket sends one Opus-sized packet with the given audio level. It is not safe to call
// from more than one goroutine.
func (c *Client) SendPacket(level uint8) {
	if c.levelID == 0 {
		for _, tr := range c.PC.GetTransceivers() {
			if tr.Sender() == nil || tr.Sender().Track() != c.mic {
				continue
			}
			for _, ext := range tr.Sender().GetParameters().HeaderExtensions {
				if ext.URI == sdp.AudioLevelURI {
					c.levelID = uint8(ext.ID)
				}
			}
		}
	}
	c.seq++
	c.ts += 960
	pkt := &rtp.Packet{Header: rtp.Header{Version: 2, SequenceNumber: c.seq, Timestamp: c.ts}, Payload: make([]byte, 60)}
	if c.levelID != 0 {
		ext, _ := rtp.AudioLevelExtension{Level: level, Voice: level <= 50}.Marshal()
		_ = pkt.SetExtension(c.levelID, ext)
	}
	_ = c.mic.WriteRTP(pkt)
}

// Total returns the packets received from all streams.
func (c *Client) Total() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.total
}

// WaitFor blocks until cond holds for the counts of received packets by stream id, the number
// of offers answered and the last close reason.
func (c *Client) WaitFor(ctx context.Context, what string, cond func(received map[string]int, offers int, closed string) bool) {
	c.t.Helper()
	for {
		c.mu.Lock()
		ok, ch := cond(c.received, c.offers, c.closed), c.changed
		c.mu.Unlock()
		if ok {
			return
		}
		select {
		case <-ch:
		case <-ctx.Done():
			c.mu.Lock()
			defer c.mu.Unlock()
			c.t.Fatalf("waiting for %s: received %v, %d offers, closed %q, state %s", what, c.received, c.offers, c.closed, c.PC.ConnectionState())
		}
	}
}

// Received returns the packets received from a stream.
func (c *Client) Received(stream string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.received[stream]
}
