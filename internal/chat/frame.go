package chat

import (
	"sync"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	litecomv1 "github.com/dankennedy/litecom/gen/litecom/v1"
)

// frame is a ServerFrame encoded at most once per wire encoding, however many connections it is
// sent to. Fan-out to a large channel therefore costs one marshal, not one per member.
type frame struct {
	msg       *litecomv1.ServerFrame
	protoOnce sync.Once
	jsonOnce  sync.Once
	protoData []byte
	jsonData  []byte
}

func newFrame(msg *litecomv1.ServerFrame) *frame { return &frame{msg: msg} }

func (f *frame) bytes(json bool) []byte {
	if json {
		f.jsonOnce.Do(func() { f.jsonData, _ = protojson.Marshal(f.msg) })
		return f.jsonData
	}
	f.protoOnce.Do(func() { f.protoData, _ = proto.Marshal(f.msg) })
	return f.protoData
}

// outbound is one queued frame. pos is the event position for event pushes, used to skip events
// already delivered by the resume replay, and 0 for everything else.
type outbound struct {
	pos   int64
	frame *frame
}
