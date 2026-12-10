package chat

import (
	"context"
	"strconv"

	"github.com/dankennedy/litecom/internal/store"
)

const defaultChannelKey = "default_channel_id"

// EnsureDefaultChannel makes sure the default channel exists and every person is in it. It runs
// at start-up, after the first admin is set up and after each registration. Bots are left out:
// like Slack's, they join the channels they are added to.
func (s *Service) EnsureDefaultChannel(ctx context.Context) error {
	name := s.cfg.DefaultChannel
	if name == "" {
		return nil
	}
	return s.inSequence(ctx, func() error {
		users, err := s.store.ListUsers(ctx)
		if err != nil {
			return err
		}
		id := s.defaultChannel.Load()
		if id == 0 {
			v, err := s.store.Meta(ctx, defaultChannelKey)
			if err != nil {
				return err
			}
			id, _ = strconv.ParseInt(v, 10, 64)
		}
		if id == 0 {
			if id, err = s.adoptOrCreateDefault(ctx, name, users); err != nil || id == 0 {
				return err
			}
			if err := s.store.SetMeta(ctx, defaultChannelKey, strconv.FormatInt(id, 10)); err != nil {
				return err
			}
		}
		s.defaultChannel.Store(id)
		for _, u := range users {
			if u.Role == store.RoleBot || s.hub.isMember(id, u.ID) {
				continue
			}
			if err := s.join(ctx, nil, 0, u.ID, u.ID, id); err != nil {
				return err
			}
		}
		return nil
	})
}

// adoptOrCreateDefault returns an existing public channel with the name, or creates one owned by
// the first admin. It returns 0 before any admin exists (a server awaiting setup).
func (s *Service) adoptOrCreateDefault(ctx context.Context, name string, users []store.User) (int64, error) {
	channels, err := s.store.PublicChannels(ctx)
	if err != nil {
		return 0, err
	}
	for _, c := range channels {
		if c.Name == name {
			return c.ID, nil
		}
	}
	for _, u := range users {
		if u.Role == store.RoleAdmin {
			ch, err := s.store.CreateChannel(ctx, store.NewChannel{Kind: store.ChannelPublic, Name: name, CreatedBy: u.ID})
			return ch.ID, storeErr(err)
		}
	}
	return 0, nil
}
