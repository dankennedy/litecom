package rtc_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	litecomv1 "github.com/dankennedy/litecom/gen/litecom/v1"
	"github.com/dankennedy/litecom/internal/rtc"
	"github.com/dankennedy/litecom/internal/rtc/rtctest"
)

// sink delivers the SFU's signalling to test clients asynchronously, as the WebSocket would.
type sink struct {
	mu        sync.Mutex
	clients   map[int64]*rtctest.Client
	queue     chan func()
	connected map[int64]bool
	speakers  [][]int64
	changed   chan struct{}
}

func newSink(t testing.TB) *sink {
	s := &sink{clients: map[int64]*rtctest.Client{}, queue: make(chan func(), 1000), connected: map[int64]bool{}, changed: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() {
		for {
			select {
			case fn := <-s.queue:
				fn()
			case <-ctx.Done():
				return
			}
		}
	}()
	return s
}

func (s *sink) Signal(callID string, userID int64, sig *litecomv1.RtcSignal) {
	s.mu.Lock()
	c := s.clients[userID]
	s.mu.Unlock()
	if c != nil {
		s.queue <- func() { c.Handle(sig) }
	}
}

func (s *sink) MediaConnected(callID string, userID int64, connected bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.connected[userID] = connected
	close(s.changed)
	s.changed = make(chan struct{})
}

func (s *sink) ActiveSpeakers(callID string, userIDs []int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.speakers = append(s.speakers, slices.Clone(userIDs))
	close(s.changed)
	s.changed = make(chan struct{})
}

func (s *sink) waitFor(ctx context.Context, t testing.TB, what string, cond func() bool) {
	t.Helper()
	for {
		s.mu.Lock()
		ok, ch := cond(), s.changed
		s.mu.Unlock()
		if ok {
			return
		}
		select {
		case <-ch:
		case <-ctx.Done():
			t.Fatalf("waiting for %s: connected %v, speakers %v", what, s.connected, s.speakers)
		}
	}
}

func newSFU(t testing.TB, tcpPort int, publicIPs ...string) (*rtc.SFU, *sink) {
	t.Helper()
	sfu, err := rtc.New(rtc.Config{TCPPort: tcpPort, PublicIPs: publicIPs})
	if err != nil {
		t.Fatal(err)
	}
	s := newSink(t)
	sfu.SetSink(s)
	t.Cleanup(sfu.Close)
	return sfu, s
}

func (s *sink) join(t testing.TB, sfu *rtc.SFU, callID string, userID int64, opts rtctest.Options) *rtctest.Client {
	c := rtctest.New(t, callID, opts, func(sig *litecomv1.RtcSignal) {
		if err := sfu.Signal(callID, userID, sig); err != nil {
			t.Errorf("user %d signal: %v", userID, err)
		}
	})
	s.mu.Lock()
	s.clients[userID] = c
	s.mu.Unlock()
	c.Connect()
	return c
}

func stream(uid int64) string { return fmt.Sprintf("u%d", uid) }

func TestAudioReachesEveryoneElse(t *testing.T) {
	sfu, s := newSFU(t, -1)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	levels := map[int64]uint8{1: 10, 2: 100, 3: 127}
	clients := map[int64]*rtctest.Client{}
	for uid := int64(1); uid <= 3; uid++ {
		clients[uid] = s.join(t, sfu, "call", uid, rtctest.Options{})
		go clients[uid].Speak(ctx, levels[uid])
	}
	s.waitFor(ctx, t, "everyone connected", func() bool { return s.connected[1] && s.connected[2] && s.connected[3] })
	for uid, c := range clients {
		c.WaitFor(ctx, "the others' audio", func(rx map[string]int, _ int, _ string) bool {
			for other := int64(1); other <= 3; other++ {
				if other != uid && rx[stream(other)] < 10 {
					return false
				}
			}
			return true
		})
		if n := c.Received(stream(uid)); n != 0 {
			t.Fatalf("user %d received %d packets of their own audio", uid, n)
		}
	}
	// Only the loud participant counts as speaking.
	s.waitFor(ctx, t, "user 1 speaking", func() bool { return len(s.speakers) > 0 && slices.Equal(s.speakers[len(s.speakers)-1], []int64{1}) })

	// A participant who leaves stops reaching the others, who are renegotiated.
	sfu.Leave("call", 1)
	clients[2].WaitFor(ctx, "renegotiation after user 1 left", func(_ map[string]int, offers int, _ string) bool { return offers >= 4 })
	before := clients[2].Received(stream(1))
	time.Sleep(300 * time.Millisecond)
	if after := clients[2].Received(stream(1)); after != before {
		t.Fatalf("user 2 still received user 1's audio after they left: %d then %d packets", before, after)
	}
	s.waitFor(ctx, t, "nobody speaking", func() bool { return len(s.speakers[len(s.speakers)-1]) == 0 })

	// Reconnecting replaces the session, and the others receive the new track.
	clients[3] = s.join(t, sfu, "call", 3, rtctest.Options{})
	go clients[3].Speak(ctx, 20)
	clients[2].WaitFor(ctx, "user 3's new track", func(rx map[string]int, _ int, _ string) bool { return rx[stream(3)] > 50 })

	sfu.End("call")
	if sfu.Rooms() != 0 {
		t.Fatalf("%d rooms left after the call ended", sfu.Rooms())
	}
}

func TestTCPFallback(t *testing.T) {
	sfu, s := newSFU(t, 0)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	udpClient := s.join(t, sfu, "call", 1, rtctest.Options{})
	tcpClient := s.join(t, sfu, "call", 2, rtctest.Options{TCPOnly: true})
	go udpClient.Speak(ctx, 10)
	go tcpClient.Speak(ctx, 10)
	tcpClient.WaitFor(ctx, "audio over TCP", func(rx map[string]int, _ int, _ string) bool { return rx[stream(1)] > 10 })
	udpClient.WaitFor(ctx, "audio from the TCP client", func(rx map[string]int, _ int, _ string) bool { return rx[stream(2)] > 10 })
}

func TestSignalWithoutSession(t *testing.T) {
	sfu, _ := newSFU(t, -1)
	answer := &litecomv1.RtcSignal{CallId: "call", Kind: &litecomv1.RtcSignal_Description{Description: &litecomv1.RtcDescription{
		Type: litecomv1.RtcDescriptionType_RTC_DESCRIPTION_TYPE_ANSWER, Sdp: "v=0",
	}}}
	if err := sfu.Signal("call", 1, answer); err == nil {
		t.Fatal("an answer without a session was accepted")
	}
	offer := &litecomv1.RtcSignal{CallId: "call", Kind: &litecomv1.RtcSignal_Description{Description: &litecomv1.RtcDescription{
		Type: litecomv1.RtcDescriptionType_RTC_DESCRIPTION_TYPE_OFFER, Sdp: "v=0",
	}}}
	if err := sfu.Signal("call", 1, offer); err == nil {
		t.Fatal("a client offer was accepted")
	}
}

// offerSink records the candidates in the server's offers.
type offerSink struct {
	mu         sync.Mutex
	candidates []string
}

func (o *offerSink) Signal(_ string, _ int64, sig *litecomv1.RtcSignal) {
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, line := range strings.Split(sig.GetDescription().GetSdp(), "\n") {
		if strings.HasPrefix(line, "a=candidate:") {
			o.candidates = append(o.candidates, strings.TrimSpace(line))
		}
	}
}
func (*offerSink) MediaConnected(string, int64, bool) {}
func (*offerSink) ActiveSpeakers(string, []int64)     {}

func TestPublicIPsReplaceInterfaceAddresses(t *testing.T) {
	sfu, err := rtc.New(rtc.Config{PublicIPs: []string{"203.0.113.7"}})
	if err != nil {
		t.Fatal(err)
	}
	defer sfu.Close()
	o := &offerSink{}
	sfu.SetSink(o)
	if err := sfu.Signal("call", 1, &litecomv1.RtcSignal{Kind: &litecomv1.RtcSignal_Connect{Connect: &litecomv1.RtcConnect{}}}); err != nil {
		t.Fatal(err)
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	var udp, tcp bool
	for _, c := range o.candidates {
		fields := strings.Fields(c) // foundation component transport priority address port typ host ...
		if len(fields) < 6 || fields[4] != "203.0.113.7" {
			t.Fatalf("candidate does not use the public address: %s", c)
		}
		udp = udp || fields[2] == "udp"
		tcp = tcp || fields[2] == "tcp"
	}
	if !udp || !tcp {
		t.Fatalf("want UDP and TCP candidates, got %v", o.candidates)
	}
	if _, err := rtc.New(rtc.Config{PublicIPs: []string{"not-an-ip"}}); err == nil {
		t.Fatal("a bad public address was accepted")
	}
}
