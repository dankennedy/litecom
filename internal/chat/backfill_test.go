package chat_test

import (
	"path/filepath"
	"testing"

	"google.golang.org/protobuf/proto"

	litecomv1 "github.com/dankennedy/litecom/gen/litecom/v1"
	"github.com/dankennedy/litecom/internal/auth"
	"github.com/dankennedy/litecom/internal/chat"
	"github.com/dankennedy/litecom/internal/store"
	"github.com/dankennedy/litecom/internal/store/sqlite"
)

// Messages stored before search existed are indexed once, when the service starts.
func TestSearchBackfill(t *testing.T) {
	st, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "litecom.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	u, _ := st.CreateUser(t.Context(), store.NewUser{Username: "old", DisplayName: "Old", Role: store.RoleMember})
	ch, _ := st.CreateChannel(t.Context(), store.NewChannel{Kind: store.ChannelPublic, Name: "history", CreatedBy: u.ID, MemberIDs: []int64{u.ID}})
	appendRaw := func(kind store.EventKind, target int64, body *litecomv1.Event) store.Event {
		payload, _ := proto.Marshal(body)
		ev, _, err := st.AppendEvent(t.Context(), store.NewEvent{ChannelID: ch.ID, AuthorID: u.ID, Kind: kind, TargetSeq: target, Payload: payload})
		if err != nil {
			t.Fatal(err)
		}
		return ev
	}
	post := func(text string) store.Event {
		return appendRaw(10, 0, &litecomv1.Event{Body: &litecomv1.Event_MessagePosted{MessagePosted: &litecomv1.MessagePosted{Text: text}}})
	}
	edited := post("first draft")
	appendRaw(11, edited.Seq, &litecomv1.Event{Body: &litecomv1.Event_MessageEdited{MessageEdited: &litecomv1.MessageEdited{TargetSeq: edited.Seq, Text: "final wording"}}})
	gone := post("regrettable remark")
	appendRaw(12, gone.Seq, &litecomv1.Event{Body: &litecomv1.Event_MessageDeleted{MessageDeleted: &litecomv1.MessageDeleted{TargetSeq: gone.Seq}}})
	post("unchanged message")

	svc, err := chat.New(t.Context(), st, auth.New(st, auth.Config{}), chat.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	count := func(terms string) int {
		hits, err := st.Search(t.Context(), u.ID, store.SearchQuery{Terms: terms}, 10)
		if err != nil {
			t.Fatal(err)
		}
		return len(hits)
	}
	if count(`"final"`) != 1 || count(`"draft"`) != 0 || count(`"regrettable"`) != 0 || count(`"unchanged"`) != 1 {
		t.Fatal("backfill did not apply posts, edits and deletes")
	}
	if done, _ := st.Meta(t.Context(), "search_backfilled"); done != "1" {
		t.Fatal("backfill not recorded")
	}
}
