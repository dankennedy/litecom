package chat

import "testing"

func TestFullQueueClosesTheConnection(t *testing.T) {
	c := newConn(1, nil, false)
	f := newFrame(nil)
	for range outboundQueue {
		c.enqueue(outbound{frame: f})
	}
	select {
	case <-c.closed:
		t.Fatal("closed before the queue overflowed")
	default:
	}
	c.enqueue(outbound{frame: f})
	select {
	case <-c.closed:
	default:
		t.Fatal("overflowing the queue did not close the connection")
	}
	c.enqueue(outbound{frame: f}) // must not block or panic once closed
}
