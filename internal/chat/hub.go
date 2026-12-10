package chat

import (
	"context"
	"sync"
	"time"

	litecomv1 "github.com/dankennedy/litecom/gen/litecom/v1"
	"github.com/dankennedy/litecom/internal/store"
)

// hub holds the live state needed to route frames: channel membership and each user's
// connections and presence. Membership changes only from the sequencer, after the store has
// committed them, so the hub never disagrees with the event order clients see.
type hub struct {
	mu       sync.RWMutex
	members  map[int64]map[int64]struct{} // channel id -> user ids
	conns    map[int64]map[*conn]struct{} // user id -> connections
	presence map[int64]litecomv1.Presence // users not offline
	offline  map[int64]*time.Timer        // pending offline transitions
	grace    time.Duration
}

func newHub(grace time.Duration) *hub {
	return &hub{
		members:  map[int64]map[int64]struct{}{},
		conns:    map[int64]map[*conn]struct{}{},
		presence: map[int64]litecomv1.Presence{},
		offline:  map[int64]*time.Timer{},
		grace:    grace,
	}
}

func (h *hub) load(ctx context.Context, s store.Store) error {
	users, err := s.ListUsers(ctx)
	if err != nil {
		return err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, u := range users {
		chans, _, err := s.ChannelsForUser(ctx, u.ID)
		if err != nil {
			return err
		}
		for _, c := range chans {
			h.addMemberLocked(c.ID, u.ID)
		}
	}
	return nil
}

func (h *hub) addMemberLocked(channelID, userID int64) {
	m := h.members[channelID]
	if m == nil {
		m = map[int64]struct{}{}
		h.members[channelID] = m
	}
	m[userID] = struct{}{}
}

func (h *hub) addMember(channelID, userID int64) {
	h.mu.Lock()
	h.addMemberLocked(channelID, userID)
	h.mu.Unlock()
}

func (h *hub) removeMember(channelID, userID int64) {
	h.mu.Lock()
	delete(h.members[channelID], userID)
	h.mu.Unlock()
}

func (h *hub) isMember(channelID, userID int64) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	_, ok := h.members[channelID][userID]
	return ok
}

func (h *hub) memberIDs(channelID int64) []int64 {
	h.mu.RLock()
	defer h.mu.RUnlock()
	ids := make([]int64, 0, len(h.members[channelID]))
	for id := range h.members[channelID] {
		ids = append(ids, id)
	}
	return ids
}

// publish sends an event to every connection of every member of its channel.
func (h *hub) publish(ev *litecomv1.Event) {
	o := outbound{pos: ev.GetPos(), frame: newFrame(&litecomv1.ServerFrame{Kind: &litecomv1.ServerFrame_Event{Event: &litecomv1.EventPush{Event: ev}}})}
	h.mu.RLock()
	defer h.mu.RUnlock()
	for uid := range h.members[ev.GetChannelId()] {
		for c := range h.conns[uid] {
			c.enqueue(o)
		}
	}
}

// sendToUser pushes a frame to all the user's connections except skip.
func (h *hub) sendToUser(userID int64, msg *litecomv1.ServerFrame, skip *conn) {
	o := outbound{frame: newFrame(msg)}
	h.mu.RLock()
	defer h.mu.RUnlock()
	for c := range h.conns[userID] {
		if c != skip {
			c.enqueue(o)
		}
	}
}

func (h *hub) broadcast(msg *litecomv1.ServerFrame) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	h.broadcastLocked(msg)
}

func (h *hub) broadcastLocked(msg *litecomv1.ServerFrame) {
	o := outbound{frame: newFrame(msg)}
	for _, cs := range h.conns {
		for c := range cs {
			c.enqueue(o)
		}
	}
}

func presenceFrame(userID int64, p litecomv1.Presence) *litecomv1.ServerFrame {
	return &litecomv1.ServerFrame{Kind: &litecomv1.ServerFrame_PresenceChanged{PresenceChanged: &litecomv1.PresenceChanged{UserId: userID, Presence: p}}}
}

// register adds a connection. A user's first connection makes them online, unless they were
// within the offline grace period, in which case others never saw them leave.
func (h *hub) register(c *conn) {
	h.mu.Lock()
	defer h.mu.Unlock()
	cs := h.conns[c.userID]
	if cs == nil {
		cs = map[*conn]struct{}{}
		h.conns[c.userID] = cs
	}
	cs[c] = struct{}{}
	if t, ok := h.offline[c.userID]; ok {
		t.Stop()
		delete(h.offline, c.userID)
		return
	}
	if _, ok := h.presence[c.userID]; !ok {
		h.presence[c.userID] = litecomv1.Presence_PRESENCE_ONLINE
		h.broadcastLocked(presenceFrame(c.userID, litecomv1.Presence_PRESENCE_ONLINE))
	}
}

// unregister removes a connection; the user goes offline after the grace period if no other
// connection remains or appears.
func (h *hub) unregister(c *conn) {
	h.mu.Lock()
	defer h.mu.Unlock()
	cs := h.conns[c.userID]
	delete(cs, c)
	if len(cs) > 0 {
		return
	}
	delete(h.conns, c.userID)
	uid := c.userID
	h.offline[uid] = time.AfterFunc(h.grace, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if len(h.conns[uid]) > 0 {
			return
		}
		delete(h.offline, uid)
		delete(h.presence, uid)
		h.broadcastLocked(presenceFrame(uid, litecomv1.Presence_PRESENCE_OFFLINE))
	})
}

func (h *hub) setPresence(userID int64, p litecomv1.Presence) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.presence[userID] == p {
		return
	}
	h.presence[userID] = p
	h.broadcastLocked(presenceFrame(userID, p))
}

func (h *hub) presenceOf(userID int64) litecomv1.Presence {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if p, ok := h.presence[userID]; ok {
		return p
	}
	return litecomv1.Presence_PRESENCE_OFFLINE
}

func (h *hub) presenceSnapshot() []*litecomv1.PresenceChanged {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make([]*litecomv1.PresenceChanged, 0, len(h.presence))
	for uid, p := range h.presence {
		out = append(out, &litecomv1.PresenceChanged{UserId: uid, Presence: p})
	}
	return out
}

// closeSession closes every connection using the session, after logout.
func (h *hub) closeSession(tokenHash []byte) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, cs := range h.conns {
		for c := range cs {
			if c.tokenHash == string(tokenHash) {
				c.kill("signed out")
			}
		}
	}
}

// closeUser closes every connection of a user, for a revoked bot token.
func (h *hub) closeUser(userID int64, reason string) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for c := range h.conns[userID] {
		c.kill(reason)
	}
}

func (h *hub) closeAll(reason string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, cs := range h.conns {
		for c := range cs {
			c.kill(reason)
		}
	}
	for uid, t := range h.offline {
		t.Stop()
		delete(h.offline, uid)
	}
}
