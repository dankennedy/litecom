package chat

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"google.golang.org/protobuf/proto"

	litecomv1 "github.com/dankennedy/litecom/gen/litecom/v1"
	"github.com/dankennedy/litecom/internal/apierr"
	"github.com/dankennedy/litecom/internal/store"
)

const maxRetentionDays = 3650

func (s *Service) setRetention(ctx context.Context, c *conn, id uint64, u store.User, req *litecomv1.SetRetention) error {
	if u.Role != store.RoleAdmin {
		return apierr.Forbidden
	}
	if req.GetDays() < 0 || req.GetDays() > maxRetentionDays {
		return apierr.Invalid("retention is 0 (server default) to %d days", maxRetentionDays)
	}
	if err := s.store.SetChannelRetention(ctx, req.GetChannelId(), int(req.GetDays())); err != nil {
		return storeErr(err)
	}
	c.reply(id, &litecomv1.ServerFrame{Kind: &litecomv1.ServerFrame_Ok{Ok: &litecomv1.Ok{}}})
	for _, uid := range s.hub.memberIDs(req.GetChannelId()) {
		if m, err := s.membership(ctx, req.GetChannelId(), uid); err == nil {
			s.hub.sendToUser(uid, membershipFrame(m), nil)
		}
	}
	return nil
}

// enforceRetention periodically expires messages older than each channel's retention period
// (Q-61: the default keeps everything). Expired messages keep their seq, so ordering and resume
// are unaffected; their text, files, search entries and mentions are removed. Clients that
// already hold the text keep it until they reload.
func (s *Service) enforceRetention() {
	t := time.NewTicker(s.cfg.RetentionSweep)
	defer t.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-t.C:
			if err := s.ExpireOldMessages(context.Background(), time.Now()); err != nil {
				s.log.Warn("retention run failed", "error", err)
			}
		}
	}
}

// ExpireOldMessages runs retention as of now. The background job calls it every RetentionSweep;
// tests call it with a future time.
func (s *Service) ExpireOldMessages(ctx context.Context, now time.Time) error {
	ids, err := s.store.ChannelIDs(ctx)
	if err != nil {
		return err
	}
	for _, id := range ids {
		ch, err := s.store.ChannelByID(ctx, id)
		if err != nil {
			return err
		}
		days := ch.RetentionDays
		if days == 0 {
			days = s.cfg.DefaultRetentionDays
		}
		if days <= 0 {
			continue
		}
		if err := s.expireChannel(ctx, id, now.AddDate(0, 0, -days)); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) expireChannel(ctx context.Context, channelID int64, cutoff time.Time) error {
	key := "retention_seq_" + strconv.FormatInt(channelID, 10)
	progress, err := s.store.Meta(ctx, key)
	if err != nil {
		return err
	}
	after, _ := strconv.ParseInt(progress, 10, 64)
	for {
		evs, err := s.store.EventsCreatedBefore(ctx, channelID, cutoff, after, 200)
		if err != nil || len(evs) == 0 {
			return err
		}
		for _, ev := range evs {
			// Expiry runs in the sequencer so it cannot interleave with an edit of the same message.
			err := s.inSequence(ctx, func() error { return s.expireEvent(ctx, ev) })
			if err != nil {
				return fmt.Errorf("expire %d/%d: %w", channelID, ev.Seq, err)
			}
			after = ev.Seq
		}
		if err := s.store.SetMeta(ctx, key, strconv.FormatInt(after, 10)); err != nil {
			return err
		}
	}
}

func (s *Service) expireEvent(ctx context.Context, ev store.Event) error {
	switch ev.Kind {
	case kindPosted:
		payload, _ := proto.Marshal(&litecomv1.Event{Body: &litecomv1.Event_MessagePosted{MessagePosted: &litecomv1.MessagePosted{Expired: true}}})
		return s.store.ExpireMessage(ctx, ev.ChannelID, ev.Seq, payload)
	case kindEdited:
		payload, _ := proto.Marshal(&litecomv1.Event{Body: &litecomv1.Event_MessageEdited{MessageEdited: &litecomv1.MessageEdited{TargetSeq: ev.TargetSeq}}})
		return s.store.ScrubEvent(ctx, ev.ChannelID, ev.Seq, payload)
	}
	return nil
}

// isExpired reports whether a stored message was removed by retention.
func isExpired(ev store.Event) bool {
	if ev.Kind != kindPosted {
		return false
	}
	pe, err := decodeEvent(ev)
	return err == nil && pe.GetMessagePosted().GetExpired()
}
