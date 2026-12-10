package chat

import (
	"context"
	"slices"

	litecomv1 "github.com/dankennedy/litecom/gen/litecom/v1"
	"github.com/dankennedy/litecom/internal/apierr"
	"github.com/dankennedy/litecom/internal/store"
)

const (
	kindPinned   store.EventKind = 18
	kindUnpinned store.EventKind = 19
	maxThreads                   = 50
)

// currentMessage returns a message event with its latest edit applied, or nil if it was deleted.
func (s *Service) currentMessage(ctx context.Context, ev store.Event) (*litecomv1.Event, error) {
	pe, err := decodeEvent(ev)
	if err != nil || pe.GetMessagePosted() == nil {
		return nil, err
	}
	later, err := s.store.EventsTargeting(ctx, ev.ChannelID, ev.Seq)
	if err != nil {
		return nil, err
	}
	for _, l := range later {
		switch l.Kind {
		case kindDeleted:
			return nil, nil
		case kindEdited:
			le, err := decodeEvent(l)
			if err != nil {
				return nil, err
			}
			pe.GetMessagePosted().Text = le.GetMessageEdited().GetText()
			pe.GetMessagePosted().Mentions = le.GetMessageEdited().GetMentions()
		}
	}
	return pe, nil
}

func (s *Service) listPins(ctx context.Context, u store.User, req *litecomv1.ListPins) (*litecomv1.ServerFrame, error) {
	if err := s.requireMember(req.GetChannelId(), u.ID); err != nil {
		return nil, err
	}
	pins, err := s.store.Pins(ctx, req.GetChannelId())
	if err != nil {
		return nil, err
	}
	out := &litecomv1.PinList{}
	for _, p := range pins {
		ev, err := s.store.EventBySeq(ctx, req.GetChannelId(), p.Seq)
		if err != nil {
			continue
		}
		msg, err := s.currentMessage(ctx, ev)
		if err != nil {
			return nil, err
		}
		if msg != nil {
			out.Pins = append(out.Pins, &litecomv1.Pin{Message: msg, PinnedBy: p.PinnedBy, PinnedUnixMs: p.PinnedAt.UnixMilli()})
		}
	}
	return &litecomv1.ServerFrame{Kind: &litecomv1.ServerFrame_PinList{PinList: out}}, nil
}

// listThreads summarises the threads the user follows. Counts come from the thread's events, so
// deleted replies are not counted and nothing extra is stored per reply.
func (s *Service) listThreads(ctx context.Context, u store.User) (*litecomv1.ServerFrame, error) {
	follows, err := s.store.ThreadFollows(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	out := &litecomv1.ThreadList{}
	for _, f := range follows {
		if !f.Following {
			continue
		}
		evs, err := s.store.EventsInThread(ctx, f.ChannelID, f.RootSeq, maxThreadEvents)
		if err != nil {
			return nil, err
		}
		deleted := map[int64]bool{}
		for _, ev := range evs {
			if ev.Kind == kindDeleted {
				deleted[ev.TargetSeq] = true
			}
		}
		sum := &litecomv1.ThreadSummary{ChannelId: f.ChannelID}
		for _, ev := range evs {
			switch {
			case ev.Seq == f.RootSeq:
				if sum.Root, err = s.currentMessage(ctx, ev); err != nil {
					return nil, err
				}
			case ev.Kind == kindPosted && ev.ThreadRootSeq == f.RootSeq && !deleted[ev.Seq]:
				sum.ReplyCount++
				sum.LastReplySeq, sum.LastReplyUnixMs = ev.Seq, ev.CreatedAt.UnixMilli()
				if ev.Seq > f.ReadSeq && ev.AuthorID != u.ID {
					sum.UnreadCount++
				}
			}
		}
		if sum.Root != nil && sum.ReplyCount > 0 {
			out.Threads = append(out.Threads, sum)
		}
	}
	slices.SortFunc(out.Threads, func(a, b *litecomv1.ThreadSummary) int { return int(b.GetLastReplyUnixMs() - a.GetLastReplyUnixMs()) })
	if len(out.Threads) > maxThreads {
		out.Threads = out.Threads[:maxThreads]
	}
	return &litecomv1.ServerFrame{Kind: &litecomv1.ServerFrame_ThreadList{ThreadList: out}}, nil
}

func (s *Service) markThreadRead(ctx context.Context, c *conn, id uint64, u store.User, req *litecomv1.MarkThreadRead) error {
	if err := s.requireMember(req.GetChannelId(), u.ID); err != nil {
		return err
	}
	if err := s.store.MarkThreadRead(ctx, u.ID, req.GetChannelId(), req.GetRootSeq(), req.GetSeq()); err != nil {
		return err
	}
	c.reply(id, &litecomv1.ServerFrame{Kind: &litecomv1.ServerFrame_Ok{Ok: &litecomv1.Ok{}}})
	return nil
}

func (s *Service) setThreadFollow(ctx context.Context, c *conn, id uint64, u store.User, req *litecomv1.SetThreadFollow) error {
	if err := s.requireMember(req.GetChannelId(), u.ID); err != nil {
		return err
	}
	if _, err := s.liveTarget(ctx, req.GetChannelId(), req.GetRootSeq()); err != nil {
		return err
	}
	if err := s.store.SetThreadFollow(ctx, u.ID, req.GetChannelId(), req.GetRootSeq(), req.GetFollow()); err != nil {
		return err
	}
	c.reply(id, &litecomv1.ServerFrame{Kind: &litecomv1.ServerFrame_Ok{Ok: &litecomv1.Ok{}}})
	return nil
}

// pinChange validates a pin or unpin of a live message.
func (s *Service) pinChange(ctx context.Context, n *store.NewEvent, body *litecomv1.Event, seq int64, pin bool) error {
	target, err := s.liveTarget(ctx, n.ChannelID, seq)
	if err != nil {
		return err
	}
	n.TargetSeq, n.ThreadRootSeq = target.Seq, target.ThreadRootSeq
	if pin {
		n.Kind, n.Change = kindPinned, &store.ChannelChange{Pin: target.Seq}
		body.Body = &litecomv1.Event_MessagePinned{MessagePinned: &litecomv1.MessagePinned{TargetSeq: target.Seq}}
	} else {
		n.Kind, n.Change = kindUnpinned, &store.ChannelChange{Unpin: target.Seq}
		body.Body = &litecomv1.Event_MessageUnpinned{MessageUnpinned: &litecomv1.MessageUnpinned{TargetSeq: target.Seq}}
	}
	return nil
}

var errAlreadyPinned = apierr.Invalid("that message is already pinned")
var errNotPinned = apierr.Invalid("that message is not pinned")
