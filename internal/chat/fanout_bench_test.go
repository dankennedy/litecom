package chat

import (
	"strings"
	"sync"
	"testing"
	"time"

	litecomv1 "github.com/dankennedy/litecom/gen/litecom/v1"
)

// BenchmarkFanOut100 measures publishing one message to a 100-member channel: routing, one
// encoding, and enqueueing to every connection (decision 0007 target: under 1 ms). Writing to
// sockets happens on each connection's own goroutine and is not part of the publish.
func BenchmarkFanOut100(b *testing.B) {
	for _, encoding := range []string{"proto", "proto+json"} {
		b.Run(encoding, func(b *testing.B) {
			h := newHub(time.Minute)
			var conns []*conn
			for uid := int64(1); uid <= 100; uid++ {
				c := newConn(uid, nil, encoding == "proto+json" && uid%2 == 0)
				h.register(c)
				h.addMember(1, uid)
				conns = append(conns, c)
			}
			stop := make(chan struct{})
			var wg sync.WaitGroup
			for _, c := range conns {
				wg.Go(func() {
					for {
						select {
						case o := <-c.queue:
							_ = o.frame.bytes(c.json)
						case <-stop:
							return
						}
					}
				})
			}
			text := strings.Repeat("a typical chat message ", 5)
			b.ReportAllocs()
			for i := 0; b.Loop(); i++ {
				h.publish(&litecomv1.Event{ChannelId: 1, Seq: int64(i + 1), Pos: int64(i + 1), AuthorId: 1, ClientMsgId: "0123456789abcdef0123456789abcdef",
					Body: &litecomv1.Event_MessagePosted{MessagePosted: &litecomv1.MessagePosted{Text: text}}})
			}
			b.StopTimer()
			close(stop)
			wg.Wait()
		})
	}
}
