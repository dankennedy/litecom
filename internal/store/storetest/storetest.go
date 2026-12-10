// Package storetest is the conformance suite every store.Store implementation must pass.
package storetest

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dankennedy/litecom/internal/store"
)

// Open returns a new, empty store. The suite closes it.
type Open func(t *testing.T) store.Store

// Run runs the whole conformance suite against stores created by open.
func Run(t *testing.T, open Open) {
	tests := []struct {
		name string
		fn   func(t *testing.T, s store.Store)
	}{
		{"Users", testUsers},
		{"Sessions", testSessions},
		{"Channels", testChannels},
		{"Membership", testMembership},
		{"AppendAssignsGaplessSeqPerChannel", testAppendSeq},
		{"AppendIsIdempotent", testAppendIdempotent},
		{"AppendRejectsReusedIDInOtherChannel", testAppendConflict},
		{"AppendToMissingChannel", testAppendMissingChannel},
		{"ConcurrentAppendsStayGapless", testConcurrentAppends},
		{"ConcurrentRetriesStoreOnce", testConcurrentRetries},
		{"EventsPaging", testEventsPaging},
		{"EventsSinceFollowsMembership", testEventsSince},
		{"ReadMarkersOnlyMoveForward", testReadMarkers},
		{"FirstUserIsCreatedOnce", testFirstUser},
		{"SessionTouch", testSessionTouch},
		{"Invites", testInvites},
		{"DirectChannels", testDirectChannels},
		{"PublicChannelDirectory", testPublicChannels},
		{"EventBySeq", testEventBySeq},
		{"ChangesApplyWithTheirEvent", testChannelChanges},
		{"EventsTargeting", testEventsTargeting},
		{"Reactions", testReactions},
		{"MentionCounts", testMentionCounts},
		{"NotifyLevel", testNotifyLevel},
		{"EventsInThread", testEventsInThread},
		{"Profiles", testProfiles},
		{"Commands", testCommands},
		{"WebhooksAndOutbox", testWebhooksAndOutbox},
		{"Passkeys", testPasskeys},
		{"Files", testFiles},
		{"Search", testSearch},
		{"PinsAndThreadFollows", testPinsAndThreads},
		{"Retention", testRetention},
		{"ActiveCalls", testActiveCalls},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := open(t)
			t.Cleanup(func() { _ = s.Close() })
			tc.fn(t, s)
		})
	}
}

func ctx(t *testing.T) context.Context { return t.Context() }

func mustUser(t *testing.T, s store.Store, name string) store.User {
	t.Helper()
	u, err := s.CreateUser(ctx(t), store.NewUser{Username: name, DisplayName: name, Role: store.RoleMember})
	if err != nil {
		t.Fatalf("CreateUser(%s): %v", name, err)
	}
	return u
}

func mustChannel(t *testing.T, s store.Store, name string, members ...int64) store.Channel {
	t.Helper()
	c, err := s.CreateChannel(ctx(t), store.NewChannel{Kind: store.ChannelPublic, Name: name, CreatedBy: members[0], MemberIDs: members})
	if err != nil {
		t.Fatalf("CreateChannel(%s): %v", name, err)
	}
	return c
}

func mustAppend(t *testing.T, s store.Store, channelID, authorID int64, clientMsgID string) store.Event {
	t.Helper()
	ev, dup, err := s.AppendEvent(ctx(t), store.NewEvent{ChannelID: channelID, AuthorID: authorID, ClientMsgID: clientMsgID, Kind: 1, Payload: []byte(clientMsgID)})
	if err != nil {
		t.Fatalf("AppendEvent(%s): %v", clientMsgID, err)
	}
	if dup {
		t.Fatalf("AppendEvent(%s): unexpected duplicate", clientMsgID)
	}
	return ev
}

func testUsers(t *testing.T, s store.Store) {
	u, err := s.CreateUser(ctx(t), store.NewUser{Username: "alice", DisplayName: "Alice", Email: "alice@example.com", PasswordHash: []byte{1, 2}, Role: store.RoleAdmin})
	if err != nil {
		t.Fatal(err)
	}
	if u.ID == 0 || u.CreatedAt.IsZero() {
		t.Fatalf("CreateUser returned %+v", u)
	}
	if _, err := s.CreateUser(ctx(t), store.NewUser{Username: "ALICE", DisplayName: "x", Role: store.RoleMember}); !errors.Is(err, store.ErrExists) {
		t.Fatalf("duplicate username (different case): got %v, want ErrExists", err)
	}
	got, err := s.UserByUsername(ctx(t), "Alice")
	if err != nil || got.ID != u.ID || got.Role != store.RoleAdmin || string(got.PasswordHash) != "\x01\x02" {
		t.Fatalf("UserByUsername: %+v, %v", got, err)
	}
	if got, err := s.UserByID(ctx(t), u.ID); err != nil || got.Username != "alice" || got.Email != "alice@example.com" {
		t.Fatalf("UserByID: %+v, %v", got, err)
	}
	if _, err := s.UserByID(ctx(t), u.ID+100); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing user: got %v, want ErrNotFound", err)
	}
	mustUser(t, s, "bob")
	all, err := s.ListUsers(ctx(t))
	if err != nil || len(all) != 2 {
		t.Fatalf("ListUsers: %d users, %v", len(all), err)
	}
	if n, err := s.CountUsers(ctx(t)); err != nil || n != 2 {
		t.Fatalf("CountUsers = %d, %v", n, err)
	}
}

func testSessions(t *testing.T, s store.Store) {
	u := mustUser(t, s, "alice")
	now := time.Now().Truncate(time.Millisecond)
	sess := store.Session{TokenHash: []byte("hash-1"), UserID: u.ID, CreatedAt: now, ExpiresAt: now.Add(time.Hour)}
	if err := s.CreateSession(ctx(t), sess); err != nil {
		t.Fatal(err)
	}
	got, err := s.SessionByTokenHash(ctx(t), []byte("hash-1"))
	if err != nil || got.UserID != u.ID || !got.ExpiresAt.Equal(sess.ExpiresAt) {
		t.Fatalf("SessionByTokenHash: %+v, %v", got, err)
	}
	if err := s.CreateSession(ctx(t), store.Session{TokenHash: []byte("hash-2"), UserID: u.ID, CreatedAt: now, ExpiresAt: now.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteSessionsForUser(ctx(t), u.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SessionByTokenHash(ctx(t), []byte("hash-2")); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("session survived DeleteSessionsForUser: %v", err)
	}
	if err := s.DeleteSession(ctx(t), []byte("hash-1")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SessionByTokenHash(ctx(t), []byte("hash-1")); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("deleted session: got %v, want ErrNotFound", err)
	}
}

func testChannels(t *testing.T, s store.Store) {
	a, b := mustUser(t, s, "alice"), mustUser(t, s, "bob")
	c := mustChannel(t, s, "general", a.ID, b.ID)
	if c.ID == 0 || c.LastSeq != 0 || c.Name != "general" {
		t.Fatalf("CreateChannel returned %+v", c)
	}
	if _, err := s.CreateChannel(ctx(t), store.NewChannel{Kind: store.ChannelPublic, Name: "General", CreatedBy: a.ID}); !errors.Is(err, store.ErrExists) {
		t.Fatalf("duplicate channel name: got %v, want ErrExists", err)
	}
	// Direct channels have no name, so several may exist.
	for range 2 {
		if _, err := s.CreateChannel(ctx(t), store.NewChannel{Kind: store.ChannelDirect, CreatedBy: a.ID, MemberIDs: []int64{a.ID, b.ID}}); err != nil {
			t.Fatalf("direct channel: %v", err)
		}
	}
	mustAppend(t, s, c.ID, a.ID, "m1")
	got, err := s.ChannelByID(ctx(t), c.ID)
	if err != nil || got.LastSeq != 1 {
		t.Fatalf("ChannelByID after one append: %+v, %v", got, err)
	}
	if _, err := s.ChannelByID(ctx(t), c.ID+100); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing channel: got %v, want ErrNotFound", err)
	}
}

func testMembership(t *testing.T, s store.Store) {
	a, b, c := mustUser(t, s, "alice"), mustUser(t, s, "bob"), mustUser(t, s, "carol")
	ch := mustChannel(t, s, "general", a.ID, b.ID)
	if err := s.AddMember(ctx(t), ch.ID, c.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.AddMember(ctx(t), ch.ID, c.ID); err != nil {
		t.Fatalf("adding an existing member should be a no-op: %v", err)
	}
	ms, err := s.Members(ctx(t), ch.ID)
	if err != nil || len(ms) != 3 {
		t.Fatalf("Members: %d, %v", len(ms), err)
	}
	if err := s.RemoveMember(ctx(t), ch.ID, b.ID); err != nil {
		t.Fatal(err)
	}
	chans, members, err := s.ChannelsForUser(ctx(t), b.ID)
	if err != nil || len(chans) != 0 || len(members) != 0 {
		t.Fatalf("ChannelsForUser after removal: %v %v %v", chans, members, err)
	}
	chans, members, err = s.ChannelsForUser(ctx(t), c.ID)
	if err != nil || len(chans) != 1 || chans[0].ID != ch.ID || members[0].UserID != c.ID {
		t.Fatalf("ChannelsForUser: %v %v %v", chans, members, err)
	}
	if err := s.AddMember(ctx(t), ch.ID+100, c.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("AddMember to missing channel: got %v, want ErrNotFound", err)
	}
}

func testAppendSeq(t *testing.T, s store.Store) {
	a := mustUser(t, s, "alice")
	c1, c2 := mustChannel(t, s, "one", a.ID), mustChannel(t, s, "two", a.ID)
	var lastPos int64
	for i, ch := range []int64{c1.ID, c2.ID, c1.ID, c1.ID, c2.ID} {
		ev := mustAppend(t, s, ch, a.ID, fmt.Sprintf("m%d", i))
		if ev.Pos <= lastPos {
			t.Fatalf("pos not increasing: %d after %d", ev.Pos, lastPos)
		}
		lastPos = ev.Pos
	}
	for ch, want := range map[int64]int64{c1.ID: 3, c2.ID: 2} {
		evs, err := s.Events(ctx(t), ch, 0, 100)
		if err != nil || int64(len(evs)) != want {
			t.Fatalf("Events(%d): %d events, %v", ch, len(evs), err)
		}
		for i, ev := range evs {
			if ev.Seq != int64(i+1) {
				t.Fatalf("channel %d event %d has seq %d", ch, i, ev.Seq)
			}
		}
	}
	head, err := s.HeadPos(ctx(t))
	if err != nil || head != lastPos {
		t.Fatalf("HeadPos = %d, %v; want %d", head, err, lastPos)
	}
}

func testAppendIdempotent(t *testing.T, s store.Store) {
	a := mustUser(t, s, "alice")
	c := mustChannel(t, s, "general", a.ID)
	first := mustAppend(t, s, c.ID, a.ID, "same")
	again, dup, err := s.AppendEvent(ctx(t), store.NewEvent{ChannelID: c.ID, AuthorID: a.ID, ClientMsgID: "same", Kind: 1, Payload: []byte("retry")})
	if err != nil || !dup || again.Seq != first.Seq || again.Pos != first.Pos || string(again.Payload) != "same" {
		t.Fatalf("retry: %+v dup=%v err=%v; want the original event", again, dup, err)
	}
	// The same id from another author is a different message.
	b := mustUser(t, s, "bob")
	if ev := mustAppend(t, s, c.ID, b.ID, "same"); ev.Seq != 2 {
		t.Fatalf("other author's message got seq %d, want 2", ev.Seq)
	}
	// Server events without a client id are never de-duplicated.
	for range 2 {
		if _, dup, err := s.AppendEvent(ctx(t), store.NewEvent{ChannelID: c.ID, AuthorID: a.ID, Kind: 2}); err != nil || dup {
			t.Fatalf("server event: dup=%v err=%v", dup, err)
		}
	}
}

func testAppendConflict(t *testing.T, s store.Store) {
	a := mustUser(t, s, "alice")
	c1, c2 := mustChannel(t, s, "one", a.ID), mustChannel(t, s, "two", a.ID)
	mustAppend(t, s, c1.ID, a.ID, "id-1")
	if _, _, err := s.AppendEvent(ctx(t), store.NewEvent{ChannelID: c2.ID, AuthorID: a.ID, ClientMsgID: "id-1", Kind: 1}); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("reused id in other channel: got %v, want ErrConflict", err)
	}
	if ch, _ := s.ChannelByID(ctx(t), c2.ID); ch.LastSeq != 0 {
		t.Fatalf("rejected append advanced the channel to seq %d", ch.LastSeq)
	}
}

func testAppendMissingChannel(t *testing.T, s store.Store) {
	a := mustUser(t, s, "alice")
	if _, _, err := s.AppendEvent(ctx(t), store.NewEvent{ChannelID: 999, AuthorID: a.ID, ClientMsgID: "x", Kind: 1}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("got %v, want ErrNotFound", err)
	}
}

func testConcurrentAppends(t *testing.T, s store.Store) {
	a := mustUser(t, s, "alice")
	chans := []int64{mustChannel(t, s, "one", a.ID).ID, mustChannel(t, s, "two", a.ID).ID}
	const writers, perWriter = 8, 40
	var wg sync.WaitGroup
	errs := make(chan error, writers)
	for w := range writers {
		wg.Go(func() {
			for i := range perWriter {
				ch := chans[(w+i)%len(chans)]
				if _, _, err := s.AppendEvent(context.Background(), store.NewEvent{ChannelID: ch, AuthorID: a.ID, ClientMsgID: fmt.Sprintf("w%d-%d", w, i), Kind: 1}); err != nil {
					errs <- err
					return
				}
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	total := 0
	for _, ch := range chans {
		evs, err := s.Events(ctx(t), ch, 0, writers*perWriter)
		if err != nil {
			t.Fatal(err)
		}
		var lastPos int64
		for i, ev := range evs {
			if ev.Seq != int64(i+1) {
				t.Fatalf("channel %d: event %d has seq %d (gap or duplicate)", ch, i, ev.Seq)
			}
			if ev.Pos <= lastPos {
				t.Fatalf("channel %d: pos %d not after %d; seq and pos orders disagree", ch, ev.Pos, lastPos)
			}
			lastPos = ev.Pos
		}
		total += len(evs)
	}
	if total != writers*perWriter {
		t.Fatalf("stored %d events, want %d", total, writers*perWriter)
	}
}

func testConcurrentRetries(t *testing.T, s store.Store) {
	a := mustUser(t, s, "alice")
	c := mustChannel(t, s, "general", a.ID)
	const attempts = 10
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		seqs = map[int64]int{}
		dups int
	)
	for range attempts {
		wg.Go(func() {
			ev, dup, err := s.AppendEvent(context.Background(), store.NewEvent{ChannelID: c.ID, AuthorID: a.ID, ClientMsgID: "retry-me", Kind: 1})
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				t.Errorf("AppendEvent: %v", err)
				return
			}
			seqs[ev.Seq]++
			if dup {
				dups++
			}
		})
	}
	wg.Wait()
	if len(seqs) != 1 || dups != attempts-1 {
		t.Fatalf("seqs %v, %d duplicates; want one event and %d duplicates", seqs, dups, attempts-1)
	}
}

func testEventsPaging(t *testing.T, s store.Store) {
	a := mustUser(t, s, "alice")
	c := mustChannel(t, s, "general", a.ID)
	for i := range 10 {
		mustAppend(t, s, c.ID, a.ID, fmt.Sprintf("m%d", i))
	}
	evs, err := s.Events(ctx(t), c.ID, 4, 3)
	if err != nil || len(evs) != 3 || evs[0].Seq != 5 || evs[2].Seq != 7 {
		t.Fatalf("Events(after 4, limit 3): %v, %v", seqsOf(evs), err)
	}
	if string(evs[0].Payload) != "m4" || evs[0].ClientMsgID != "m4" || evs[0].CreatedAt.IsZero() {
		t.Fatalf("event fields not round-tripped: %+v", evs[0])
	}
	evs, err = s.EventsBefore(ctx(t), c.ID, 4, 10)
	if err != nil || len(evs) != 3 || evs[0].Seq != 3 || evs[2].Seq != 1 {
		t.Fatalf("EventsBefore(4): %v, %v", seqsOf(evs), err)
	}
}

func testEventsSince(t *testing.T, s store.Store) {
	a, b := mustUser(t, s, "alice"), mustUser(t, s, "bob")
	shared := mustChannel(t, s, "shared", a.ID, b.ID)
	private := mustChannel(t, s, "alice-only", a.ID)
	e1 := mustAppend(t, s, shared.ID, a.ID, "s1")
	mustAppend(t, s, private.ID, a.ID, "p1")
	e3 := mustAppend(t, s, shared.ID, a.ID, "s2")

	evs, err := s.EventsSince(ctx(t), b.ID, 0, 100)
	if err != nil || len(evs) != 2 || evs[0].Pos != e1.Pos || evs[1].Pos != e3.Pos {
		t.Fatalf("bob EventsSince(0): %v, %v; want only the shared channel", seqsOf(evs), err)
	}
	evs, err = s.EventsSince(ctx(t), a.ID, e1.Pos, 1)
	if err != nil || len(evs) != 1 || evs[0].ClientMsgID != "p1" {
		t.Fatalf("alice EventsSince(e1, limit 1): %v, %v", seqsOf(evs), err)
	}
}

func testReadMarkers(t *testing.T, s store.Store) {
	a := mustUser(t, s, "alice")
	c := mustChannel(t, s, "general", a.ID)
	for _, step := range []struct{ set, want int64 }{{5, 5}, {3, 5}, {9, 9}} {
		got, err := s.SetReadMarker(ctx(t), c.ID, a.ID, step.set)
		if err != nil || got != step.want {
			t.Fatalf("SetReadMarker(%d) = %d, %v; want %d", step.set, got, err, step.want)
		}
	}
	_, members, err := s.ChannelsForUser(ctx(t), a.ID)
	if err != nil || members[0].ReadSeq != 9 {
		t.Fatalf("ReadSeq = %v, %v; want 9", members, err)
	}
	if _, err := s.SetReadMarker(ctx(t), c.ID+100, a.ID, 1); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("non-member read marker: got %v, want ErrNotFound", err)
	}
}

func testFirstUser(t *testing.T, s store.Store) {
	const attempts = 8
	var wg sync.WaitGroup
	results := make(chan error, attempts)
	for i := range attempts {
		wg.Go(func() {
			_, err := s.CreateFirstUser(context.Background(), store.NewUser{Username: fmt.Sprintf("admin%d", i), DisplayName: "Admin", Role: store.RoleAdmin})
			results <- err
		})
	}
	wg.Wait()
	close(results)
	created := 0
	for err := range results {
		switch {
		case err == nil:
			created++
		case !errors.Is(err, store.ErrExists):
			t.Fatalf("CreateFirstUser: %v", err)
		}
	}
	if n, _ := s.CountUsers(ctx(t)); created != 1 || n != 1 {
		t.Fatalf("%d calls succeeded and %d users exist; want exactly one", created, n)
	}
}

func testSessionTouch(t *testing.T, s store.Store) {
	u := mustUser(t, s, "alice")
	now := time.Now().Truncate(time.Millisecond)
	if err := s.CreateSession(ctx(t), store.Session{TokenHash: []byte("h"), UserID: u.ID, CreatedAt: now, LastUsedAt: now, ExpiresAt: now.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	later := now.Add(time.Minute)
	if err := s.TouchSession(ctx(t), []byte("h"), later, later.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	got, err := s.SessionByTokenHash(ctx(t), []byte("h"))
	if err != nil || !got.LastUsedAt.Equal(later) || !got.ExpiresAt.Equal(later.Add(2*time.Hour)) {
		t.Fatalf("after touch: %+v, %v", got, err)
	}
	if err := s.TouchSession(ctx(t), []byte("missing"), later, later); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("touching a missing session: got %v, want ErrNotFound", err)
	}
}

func testInvites(t *testing.T, s store.Store) {
	admin := mustUser(t, s, "admin")
	mustUser(t, s, "taken")
	now := time.Now().Truncate(time.Millisecond)
	inv := store.Invite{TokenHash: []byte("inv-1"), Email: "new@example.com", CreatedBy: admin.ID, CreatedAt: now, ExpiresAt: now.Add(time.Hour)}
	if err := s.CreateInvite(ctx(t), inv); err != nil {
		t.Fatal(err)
	}
	got, err := s.InviteByTokenHash(ctx(t), []byte("inv-1"))
	if err != nil || got.Email != inv.Email || !got.UsedAt.IsZero() || !got.ExpiresAt.Equal(inv.ExpiresAt) {
		t.Fatalf("InviteByTokenHash: %+v, %v", got, err)
	}

	// A taken username fails without using up the invite.
	if _, err := s.RegisterWithInvite(ctx(t), []byte("inv-1"), store.NewUser{Username: "taken", DisplayName: "x", Role: store.RoleMember}, now); !errors.Is(err, store.ErrExists) {
		t.Fatalf("taken username: got %v, want ErrExists", err)
	}
	u, err := s.RegisterWithInvite(ctx(t), []byte("inv-1"), store.NewUser{Username: "newbie", DisplayName: "New", Email: inv.Email, Role: store.RoleMember}, now)
	if err != nil || u.Username != "newbie" {
		t.Fatalf("RegisterWithInvite: %+v, %v", u, err)
	}
	if got, _ := s.InviteByTokenHash(ctx(t), []byte("inv-1")); got.UsedBy != u.ID || got.UsedAt.IsZero() {
		t.Fatalf("invite not marked used: %+v", got)
	}
	if _, err := s.RegisterWithInvite(ctx(t), []byte("inv-1"), store.NewUser{Username: "second", DisplayName: "x", Role: store.RoleMember}, now); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("reused invite: got %v, want ErrNotFound", err)
	}

	expired := store.Invite{TokenHash: []byte("inv-2"), Email: "late@example.com", CreatedBy: admin.ID, CreatedAt: now, ExpiresAt: now.Add(time.Minute)}
	if err := s.CreateInvite(ctx(t), expired); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RegisterWithInvite(ctx(t), []byte("inv-2"), store.NewUser{Username: "late", DisplayName: "x", Role: store.RoleMember}, now.Add(time.Minute)); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expired invite: got %v, want ErrNotFound", err)
	}
	if _, err := s.RegisterWithInvite(ctx(t), []byte("nope"), store.NewUser{Username: "x", DisplayName: "x", Role: store.RoleMember}, now); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown invite: got %v, want ErrNotFound", err)
	}
}

func testDirectChannels(t *testing.T, s store.Store) {
	a, b := mustUser(t, s, "alice"), mustUser(t, s, "bob")
	key := store.DirectKey([]int64{b.ID, a.ID, b.ID})
	if key != store.DirectKey([]int64{a.ID, b.ID}) {
		t.Fatalf("DirectKey is not canonical: %q", key)
	}
	c, err := s.CreateChannel(ctx(t), store.NewChannel{Kind: store.ChannelDirect, DirectKey: key, CreatedBy: a.ID, MemberIDs: []int64{a.ID, b.ID}})
	if err != nil || c.DirectKey != key {
		t.Fatalf("create direct: %+v, %v", c, err)
	}
	if _, err := s.CreateChannel(ctx(t), store.NewChannel{Kind: store.ChannelDirect, DirectKey: key, CreatedBy: b.ID, MemberIDs: []int64{a.ID, b.ID}}); !errors.Is(err, store.ErrExists) {
		t.Fatalf("second direct channel for the same pair: got %v, want ErrExists", err)
	}
	got, err := s.ChannelByDirectKey(ctx(t), key)
	if err != nil || got.ID != c.ID {
		t.Fatalf("ChannelByDirectKey: %+v, %v", got, err)
	}
	if _, err := s.ChannelByDirectKey(ctx(t), "0,1"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing direct key: got %v, want ErrNotFound", err)
	}
}

func testPublicChannels(t *testing.T, s store.Store) {
	a := mustUser(t, s, "alice")
	mustChannel(t, s, "zeta", a.ID)
	mustChannel(t, s, "alpha", a.ID)
	if _, err := s.CreateChannel(ctx(t), store.NewChannel{Kind: store.ChannelPrivate, Name: "secret", CreatedBy: a.ID}); err != nil {
		t.Fatal(err)
	}
	chans, err := s.PublicChannels(ctx(t))
	if err != nil || len(chans) != 2 || chans[0].Name != "alpha" || chans[1].Name != "zeta" {
		t.Fatalf("PublicChannels: %+v, %v", chans, err)
	}
}

func testEventBySeq(t *testing.T, s store.Store) {
	a := mustUser(t, s, "alice")
	c := mustChannel(t, s, "general", a.ID)
	mustAppend(t, s, c.ID, a.ID, "m1")
	want := mustAppend(t, s, c.ID, a.ID, "m2")
	got, err := s.EventBySeq(ctx(t), c.ID, 2)
	if err != nil || got.Pos != want.Pos || got.ClientMsgID != "m2" {
		t.Fatalf("EventBySeq: %+v, %v", got, err)
	}
	if _, err := s.EventBySeq(ctx(t), c.ID, 3); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing seq: got %v, want ErrNotFound", err)
	}
	if got, err := s.EventByClientMsgID(ctx(t), a.ID, "m2"); err != nil || got.Pos != want.Pos {
		t.Fatalf("EventByClientMsgID: %+v, %v", got, err)
	}
	if _, err := s.EventByClientMsgID(ctx(t), a.ID+1, "m2"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("another author's id: got %v, want ErrNotFound", err)
	}
}

func testChannelChanges(t *testing.T, s store.Store) {
	a, b := mustUser(t, s, "alice"), mustUser(t, s, "bob")
	c := mustChannel(t, s, "general", a.ID)
	mustChannel(t, s, "taken", a.ID)
	topic := "Daily chatter"
	if _, _, err := s.AppendEvent(ctx(t), store.NewEvent{ChannelID: c.ID, AuthorID: a.ID, Kind: 1, Change: &store.ChannelChange{AddMember: b.ID, Name: "chat", Topic: &topic}}); err != nil {
		t.Fatal(err)
	}
	got, _ := s.ChannelByID(ctx(t), c.ID)
	if ms, _ := s.Members(ctx(t), c.ID); len(ms) != 2 || got.Name != "chat" || got.Topic != topic || got.LastSeq != 1 {
		t.Fatalf("after change: %+v, %d members", got, len(ms))
	}

	// A failing change stores nothing: no event, no partial change.
	if _, _, err := s.AppendEvent(ctx(t), store.NewEvent{ChannelID: c.ID, AuthorID: a.ID, Kind: 1, Change: &store.ChannelChange{RemoveMember: b.ID, Name: "taken"}}); !errors.Is(err, store.ErrExists) {
		t.Fatalf("rename to a taken name: got %v, want ErrExists", err)
	}
	got, _ = s.ChannelByID(ctx(t), c.ID)
	if ms, _ := s.Members(ctx(t), c.ID); len(ms) != 2 || got.LastSeq != 1 || got.Name != "chat" {
		t.Fatalf("failed change was partly applied: %+v, %d members", got, len(ms))
	}

	if _, _, err := s.AppendEvent(ctx(t), store.NewEvent{ChannelID: c.ID, AuthorID: b.ID, Kind: 1, Change: &store.ChannelChange{RemoveMember: b.ID}}); err != nil {
		t.Fatal(err)
	}
	if ms, _ := s.Members(ctx(t), c.ID); len(ms) != 1 || ms[0].UserID != a.ID {
		t.Fatalf("after removal: %+v", ms)
	}
}

func testEventsTargeting(t *testing.T, s store.Store) {
	a := mustUser(t, s, "alice")
	c := mustChannel(t, s, "general", a.ID)
	mustAppend(t, s, c.ID, a.ID, "m1")
	for i := range 2 {
		if _, _, err := s.AppendEvent(ctx(t), store.NewEvent{ChannelID: c.ID, AuthorID: a.ID, ClientMsgID: fmt.Sprintf("edit%d", i), Kind: 2, TargetSeq: 1}); err != nil {
			t.Fatal(err)
		}
	}
	evs, err := s.EventsTargeting(ctx(t), c.ID, 1)
	if err != nil || len(evs) != 2 || evs[0].ClientMsgID != "edit0" {
		t.Fatalf("EventsTargeting: %v, %v", seqsOf(evs), err)
	}
}

func testReactions(t *testing.T, s store.Store) {
	a, b := mustUser(t, s, "alice"), mustUser(t, s, "bob")
	c := mustChannel(t, s, "general", a.ID, b.ID)
	msg := mustAppend(t, s, c.ID, a.ID, "m1")
	react := func(user int64, add bool, emoji string) error {
		r := &store.Reaction{TargetSeq: msg.Seq, UserID: user, Emoji: emoji}
		change := &store.ChannelChange{AddReaction: r}
		if !add {
			change = &store.ChannelChange{RemoveReaction: r}
		}
		_, _, err := s.AppendEvent(ctx(t), store.NewEvent{ChannelID: c.ID, AuthorID: user, Kind: 13, TargetSeq: msg.Seq, Change: change})
		return err
	}
	for _, step := range []struct {
		user  int64
		add   bool
		emoji string
		want  error
	}{
		{a.ID, true, ":+1:", nil},
		{b.ID, true, ":+1:", nil},
		{b.ID, true, "🎉", nil},
		{a.ID, true, ":+1:", store.ErrExists},
		{a.ID, false, "🎉", store.ErrNotFound},
		{b.ID, false, ":+1:", nil},
	} {
		if err := react(step.user, step.add, step.emoji); !errors.Is(err, step.want) && !(err == nil && step.want == nil) {
			t.Fatalf("react %+v: got %v, want %v", step, err, step.want)
		}
	}
	rs, err := s.Reactions(ctx(t), c.ID, msg.Seq)
	if err != nil || len(rs) != 2 || rs[0].Emoji != ":+1:" || rs[0].UserID != a.ID || rs[1].Emoji != "🎉" {
		t.Fatalf("Reactions: %+v, %v", rs, err)
	}
	// Rejected reactions store no event.
	if ch, _ := s.ChannelByID(ctx(t), c.ID); ch.LastSeq != 5 {
		t.Fatalf("last seq %d, want 5 (one message and four accepted reaction changes)", ch.LastSeq)
	}
}

func testMentionCounts(t *testing.T, s store.Store) {
	a, b := mustUser(t, s, "alice"), mustUser(t, s, "bob")
	c := mustChannel(t, s, "general", a.ID, b.ID)
	mention := func(author int64, who ...int64) store.Event {
		ev, _, err := s.AppendEvent(ctx(t), store.NewEvent{ChannelID: c.ID, AuthorID: author, Kind: 10, Change: &store.ChannelChange{Mentions: who}})
		if err != nil {
			t.Fatal(err)
		}
		return ev
	}
	mention(a.ID, b.ID)
	mention(a.ID, 0)      // @channel
	mention(b.ID, 0)      // bob's own @channel does not count for bob
	last := mention(a.ID) // no mentions
	count := func(user int64) int64 {
		m, err := s.MemberOf(ctx(t), c.ID, user)
		if err != nil {
			t.Fatal(err)
		}
		return m.MentionCount
	}
	if n := count(b.ID); n != 2 {
		t.Fatalf("bob has %d mentions, want 2", n)
	}
	if n := count(a.ID); n != 1 {
		t.Fatalf("alice has %d mentions, want 1 (bob's @channel)", n)
	}
	if _, err := s.SetReadMarker(ctx(t), c.ID, b.ID, 1); err != nil {
		t.Fatal(err)
	}
	if n := count(b.ID); n != 1 {
		t.Fatalf("after reading seq 1 bob has %d mentions, want 1", n)
	}
	_, members, _ := s.ChannelsForUser(ctx(t), b.ID)
	if members[0].MentionCount != 1 {
		t.Fatalf("ChannelsForUser mention count %d, want 1", members[0].MentionCount)
	}
	s.SetReadMarker(ctx(t), c.ID, b.ID, last.Seq)
	if n := count(b.ID); n != 0 {
		t.Fatalf("after reading everything bob has %d mentions", n)
	}
	if _, err := s.MemberOf(ctx(t), c.ID, 999); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("non-member: got %v, want ErrNotFound", err)
	}
}

func testNotifyLevel(t *testing.T, s store.Store) {
	a := mustUser(t, s, "alice")
	c := mustChannel(t, s, "general", a.ID)
	if m, _ := s.MemberOf(ctx(t), c.ID, a.ID); m.NotifyLevel != store.NotifyAll {
		t.Fatalf("default notify level %d, want all", m.NotifyLevel)
	}
	if err := s.SetNotifyLevel(ctx(t), c.ID, a.ID, store.NotifyNone); err != nil {
		t.Fatal(err)
	}
	if m, _ := s.MemberOf(ctx(t), c.ID, a.ID); m.NotifyLevel != store.NotifyNone {
		t.Fatalf("notify level %d, want none", m.NotifyLevel)
	}
	if err := s.SetNotifyLevel(ctx(t), c.ID, a.ID+1, store.NotifyNone); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("non-member: got %v, want ErrNotFound", err)
	}
}

func testEventsInThread(t *testing.T, s store.Store) {
	a := mustUser(t, s, "alice")
	c := mustChannel(t, s, "general", a.ID)
	app := func(id string, root, target int64) store.Event {
		ev, _, err := s.AppendEvent(ctx(t), store.NewEvent{ChannelID: c.ID, AuthorID: a.ID, ClientMsgID: id, Kind: 10, ThreadRootSeq: root, TargetSeq: target})
		if err != nil {
			t.Fatal(err)
		}
		return ev
	}
	root := app("root", 0, 0)              // 1
	app("other", 0, 0)                     // 2
	reply := app("reply", root.Seq, 0)     // 3
	app("react-root", 0, root.Seq)         // 4: reaction on the root
	app("edit-reply", root.Seq, reply.Seq) // 5: edit of the reply carries the root
	app("unrelated", 0, 2)                 // 6
	evs, err := s.EventsInThread(ctx(t), c.ID, root.Seq, 100)
	if got := seqsOf(evs); err != nil || !slices.Equal(got, []int64{1, 3, 4, 5}) {
		t.Fatalf("EventsInThread: %v, %v", got, err)
	}
}

func testProfiles(t *testing.T, s store.Store) {
	a := mustUser(t, s, "alice")
	u, err := s.UpdateDisplayName(ctx(t), a.ID, "Alice Smith")
	if err != nil || u.DisplayName != "Alice Smith" {
		t.Fatalf("UpdateDisplayName: %+v, %v", u, err)
	}
	u, err = s.SetAvatar(ctx(t), a.ID, "avatars/1/1")
	if err != nil || u.AvatarKey != "avatars/1/1" || u.AvatarVersion != 1 {
		t.Fatalf("SetAvatar: %+v, %v", u, err)
	}
	u, err = s.SetAvatar(ctx(t), a.ID, "")
	if err != nil || u.AvatarKey != "" || u.AvatarVersion != 2 {
		t.Fatalf("SetAvatar back to the identicon: %+v, %v", u, err)
	}
	if _, err := s.SetAvatar(ctx(t), a.ID+100, "x"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing user: got %v, want ErrNotFound", err)
	}

	now := time.Now().Truncate(time.Millisecond)
	b := mustUser(t, s, "bob")
	if u, err = s.SetStatus(ctx(t), a.ID, store.Status{Emoji: "🌴", Text: "On holiday", Expires: now.Add(time.Hour)}); err != nil || u.Status.Text != "On holiday" || !u.Status.Expires.Equal(now.Add(time.Hour)) {
		t.Fatalf("SetStatus: %+v, %v", u.Status, err)
	}
	if _, err := s.SetStatus(ctx(t), b.ID, store.Status{Emoji: "🎧", Text: "Focusing"}); err != nil {
		t.Fatal(err)
	}
	cleared, err := s.ClearExpiredStatuses(ctx(t), now.Add(2*time.Hour))
	if err != nil || len(cleared) != 1 || cleared[0].ID != a.ID || cleared[0].Status.Text != "" {
		t.Fatalf("ClearExpiredStatuses: %+v, %v", cleared, err)
	}
	if got, _ := s.UserByID(ctx(t), b.ID); got.Status.Text != "Focusing" {
		t.Fatalf("a status without expiry was cleared: %+v", got.Status)
	}
}

func testCommands(t *testing.T, s store.Store) {
	a := mustUser(t, s, "alice")
	c, err := s.CreateCommand(ctx(t), store.Command{Name: "deploy", URL: "https://ci.example/hook", Secret: "s3cret", Description: "Deploy", CreatedBy: a.ID})
	if err != nil || c.ID == 0 || c.Secret != "s3cret" {
		t.Fatalf("CreateCommand: %+v, %v", c, err)
	}
	if _, err := s.CreateCommand(ctx(t), store.Command{Name: "deploy", URL: "x", Secret: "y", CreatedBy: a.ID}); !errors.Is(err, store.ErrExists) {
		t.Fatalf("duplicate name: got %v, want ErrExists", err)
	}
	if all, err := s.ListCommands(ctx(t)); err != nil || len(all) != 1 || all[0].URL != "https://ci.example/hook" {
		t.Fatalf("ListCommands: %+v, %v", all, err)
	}
	if err := s.DeleteCommand(ctx(t), c.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteCommand(ctx(t), c.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("second delete: got %v, want ErrNotFound", err)
	}
}

func testWebhooksAndOutbox(t *testing.T, s store.Store) {
	a := mustUser(t, s, "alice")
	bot, err := s.CreateUser(ctx(t), store.NewUser{Username: "hook-bot", DisplayName: "Hook", Role: store.RoleBot})
	if err != nil {
		t.Fatal(err)
	}
	c := mustChannel(t, s, "general", a.ID)
	in, err := s.CreateWebhook(ctx(t), store.Webhook{Kind: store.WebhookIncoming, Name: "CI", ChannelID: c.ID, TokenHash: []byte("tok"), BotUserID: bot.ID, CreatedBy: a.ID})
	if err != nil {
		t.Fatal(err)
	}
	out, err := s.CreateWebhook(ctx(t), store.Webhook{Kind: store.WebhookOutgoing, Name: "Bridge", URL: "https://x", Secret: "s", TriggerWords: []string{"!deploy", "!status"}, BotUserID: bot.ID, CreatedBy: a.ID})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := s.WebhookByTokenHash(ctx(t), []byte("tok")); err != nil || got.ID != in.ID || got.ChannelID != c.ID {
		t.Fatalf("WebhookByTokenHash: %+v, %v", got, err)
	}
	if hooks, err := s.ListWebhooks(ctx(t), store.WebhookOutgoing); err != nil || len(hooks) != 1 || !slices.Equal(hooks[0].TriggerWords, []string{"!deploy", "!status"}) {
		t.Fatalf("ListWebhooks: %+v, %v", hooks, err)
	}

	// Deliveries are written with the event and become due at once.
	ev, _, err := s.AppendEvent(ctx(t), store.NewEvent{ChannelID: c.ID, AuthorID: a.ID, ClientMsgID: "m1", Kind: 10, Outbox: []int64{out.ID}})
	if err != nil {
		t.Fatal(err)
	}
	due, err := s.DueOutbox(ctx(t), time.Now().Add(time.Second), 10)
	if err != nil || len(due) != 1 || due[0].WebhookID != out.ID || due[0].Seq != ev.Seq {
		t.Fatalf("DueOutbox: %+v, %v", due, err)
	}
	// A failed append writes no delivery.
	if _, _, err := s.AppendEvent(ctx(t), store.NewEvent{ChannelID: c.ID + 100, AuthorID: a.ID, Kind: 10, Outbox: []int64{out.ID}}); err == nil {
		t.Fatal("append to a missing channel succeeded")
	}
	if n, _ := s.PendingOutbox(ctx(t)); n != 1 {
		t.Fatalf("pending %d, want 1", n)
	}

	later := time.Now().Add(time.Hour)
	if err := s.RetryOutbox(ctx(t), due[0].ID, later, "HTTP 500"); err != nil {
		t.Fatal(err)
	}
	if due, _ := s.DueOutbox(ctx(t), time.Now().Add(time.Second), 10); len(due) != 0 {
		t.Fatalf("rescheduled delivery is still due: %+v", due)
	}
	due, _ = s.DueOutbox(ctx(t), later, 10)
	if len(due) != 1 || due[0].Attempts != 1 {
		t.Fatalf("after retry: %+v", due)
	}
	if err := s.CompleteOutbox(ctx(t), due[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := s.CompleteOutbox(ctx(t), due[0].ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("completing twice: got %v, want ErrNotFound", err)
	}
	if n, _ := s.PendingOutbox(ctx(t)); n != 0 {
		t.Fatalf("pending %d after completion", n)
	}

	s.AppendEvent(ctx(t), store.NewEvent{ChannelID: c.ID, AuthorID: a.ID, Kind: 10, Outbox: []int64{out.ID}})
	if err := s.DeleteWebhook(ctx(t), out.ID); err != nil {
		t.Fatal(err)
	}
	if n, _ := s.PendingOutbox(ctx(t)); n != 0 {
		t.Fatalf("deleting a webhook left %d pending deliveries", n)
	}
}

func testPasskeys(t *testing.T, s store.Store) {
	a, b := mustUser(t, s, "alice"), mustUser(t, s, "bob")
	now := time.Now().Truncate(time.Millisecond)
	if err := s.AddPasskey(ctx(t), store.Passkey{ID: []byte("cred-1"), UserID: a.ID, Name: "Laptop", Data: []byte("{}"), CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := s.AddPasskey(ctx(t), store.Passkey{ID: []byte("cred-1"), UserID: b.ID, Data: []byte("{}"), CreatedAt: now}); !errors.Is(err, store.ErrExists) {
		t.Fatalf("duplicate credential id: got %v, want ErrExists", err)
	}
	if err := s.UsePasskey(ctx(t), []byte("cred-1"), []byte(`{"n":1}`), now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	keys, err := s.PasskeysForUser(ctx(t), a.ID)
	if err != nil || len(keys) != 1 || string(keys[0].Data) != `{"n":1}` || !keys[0].LastUsedAt.Equal(now.Add(time.Minute)) || keys[0].Name != "Laptop" {
		t.Fatalf("PasskeysForUser: %+v, %v", keys, err)
	}
	if err := s.DeletePasskey(ctx(t), b.ID, []byte("cred-1")); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("deleting another user's passkey: got %v, want ErrNotFound", err)
	}
	if err := s.DeletePasskey(ctx(t), a.ID, []byte("cred-1")); err != nil {
		t.Fatal(err)
	}
}

func testFiles(t *testing.T, s store.Store) {
	a, b := mustUser(t, s, "alice"), mustUser(t, s, "bob")
	c := mustChannel(t, s, "general", a.ID, b.ID)
	now := time.Now().Truncate(time.Millisecond)
	for _, id := range []string{"f1", "f2", "old"} {
		created := now
		if id == "old" {
			created = now.Add(-48 * time.Hour)
		}
		if err := s.CreateFile(ctx(t), store.File{ID: id, UploaderID: a.ID, Name: id + ".png", MimeType: "image/png", Size: 10, Width: 4, Height: 3, HasPreview: true, CreatedAt: created}); err != nil {
			t.Fatal(err)
		}
	}
	// Someone else cannot attach alice's upload; the failed append stores nothing.
	if _, _, err := s.AppendEvent(ctx(t), store.NewEvent{ChannelID: c.ID, AuthorID: b.ID, Kind: 10, Change: &store.ChannelChange{AttachFiles: []string{"f1"}}}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("attaching another user's file: got %v, want ErrNotFound", err)
	}
	ev, _, err := s.AppendEvent(ctx(t), store.NewEvent{ChannelID: c.ID, AuthorID: a.ID, Kind: 10, Change: &store.ChannelChange{AttachFiles: []string{"f1"}}})
	if err != nil {
		t.Fatal(err)
	}
	f, err := s.FileByID(ctx(t), "f1")
	if err != nil || f.ChannelID != c.ID || f.Seq != ev.Seq || !f.HasPreview || f.Width != 4 {
		t.Fatalf("attached file: %+v, %v", f, err)
	}
	// A file attaches once.
	if _, _, err := s.AppendEvent(ctx(t), store.NewEvent{ChannelID: c.ID, AuthorID: a.ID, Kind: 10, Change: &store.ChannelChange{AttachFiles: []string{"f1"}}}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("attaching twice: got %v, want ErrNotFound", err)
	}
	// Sweeping finds the stale unattached upload, then the files of a deleted message.
	sweep := func() []string {
		files, err := s.FilesToSweep(ctx(t), now.Add(-24*time.Hour), 10)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, f := range files {
			ids = append(ids, f.ID)
		}
		slices.Sort(ids)
		return ids
	}
	if got := sweep(); !slices.Equal(got, []string{"old"}) {
		t.Fatalf("sweep before delete: %v", got)
	}
	if _, _, err := s.AppendEvent(ctx(t), store.NewEvent{ChannelID: c.ID, AuthorID: a.ID, Kind: 12, TargetSeq: ev.Seq, Change: &store.ChannelChange{DeleteFilesOf: ev.Seq}}); err != nil {
		t.Fatal(err)
	}
	if got := sweep(); !slices.Equal(got, []string{"f1", "old"}) {
		t.Fatalf("sweep after delete: %v", got)
	}
	if err := s.DeleteFileRecord(ctx(t), "old"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.FileByID(ctx(t), "old"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("deleted record: %v", err)
	}
}

func testSearch(t *testing.T, s store.Store) {
	a, b, c := mustUser(t, s, "alice"), mustUser(t, s, "bob"), mustUser(t, s, "carol")
	shared := mustChannel(t, s, "shared", a.ID, b.ID)
	private := mustChannel(t, s, "private", a.ID)
	post := func(ch, author int64, text string) store.Event {
		ev, _, err := s.AppendEvent(ctx(t), store.NewEvent{ChannelID: ch, AuthorID: author, Kind: 10, Change: &store.ChannelChange{Index: &store.SearchEntry{Text: text}}})
		if err != nil {
			t.Fatal(err)
		}
		return ev
	}
	first := post(shared.ID, a.ID, "Deploying the café release tonight")
	post(shared.ID, b.ID, "the release notes are ready")
	post(private.ID, a.ID, "secret release plan")
	search := func(user int64, q store.SearchQuery) []int64 {
		hits, err := s.Search(ctx(t), user, q, 10)
		if err != nil {
			t.Fatalf("Search %+v: %v", q, err)
		}
		var seqs []int64
		for _, h := range hits {
			seqs = append(seqs, h.ChannelID*100+h.Seq)
		}
		return seqs
	}
	if got := search(a.ID, store.SearchQuery{Terms: `"release"`}); len(got) != 3 {
		t.Fatalf("alice sees %v, want 3 hits", got)
	}
	if got := search(b.ID, store.SearchQuery{Terms: `"release"`}); len(got) != 2 {
		t.Fatalf("bob sees %v, want 2 (not alice's private channel)", got)
	}
	if got := search(c.ID, store.SearchQuery{Terms: `"release"`}); len(got) != 0 {
		t.Fatalf("carol, in no channel, sees %v", got)
	}
	if got := search(a.ID, store.SearchQuery{Terms: `"cafe"`}); len(got) != 1 {
		t.Fatalf("accent-insensitive search: %v", got)
	}
	if got := search(a.ID, store.SearchQuery{Terms: `"release"`, AuthorID: b.ID}); len(got) != 1 {
		t.Fatalf("from bob: %v", got)
	}
	hits, _ := s.Search(ctx(t), a.ID, store.SearchQuery{Terms: `"tonight"`}, 10)
	if len(hits) != 1 || !strings.Contains(hits[0].Snippet, "\x01tonight\x02") {
		t.Fatalf("snippet: %+v", hits)
	}
	// An edit replaces the text; a delete removes it.
	if _, _, err := s.AppendEvent(ctx(t), store.NewEvent{ChannelID: shared.ID, AuthorID: a.ID, Kind: 11, TargetSeq: first.Seq, Change: &store.ChannelChange{Index: &store.SearchEntry{Seq: first.Seq, Text: "postponed until Monday"}}}); err != nil {
		t.Fatal(err)
	}
	if got := search(b.ID, store.SearchQuery{Terms: `"tonight"`}); len(got) != 0 {
		t.Fatalf("edited-away text still found: %v", got)
	}
	if got := search(b.ID, store.SearchQuery{Terms: `"postponed"`, AuthorID: a.ID}); len(got) != 1 {
		t.Fatalf("edited text keeps its author: %v", got)
	}
	if _, _, err := s.AppendEvent(ctx(t), store.NewEvent{ChannelID: shared.ID, AuthorID: a.ID, Kind: 12, TargetSeq: first.Seq, Change: &store.ChannelChange{Unindex: first.Seq}}); err != nil {
		t.Fatal(err)
	}
	if got := search(b.ID, store.SearchQuery{Terms: `"postponed"`}); len(got) != 0 {
		t.Fatalf("deleted text still found: %v", got)
	}
	if v, _ := s.Meta(ctx(t), "x"); v != "" {
		t.Fatal("unset meta")
	}
	s.SetMeta(ctx(t), "x", "1")
	if v, _ := s.Meta(ctx(t), "x"); v != "1" {
		t.Fatal("meta not stored")
	}
}

func testPinsAndThreads(t *testing.T, s store.Store) {
	a, b := mustUser(t, s, "alice"), mustUser(t, s, "bob")
	c := mustChannel(t, s, "general", a.ID, b.ID)
	root := mustAppend(t, s, c.ID, a.ID, "root")
	change := func(author int64, ch *store.ChannelChange) error {
		_, _, err := s.AppendEvent(ctx(t), store.NewEvent{ChannelID: c.ID, AuthorID: author, Kind: 1, Change: ch})
		return err
	}
	if err := change(b.ID, &store.ChannelChange{Pin: root.Seq}); err != nil {
		t.Fatal(err)
	}
	if err := change(a.ID, &store.ChannelChange{Pin: root.Seq}); !errors.Is(err, store.ErrExists) {
		t.Fatalf("pinning twice: got %v, want ErrExists", err)
	}
	if pins, err := s.Pins(ctx(t), c.ID); err != nil || len(pins) != 1 || pins[0].PinnedBy != b.ID {
		t.Fatalf("Pins: %+v, %v", pins, err)
	}
	if err := change(a.ID, &store.ChannelChange{ClearPin: root.Seq}); err != nil {
		t.Fatal(err)
	}
	if err := change(a.ID, &store.ChannelChange{Unpin: root.Seq}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unpinning an unpinned message: got %v, want ErrNotFound", err)
	}

	// Bob replies: both follow; bob has read up to his own reply.
	reply, _, err := s.AppendEvent(ctx(t), store.NewEvent{ChannelID: c.ID, AuthorID: b.ID, Kind: 1, ThreadRootSeq: root.Seq,
		Change: &store.ChannelChange{Follow: &store.ThreadFollowChange{RootSeq: root.Seq, Users: []int64{a.ID, b.ID}, Reader: b.ID}}})
	if err != nil {
		t.Fatal(err)
	}
	state := func(user int64) store.ThreadFollow {
		fs, err := s.ThreadFollows(ctx(t), user)
		if err != nil || len(fs) != 1 {
			t.Fatalf("ThreadFollows(%d): %+v, %v", user, fs, err)
		}
		return fs[0]
	}
	if f := state(b.ID); !f.Following || f.ReadSeq != reply.Seq {
		t.Fatalf("bob: %+v", f)
	}
	if f := state(a.ID); !f.Following || f.ReadSeq != 0 {
		t.Fatalf("alice: %+v", f)
	}
	// Unfollowing sticks even when a later reply would auto-follow; reading keeps the choice.
	if err := s.SetThreadFollow(ctx(t), a.ID, c.ID, root.Seq, false); err != nil {
		t.Fatal(err)
	}
	s.AppendEvent(ctx(t), store.NewEvent{ChannelID: c.ID, AuthorID: b.ID, Kind: 1, ThreadRootSeq: root.Seq,
		Change: &store.ChannelChange{Follow: &store.ThreadFollowChange{RootSeq: root.Seq, Users: []int64{a.ID, b.ID}, Reader: b.ID}}})
	if err := s.MarkThreadRead(ctx(t), a.ID, c.ID, root.Seq, reply.Seq); err != nil {
		t.Fatal(err)
	}
	if f := state(a.ID); f.Following || f.ReadSeq != reply.Seq {
		t.Fatalf("alice after unfollow and read: %+v", f)
	}
	s.MarkThreadRead(ctx(t), a.ID, c.ID, root.Seq, 1)
	if f := state(a.ID); f.ReadSeq != reply.Seq {
		t.Fatalf("thread read marker moved backwards: %+v", f)
	}

	// Opening (reading) a thread is not a decision: replying afterwards still follows it.
	root2 := mustAppend(t, s, c.ID, a.ID, "second root")
	if err := s.MarkThreadRead(ctx(t), b.ID, c.ID, root2.Seq, root2.Seq); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AppendEvent(ctx(t), store.NewEvent{ChannelID: c.ID, AuthorID: b.ID, Kind: 1, ThreadRootSeq: root2.Seq,
		Change: &store.ChannelChange{Follow: &store.ThreadFollowChange{RootSeq: root2.Seq, Users: []int64{b.ID, a.ID}, Reader: b.ID}}}); err != nil {
		t.Fatal(err)
	}
	follows, _ := s.ThreadFollows(ctx(t), b.ID)
	if !slices.ContainsFunc(follows, func(f store.ThreadFollow) bool { return f.RootSeq == root2.Seq && f.Following }) {
		t.Fatalf("reading a thread then replying did not follow it: %+v", follows)
	}
}

func testRetention(t *testing.T, s store.Store) {
	a := mustUser(t, s, "alice")
	c := mustChannel(t, s, "general", a.ID)
	if err := s.SetChannelRetention(ctx(t), c.ID, 30); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.ChannelByID(ctx(t), c.ID); got.RetentionDays != 30 {
		t.Fatalf("retention %d", got.RetentionDays)
	}
	s.CreateFile(ctx(t), store.File{ID: "f", UploaderID: a.ID, Name: "f", MimeType: "x", Size: 1, CreatedAt: time.Now()})
	old, _, err := s.AppendEvent(ctx(t), store.NewEvent{ChannelID: c.ID, AuthorID: a.ID, Kind: 10, Payload: []byte("secret"),
		Change: &store.ChannelChange{Index: &store.SearchEntry{Text: "secret plans"}, AttachFiles: []string{"f"}, Pin: 0}})
	if err != nil {
		t.Fatal(err)
	}
	evs, err := s.EventsCreatedBefore(ctx(t), c.ID, time.Now().Add(time.Minute), 0, 10)
	if err != nil || len(evs) != 1 || evs[0].Seq != old.Seq {
		t.Fatalf("EventsCreatedBefore: %v, %v", seqsOf(evs), err)
	}
	if evs, _ := s.EventsCreatedBefore(ctx(t), c.ID, time.Now().Add(-time.Hour), 0, 10); len(evs) != 0 {
		t.Fatalf("nothing is older than an hour: %v", seqsOf(evs))
	}
	if err := s.ExpireMessage(ctx(t), c.ID, old.Seq, []byte("gone")); err != nil {
		t.Fatal(err)
	}
	if ev, _ := s.EventBySeq(ctx(t), c.ID, old.Seq); string(ev.Payload) != "gone" {
		t.Fatalf("payload %q", ev.Payload)
	}
	if hits, _ := s.Search(ctx(t), a.ID, store.SearchQuery{Terms: `"secret"`}, 10); len(hits) != 0 {
		t.Fatal("expired message still searchable")
	}
	if f, _ := s.FileByID(ctx(t), "f"); !f.Deleted {
		t.Fatal("expired message's file not marked deleted")
	}
}

func seqsOf(evs []store.Event) []int64 {
	out := make([]int64, len(evs))
	for i, ev := range evs {
		out[i] = ev.Seq
	}
	return out
}

func testActiveCalls(t *testing.T, s store.Store) {
	a, b := mustUser(t, s, "alice"), mustUser(t, s, "bob")
	c := mustChannel(t, s, "general", a.ID, b.ID)
	d := mustChannel(t, s, "random", a.ID, b.ID)
	change := func(channelID, author int64, ch *store.ChannelChange) (store.Event, error) {
		ev, _, err := s.AppendEvent(ctx(t), store.NewEvent{ChannelID: channelID, AuthorID: author, Kind: 1, Change: ch})
		return ev, err
	}
	started, err := change(c.ID, a.ID, &store.ChannelChange{StartCall: &store.ActiveCall{ID: "call-1", Video: true}})
	if err != nil {
		t.Fatal(err)
	}
	// One active call per channel, and the failed append leaves no event behind.
	if _, err := change(c.ID, b.ID, &store.ChannelChange{StartCall: &store.ActiveCall{ID: "call-2"}}); !errors.Is(err, store.ErrExists) {
		t.Fatalf("second call in a channel: got %v, want ErrExists", err)
	}
	if _, err := change(d.ID, b.ID, &store.ChannelChange{StartCall: &store.ActiveCall{ID: "call-3"}}); err != nil {
		t.Fatal(err)
	}
	calls, err := s.ActiveCalls(ctx(t))
	if err != nil || len(calls) != 2 {
		t.Fatalf("ActiveCalls: %+v, %v", calls, err)
	}
	first := calls[0]
	if first.ID != "call-1" || first.ChannelID != c.ID || first.StartedSeq != started.Seq || first.StartedBy != a.ID || !first.Video || first.StartedAt.IsZero() {
		t.Fatalf("first active call: %+v (started seq %d)", first, started.Seq)
	}
	// Ending needs the right channel and an active call.
	if _, err := change(d.ID, a.ID, &store.ChannelChange{EndCall: "call-1"}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("ending from another channel: got %v, want ErrNotFound", err)
	}
	if _, err := change(c.ID, a.ID, &store.ChannelChange{EndCall: "call-1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := change(c.ID, a.ID, &store.ChannelChange{EndCall: "call-1"}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("ending twice: got %v, want ErrNotFound", err)
	}
	if calls, err := s.ActiveCalls(ctx(t)); err != nil || len(calls) != 1 || calls[0].ID != "call-3" {
		t.Fatalf("ActiveCalls after end: %+v, %v", calls, err)
	}
	if ch, err := s.ChannelByID(ctx(t), c.ID); err != nil || ch.LastSeq != started.Seq+1 {
		t.Fatalf("channel last seq %d, want %d (failed appends must not take a seq)", ch.LastSeq, started.Seq+1)
	}
}
