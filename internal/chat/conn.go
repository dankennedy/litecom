package chat

import (
	"sync"
	"sync/atomic"
	"time"

	litecomv1 "github.com/dankennedy/litecom/gen/litecom/v1"
)

// outboundQueue is how many frames a connection may fall behind before it is closed (plan 002 §2).
const outboundQueue = 1024

var connIDs atomic.Uint64

// conn is one client connection as the hub sees it.
type conn struct {
	id        uint64
	userID    int64
	tokenHash string
	json      bool
	queue     chan outbound
	// replayedTo is the head_pos the resume replay covered; set before the writer starts.
	replayedTo int64

	mu      sync.Mutex
	typedAt map[[2]int64]time.Time // last typing report per channel and thread

	closeOnce sync.Once
	closed    chan struct{}
	reason    string
}

func newConn(userID int64, tokenHash []byte, json bool) *conn {
	return &conn{
		id:        connIDs.Add(1),
		userID:    userID,
		tokenHash: string(tokenHash),
		json:      json,
		queue:     make(chan outbound, outboundQueue),
		closed:    make(chan struct{}),
	}
}

// enqueue never blocks. A full queue closes the connection rather than stalling the sender (the
// sequencer or another client): the client loses nothing, because it resumes from its last pos.
func (c *conn) enqueue(o outbound) {
	select {
	case <-c.closed:
	case c.queue <- o:
	default:
		c.kill("client too slow; reconnect to resume")
	}
}

// reply answers a request. c is nil for actions that do not come from a connection (incoming
// webhooks, webhook replies), which have nobody to answer.
func (c *conn) reply(requestID uint64, msg *litecomv1.ServerFrame) {
	if c == nil {
		return
	}
	msg.RequestId = requestID
	c.enqueue(outbound{frame: newFrame(msg)})
}

func (c *conn) kill(reason string) {
	c.closeOnce.Do(func() {
		c.reason = reason
		close(c.closed)
	})
}
