package rtc_test

import (
	"context"
	"testing"
	"time"

	"github.com/dankennedy/litecom/internal/rtc/rtctest"
)

// BenchmarkAudioFanOut24 forwards one speaker's packets to 24 listeners over loopback: each op
// is one packet reaching every listener. The clients run in the same process, so the time
// includes their encryption and decryption as well as the server's; it is an upper bound on the
// relay's cost.
func BenchmarkAudioFanOut24(b *testing.B) {
	const listeners = 24
	sfu, s := newSFU(b, -1)
	ctx, cancel := context.WithTimeout(b.Context(), time.Minute)
	defer cancel()
	speaker := s.join(b, sfu, "call", 1, rtctest.Options{})
	var ears []*rtctest.Client
	for uid := int64(2); uid <= listeners+1; uid++ {
		ears = append(ears, s.join(b, sfu, "call", uid, rtctest.Options{}))
	}
	s.waitFor(ctx, b, "everyone connected", func() bool { return len(s.connected) == listeners+1 })
	// Warm up until every listener receives the speaker.
	for _, ear := range ears {
		for ear.Total() == 0 {
			speaker.SendPacket(127)
			time.Sleep(5 * time.Millisecond)
			if ctx.Err() != nil {
				b.Fatal("listeners never received the speaker")
			}
		}
	}
	base := make([]int, len(ears))
	for i, ear := range ears {
		base[i] = ear.Total()
	}
	b.ResetTimer()
	const batch = 50
	for sent := 0; sent < b.N; {
		n := min(batch, b.N-sent)
		for range n {
			speaker.SendPacket(127)
		}
		sent += n
		// Wait for the batch to arrive (allowing for loss) before sending more, so the benchmark
		// measures forwarding rather than overflowing socket buffers.
		deadline := time.Now().Add(time.Second)
		for i, ear := range ears {
			for ear.Total()-base[i] < sent*95/100 && time.Now().Before(deadline) {
				time.Sleep(50 * time.Microsecond)
			}
		}
	}
	b.StopTimer()
	lost := 0
	for i, ear := range ears {
		lost += b.N - (ear.Total() - base[i])
	}
	b.ReportMetric(float64(lost)/float64(b.N*listeners)*100, "%lost")
}
