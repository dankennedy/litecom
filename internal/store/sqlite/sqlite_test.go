package sqlite_test

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/dankennedy/litecom/internal/store"
	"github.com/dankennedy/litecom/internal/store/sqlite"
	"github.com/dankennedy/litecom/internal/store/storetest"
)

func open(t testing.TB, path string) *sqlite.Store {
	t.Helper()
	s, err := sqlite.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestConformance(t *testing.T) {
	storetest.Run(t, func(t *testing.T) store.Store {
		return open(t, filepath.Join(t.TempDir(), "litecom.db"))
	})
}

func TestDataSurvivesReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "litecom.db")
	s := open(t, path)
	u, err := s.CreateUser(t.Context(), store.NewUser{Username: "alice", DisplayName: "Alice", Role: store.RoleMember})
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.CreateChannel(t.Context(), store.NewChannel{Kind: store.ChannelPublic, Name: "general", CreatedBy: u.ID, MemberIDs: []int64{u.ID}})
	if err != nil {
		t.Fatal(err)
	}
	first, _, err := s.AppendEvent(t.Context(), store.NewEvent{ChannelID: c.ID, AuthorID: u.ID, ClientMsgID: "m1", Kind: 1, Payload: []byte("hello")})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	// Reopening re-runs migrations, which must be a no-op, and keeps sequencing and idempotency.
	s = open(t, path)
	defer s.Close()
	ev, dup, err := s.AppendEvent(t.Context(), store.NewEvent{ChannelID: c.ID, AuthorID: u.ID, ClientMsgID: "m1", Kind: 1})
	if err != nil || !dup || ev.Pos != first.Pos || string(ev.Payload) != "hello" {
		t.Fatalf("retry after reopen: %+v dup=%v err=%v", ev, dup, err)
	}
	ev, _, err = s.AppendEvent(t.Context(), store.NewEvent{ChannelID: c.ID, AuthorID: u.ID, ClientMsgID: "m2", Kind: 1})
	if err != nil || ev.Seq != 2 {
		t.Fatalf("append after reopen: seq %d, %v; want 2", ev.Seq, err)
	}
}

// BenchmarkAppendEvent measures one durable, sequenced append (a sent message) end to end.
func BenchmarkAppendEvent(b *testing.B) {
	s := open(b, filepath.Join(b.TempDir(), "litecom.db"))
	defer s.Close()
	u, _ := s.CreateUser(b.Context(), store.NewUser{Username: "alice", DisplayName: "Alice", Role: store.RoleMember})
	c, _ := s.CreateChannel(b.Context(), store.NewChannel{Kind: store.ChannelPublic, Name: "general", CreatedBy: u.ID, MemberIDs: []int64{u.ID}})
	payload := make([]byte, 200)
	b.ResetTimer()
	for i := 0; b.Loop(); i++ {
		if _, _, err := s.AppendEvent(b.Context(), store.NewEvent{ChannelID: c.ID, AuthorID: u.ID, ClientMsgID: fmt.Sprint(i), Kind: 1, Payload: payload}); err != nil {
			b.Fatal(err)
		}
	}
}
