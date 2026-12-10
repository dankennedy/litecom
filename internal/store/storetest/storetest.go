// Package storetest is the conformance suite every store.Store implementation must pass.
package storetest

import (
	"context"
	"errors"
	"fmt"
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
	u, err := s.CreateUser(ctx(t), store.NewUser{Username: "alice", DisplayName: "Alice", PasswordHash: []byte{1, 2}, Role: store.RoleAdmin})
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
	if got, err := s.UserByID(ctx(t), u.ID); err != nil || got.Username != "alice" {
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

func seqsOf(evs []store.Event) []int64 {
	out := make([]int64, len(evs))
	for i, ev := range evs {
		out[i] = ev.Seq
	}
	return out
}
