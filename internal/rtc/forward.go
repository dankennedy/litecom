package rtc

import (
	"errors"
	"io"
	"sync/atomic"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/sdp/v3"
	"github.com/pion/webrtc/v4"
)

const audioLevelURI = sdp.AudioLevelURI

// loudLevel is the audio level (in -dBov, 0 the loudest and 127 silence) at or below which a
// packet counts as speech; quiet rooms sit around 60 to 70.
const loudLevel = 50

// published is one participant's track as the others receive it. A single local track is added
// to every subscriber's connection; Pion writes each packet to all of them.
type published struct {
	local *webrtc.TrackLocalStaticRTP
	// loudAt (unix nanoseconds) and level are the last packet that counted as speech.
	loudAt atomic.Int64
	level  atomic.Int32
}

// forward copies packets from the publisher to the subscribers until the track ends.
func (p *published) forward(remote *webrtc.TrackRemote, levelID uint8) {
	for {
		pkt, _, err := remote.ReadRTP()
		if err != nil {
			return
		}
		if levelID != 0 {
			if ext := pkt.GetExtension(levelID); ext != nil {
				var lvl rtp.AudioLevelExtension
				if lvl.Unmarshal(ext) == nil && lvl.Level <= loudLevel {
					p.level.Store(int32(lvl.Level))
					p.loudAt.Store(time.Now().UnixNano())
				}
			}
		}
		if err := p.local.WriteRTP(pkt); err != nil && !errors.Is(err, io.ErrClosedPipe) {
			return
		}
	}
}

// audioLevelID is the header extension id the publisher negotiated for audio levels, 0 if none.
func audioLevelID(receiver *webrtc.RTPReceiver) uint8 {
	for _, ext := range receiver.GetParameters().HeaderExtensions {
		if ext.URI == audioLevelURI {
			return uint8(ext.ID)
		}
	}
	return 0
}
