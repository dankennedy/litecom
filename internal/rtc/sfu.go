// Package rtc is the media relay for calls: a selective forwarding unit on Pion (plan 006,
// decision 0015). Each participant has one WebRTC connection to the server; the server forwards
// every participant's tracks to the others without decoding them. Signalling travels over the
// chat WebSocket, through the Sink the chat service provides.
package rtc

import (
	"cmp"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"slices"
	"sync"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/interceptor"
	"github.com/pion/webrtc/v4"

	litecomv1 "github.com/dankennedy/litecom/gen/litecom/v1"
)

// Config sets where media is received and what address clients are told to send it to.
type Config struct {
	// UDPPort carries all media; 0 picks a free port.
	UDPPort int
	// TCPPort is the ICE-over-TCP fallback for networks that block UDP; 0 picks a free port and
	// a negative value turns the fallback off.
	TCPPort int
	// PublicIPs replace the server's interface addresses in what clients are offered, for a
	// server behind NAT or in a container. Empty offers the interface addresses.
	PublicIPs []string
	Log       *slog.Logger
}

// Sink receives what the relay needs to tell clients and the chat service. Its methods must not
// call back into the SFU.
type Sink interface {
	// Signal sends signalling to the user's connection in the call.
	Signal(callID string, userID int64, sig *litecomv1.RtcSignal)
	// MediaConnected reports a participant's media session connecting or ending.
	MediaConnected(callID string, userID int64, connected bool)
	// ActiveSpeakers reports who is speaking in a call, loudest first.
	ActiveSpeakers(callID string, userIDs []int64)
}

var (
	errNoSession = errors.New("rtc: no media session; send connect first")
	errStale     = errors.New("rtc: answer does not match an outstanding offer")
)

type SFU struct {
	api  *webrtc.API
	udp  net.PacketConn
	tcp  net.Listener
	log  *slog.Logger
	sink Sink

	mu     sync.Mutex
	rooms  map[string]*room
	closed bool
}

// New opens the media ports. No WebRTC state exists until the first participant connects.
func New(cfg Config) (*SFU, error) {
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	v4, v6, err := families(cfg.PublicIPs)
	if err != nil {
		return nil, err
	}
	// A dual-stack socket makes Pion offer both families whatever network types are set, so
	// each socket is bound to only the families on offer.
	suffix := map[[2]bool]string{{true, false}: "4", {false, true}: "6"}[[2]bool{v4, v6}]
	udp, err := net.ListenUDP("udp"+suffix, &net.UDPAddr{Port: cfg.UDPPort})
	if err != nil {
		return nil, fmt.Errorf("rtc: media UDP port: %w", err)
	}
	logs := pionLogs{cfg.Log}
	se := webrtc.SettingEngine{LoggerFactory: logs}
	// ICE-lite: the server's addresses are known, so it only answers clients' connectivity
	// checks and needs no STUN server, which an offline network would not have.
	se.SetLite(true)
	se.SetICEUDPMux(webrtc.NewICEUDPMux(logs.NewLogger("ice"), udp))
	se.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	// Loopback candidates let a browser on the server's own machine call through localhost.
	se.SetIncludeLoopbackCandidate(true)
	var networks []webrtc.NetworkType
	if v4 {
		networks = append(networks, webrtc.NetworkTypeUDP4)
	}
	if v6 {
		networks = append(networks, webrtc.NetworkTypeUDP6)
	}
	var tcp net.Listener
	if cfg.TCPPort >= 0 {
		if tcp, err = net.Listen("tcp"+suffix, fmt.Sprintf(":%d", cfg.TCPPort)); err != nil {
			udp.Close()
			return nil, fmt.Errorf("rtc: media TCP port: %w", err)
		}
		se.SetICETCPMux(webrtc.NewICETCPMux(logs.NewLogger("ice"), tcp, 8))
		if v4 {
			networks = append(networks, webrtc.NetworkTypeTCP4)
		}
		if v6 {
			networks = append(networks, webrtc.NetworkTypeTCP6)
		}
	}
	se.SetNetworkTypes(networks)
	if len(cfg.PublicIPs) > 0 {
		// Replace mode: clients are offered only the public addresses.
		if err := se.SetICEAddressRewriteRules(webrtc.ICEAddressRewriteRule{External: cfg.PublicIPs, AsCandidateType: webrtc.ICECandidateTypeHost}); err != nil {
			udp.Close()
			if tcp != nil {
				tcp.Close()
			}
			return nil, fmt.Errorf("rtc: public addresses: %w", err)
		}
	}

	m := &webrtc.MediaEngine{}
	if err := m.RegisterCodec(webrtc.RTPCodecParameters{
		RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2, SDPFmtpLine: "minptime=10;useinbandfec=1"},
		PayloadType:        111,
	}, webrtc.RTPCodecTypeAudio); err != nil {
		return nil, err
	}
	// The audio level each sender writes into its packets is how active speakers are found
	// without decoding any audio.
	if err := m.RegisterHeaderExtension(webrtc.RTPHeaderExtensionCapability{URI: audioLevelURI}, webrtc.RTPCodecTypeAudio); err != nil {
		return nil, err
	}
	reg := &interceptor.Registry{}
	if err := webrtc.RegisterDefaultInterceptors(m, reg); err != nil {
		return nil, err
	}
	s := &SFU{
		api: webrtc.NewAPI(webrtc.WithMediaEngine(m), webrtc.WithSettingEngine(se), webrtc.WithInterceptorRegistry(reg)),
		udp: udp, tcp: tcp, log: cfg.Log, rooms: map[string]*room{},
	}
	return s, nil
}

// SetSink connects the SFU to the chat service; it must be called before any Signal.
func (s *SFU) SetSink(sink Sink) { s.sink = sink }

// UDPAddr and TCPAddr are the listening addresses (TCPAddr is nil when the fallback is off).
func (s *SFU) UDPAddr() net.Addr { return s.udp.LocalAddr() }
func (s *SFU) TCPAddr() net.Addr {
	if s.tcp == nil {
		return nil
	}
	return s.tcp.Addr()
}

// Close ends every media session and closes the ports.
func (s *SFU) Close() {
	s.mu.Lock()
	s.closed = true
	rooms := s.rooms
	s.rooms = map[string]*room{}
	s.mu.Unlock()
	for _, r := range rooms {
		r.end()
	}
	s.udp.Close()
	if s.tcp != nil {
		s.tcp.Close()
	}
}

func (s *SFU) room(callID string, create bool) *room {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.rooms[callID]
	if r == nil && create && !s.closed {
		r = &room{sfu: s, id: callID, peers: map[int64]*peer{}, tracks: map[int64]*published{}, stop: make(chan struct{})}
		s.rooms[callID] = r
		go r.watchSpeakers()
	}
	return r
}

// Signal handles signalling from a participant's client. The chat service checks that the user
// is in the call before passing it on.
func (s *SFU) Signal(callID string, userID int64, sig *litecomv1.RtcSignal) error {
	switch k := sig.GetKind().(type) {
	case *litecomv1.RtcSignal_Connect:
		r := s.room(callID, true)
		if r == nil {
			return errors.New("rtc: shutting down")
		}
		return r.connect(userID)
	case *litecomv1.RtcSignal_Description:
		if k.Description.GetType() != litecomv1.RtcDescriptionType_RTC_DESCRIPTION_TYPE_ANSWER {
			return errors.New("rtc: clients send answers; the server makes the offers")
		}
		r := s.room(callID, false)
		if r == nil {
			return errNoSession
		}
		return r.answer(userID, k.Description.GetSdp())
	case *litecomv1.RtcSignal_Candidate:
		r := s.room(callID, false)
		if r == nil {
			return errNoSession
		}
		return r.candidate(userID, k.Candidate)
	default:
		return errors.New("rtc: unknown signal")
	}
}

// Leave ends a participant's media session.
func (s *SFU) Leave(callID string, userID int64) {
	if r := s.room(callID, false); r != nil {
		r.leave(userID)
	}
}

// End ends every media session in a call.
func (s *SFU) End(callID string) {
	s.mu.Lock()
	r := s.rooms[callID]
	delete(s.rooms, callID)
	s.mu.Unlock()
	if r != nil {
		r.end()
	}
}

// Rooms reports how many calls have media state, for tests and measurements.
func (s *SFU) Rooms() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.rooms)
}

// room is one call's media. Its mutex guards the peers, the published tracks and each peer's
// senders and negotiation state. Peer connections are closed outside it, because closing waits
// for Pion's goroutines, whose callbacks take it.
type room struct {
	sfu *SFU
	id  string

	mu       sync.Mutex
	peers    map[int64]*peer
	tracks   map[int64]*published // by publishing user
	speakers []int64
	ended    bool
	stop     chan struct{}
}

type peer struct {
	userID  int64
	pc      *webrtc.PeerConnection
	senders map[int64]*webrtc.RTPSender // by publishing user
	// pending means the tracks changed while an offer was outstanding, so another offer follows
	// the answer.
	pending bool
}

func signal(callID string, kind any) *litecomv1.RtcSignal {
	sig := &litecomv1.RtcSignal{CallId: callID}
	switch k := kind.(type) {
	case *litecomv1.RtcDescription:
		sig.Kind = &litecomv1.RtcSignal_Description{Description: k}
	case *litecomv1.RtcClosed:
		sig.Kind = &litecomv1.RtcSignal_Closed{Closed: k}
	}
	return sig
}

func (r *room) connect(userID int64) error {
	pc, err := r.sfu.api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return err
	}
	if _, err := pc.AddTransceiverFromKind(webrtc.RTPCodecTypeAudio, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
		pc.Close()
		return err
	}
	p := &peer{userID: userID, pc: pc, senders: map[int64]*webrtc.RTPSender{}}
	pc.OnTrack(func(remote *webrtc.TrackRemote, receiver *webrtc.RTPReceiver) { r.publish(p, remote, receiver) })
	pc.OnConnectionStateChange(func(st webrtc.PeerConnectionState) { r.stateChanged(p, st) })

	r.mu.Lock()
	if r.ended {
		r.mu.Unlock()
		pc.Close()
		return errors.New("rtc: the call ended")
	}
	old := r.peers[userID]
	if old != nil {
		r.dropLocked(old)
	}
	r.peers[userID] = p
	for uid, pub := range r.tracks {
		if uid != userID {
			r.subscribeLocked(p, uid, pub)
		}
	}
	err = r.negotiateLocked(p)
	r.mu.Unlock()
	if old != nil {
		old.pc.Close()
	}
	return err
}

func (r *room) subscribeLocked(p *peer, publisher int64, pub *published) {
	sender, err := p.pc.AddTrack(pub.local)
	if err != nil {
		r.sfu.log.Warn("could not forward a track", "call", r.id, "to", p.userID, "from", publisher, "error", err)
		return
	}
	p.senders[publisher] = sender
	// Reading RTCP keeps the sender's interceptors (receiver reports, NACK) running.
	go func() {
		buf := make([]byte, 1500)
		for {
			if _, _, err := sender.Read(buf); err != nil {
				return
			}
		}
	}()
}

// negotiateLocked sends the peer a new offer, or marks one pending while an offer is
// outstanding.
func (r *room) negotiateLocked(p *peer) error {
	if p.pc.SignalingState() != webrtc.SignalingStateStable {
		p.pending = true
		return nil
	}
	offer, err := p.pc.CreateOffer(nil)
	if err != nil {
		return err
	}
	gathered := webrtc.GatheringCompletePromise(p.pc)
	if err := p.pc.SetLocalDescription(offer); err != nil {
		return err
	}
	// ICE-lite gathers only local addresses, so this is immediate; waiting puts every candidate
	// in the offer and spares the server trickling its own.
	<-gathered
	r.sfu.sink.Signal(r.id, p.userID, signal(r.id, &litecomv1.RtcDescription{
		Type: litecomv1.RtcDescriptionType_RTC_DESCRIPTION_TYPE_OFFER, Sdp: p.pc.LocalDescription().SDP,
	}))
	return nil
}

func (r *room) answer(userID int64, sdp string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	p := r.peers[userID]
	if p == nil {
		return errNoSession
	}
	if p.pc.SignalingState() != webrtc.SignalingStateHaveLocalOffer {
		return errStale
	}
	if err := p.pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: sdp}); err != nil {
		return err
	}
	if p.pending {
		p.pending = false
		return r.negotiateLocked(p)
	}
	return nil
}

func (r *room) candidate(userID int64, c *litecomv1.RtcCandidate) error {
	r.mu.Lock()
	p := r.peers[userID]
	r.mu.Unlock()
	if p == nil {
		return errNoSession
	}
	mid, index, ufrag := c.GetSdpMid(), uint16(c.GetSdpMlineIndex()), c.GetUsernameFragment()
	return p.pc.AddICECandidate(webrtc.ICECandidateInit{Candidate: c.GetCandidate(), SDPMid: &mid, SDPMLineIndex: &index, UsernameFragment: &ufrag})
}

// publish forwards a participant's incoming track to everyone else in the call until the track
// ends.
func (r *room) publish(p *peer, remote *webrtc.TrackRemote, receiver *webrtc.RTPReceiver) {
	if remote.Kind() != webrtc.RTPCodecTypeAudio {
		return
	}
	local, err := webrtc.NewTrackLocalStaticRTP(remote.Codec().RTPCodecCapability, "mic", streamID(p.userID))
	if err != nil {
		r.sfu.log.Warn("could not create a forwarding track", "call", r.id, "user", p.userID, "error", err)
		return
	}
	pub := &published{local: local}
	r.mu.Lock()
	if r.peers[p.userID] != p {
		r.mu.Unlock()
		return
	}
	r.unpublishLocked(p.userID)
	r.tracks[p.userID] = pub
	for uid, q := range r.peers {
		if uid != p.userID {
			r.subscribeLocked(q, p.userID, pub)
			if err := r.negotiateLocked(q); err != nil {
				r.sfu.log.Warn("renegotiation failed", "call", r.id, "user", uid, "error", err)
			}
		}
	}
	r.mu.Unlock()

	pub.forward(remote, audioLevelID(receiver))

	r.mu.Lock()
	if r.tracks[p.userID] == pub {
		r.unpublishLocked(p.userID)
	}
	r.mu.Unlock()
}

// unpublishLocked stops forwarding a user's track to the others.
func (r *room) unpublishLocked(publisher int64) {
	if r.tracks[publisher] == nil {
		return
	}
	delete(r.tracks, publisher)
	for uid, q := range r.peers {
		sender := q.senders[publisher]
		if sender == nil {
			continue
		}
		delete(q.senders, publisher)
		if err := q.pc.RemoveTrack(sender); err != nil {
			continue
		}
		if err := r.negotiateLocked(q); err != nil {
			r.sfu.log.Warn("renegotiation failed", "call", r.id, "user", uid, "error", err)
		}
	}
}

// dropLocked removes a peer and its published track; the caller closes its connection.
func (r *room) dropLocked(p *peer) {
	if r.peers[p.userID] == p {
		delete(r.peers, p.userID)
		r.unpublishLocked(p.userID)
	}
}

func (r *room) stateChanged(p *peer, st webrtc.PeerConnectionState) {
	r.mu.Lock()
	current := r.peers[p.userID] == p
	failed := current && st == webrtc.PeerConnectionStateFailed
	if failed {
		r.dropLocked(p)
	}
	r.mu.Unlock()
	if !current {
		return
	}
	switch st {
	case webrtc.PeerConnectionStateConnected:
		r.sfu.sink.MediaConnected(r.id, p.userID, true)
	case webrtc.PeerConnectionStateFailed:
		r.sfu.sink.MediaConnected(r.id, p.userID, false)
		r.sfu.sink.Signal(r.id, p.userID, signal(r.id, &litecomv1.RtcClosed{Reason: "media connection failed"}))
		// Not inline: this runs on one of the connection's own goroutines, which Close waits for.
		go p.pc.Close()
	}
}

func (r *room) leave(userID int64) {
	r.mu.Lock()
	p := r.peers[userID]
	if p != nil {
		r.dropLocked(p)
	}
	empty := len(r.peers) == 0
	r.mu.Unlock()
	if p != nil {
		p.pc.Close()
	}
	if empty {
		r.sfu.End(r.id)
	}
}

func (r *room) end() {
	r.mu.Lock()
	if r.ended {
		r.mu.Unlock()
		return
	}
	r.ended = true
	close(r.stop)
	peers := r.peers
	r.peers, r.tracks = map[int64]*peer{}, map[int64]*published{}
	r.mu.Unlock()
	for _, p := range peers {
		p.pc.Close()
	}
}

const (
	speakerTick = 250 * time.Millisecond
	// A participant counts as speaking for this long after a loud packet.
	speakerHold = 500 * time.Millisecond
)

// watchSpeakers reports changes in who is speaking, at most once per tick.
func (r *room) watchSpeakers() {
	t := time.NewTicker(speakerTick)
	defer t.Stop()
	for {
		select {
		case <-r.stop:
			return
		case <-t.C:
		}
		now := time.Now().UnixNano()
		type speaker struct {
			user  int64
			level int32
		}
		var current []speaker
		r.mu.Lock()
		for uid, pub := range r.tracks {
			if now-pub.loudAt.Load() < int64(speakerHold) {
				current = append(current, speaker{uid, pub.level.Load()})
			}
		}
		slices.SortFunc(current, func(a, b speaker) int { return cmp.Or(cmp.Compare(a.level, b.level), cmp.Compare(a.user, b.user)) })
		ids := make([]int64, len(current))
		for i, sp := range current {
			ids[i] = sp.user
		}
		changed := !sameMembers(ids, r.speakers)
		if changed {
			r.speakers = ids
		}
		r.mu.Unlock()
		if changed {
			r.sfu.sink.ActiveSpeakers(r.id, ids)
		}
	}
}

func sameMembers(a, b []int64) bool {
	return len(a) == len(b) && !slices.ContainsFunc(a, func(x int64) bool { return !slices.Contains(b, x) })
}

// families reports which address families to offer: both, unless public addresses are set, in
// which case only theirs, so a server given an IPv4 address does not also advertise its
// interfaces' IPv6 addresses.
func families(publicIPs []string) (v4, v6 bool, err error) {
	if len(publicIPs) == 0 {
		return true, true, nil
	}
	for _, ip := range publicIPs {
		parsed := net.ParseIP(ip)
		switch {
		case parsed == nil:
			return false, false, fmt.Errorf("rtc: %q is not an IP address", ip)
		case parsed.To4() != nil:
			v4 = true
		default:
			v6 = true
		}
	}
	return v4, v6, nil
}

// streamID names a user's media stream in SDP, so clients can tell whose tracks they receive.
func streamID(userID int64) string { return fmt.Sprintf("u%d", userID) }
