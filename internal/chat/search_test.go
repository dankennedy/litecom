package chat_test

import (
	"strings"
	"testing"

	litecomv1 "github.com/dankennedy/litecom/gen/litecom/v1"
	"github.com/dankennedy/litecom/internal/chat"
)

func (c *client) search(q string) *litecomv1.ServerFrame {
	c.t.Helper()
	return c.reply(c.send(&litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_Search{Search: &litecomv1.Search{Query: q}}}))
}

func TestSearch(t *testing.T) {
	e := newEnv(t, chat.Config{}, "bob")
	root, bob := e.connect("root", 0, false), e.connect("bob", 0, false)
	ops := root.createChannel("ops", litecomv1.ChannelKind_CHANNEL_KIND_PUBLIC)
	secret := root.createChannel("secret", litecomv1.ChannelKind_CHANNEL_KIND_PRIVATE)
	bob.join(ops)
	first := root.post(ops, "a", "Deploying the café release tonight")
	bob.post(ops, "b", "release notes are ready")
	root.post(secret, "c", "secret release plan")
	root.ack(sendFrame(ops, "d", first.GetSeq(), &litecomv1.MessagePosted{Text: "rollback steps attached"}))

	hits := func(c *client, q string) []*litecomv1.SearchHit {
		f := c.search(q)
		if f.GetError() != nil {
			t.Fatalf("search %q: %v", q, f.GetError())
		}
		return f.GetSearchResults().GetHits()
	}
	if got := hits(root, "release"); len(got) != 3 || got[0].GetChannelId() != secret {
		t.Fatalf("root release: %v", got)
	}
	if got := hits(bob, "release"); len(got) != 2 {
		t.Fatalf("bob cannot see the private channel: %v", got)
	}
	if got := hits(root, "deplo cafe"); len(got) != 1 || !strings.Contains(got[0].GetSnippet(), "\x01Deploying\x02") {
		t.Fatalf("prefix and accent-insensitive: %v", got)
	}
	if got := hits(root, `"notes are"`); len(got) != 1 || got[0].GetAuthorId() != e.ids["bob"] {
		t.Fatalf("phrase: %v", got)
	}
	if got := hits(root, "release from:@bob"); len(got) != 1 {
		t.Fatalf("from: %v", got)
	}
	if got := hits(root, "release in:#secret"); len(got) != 1 || got[0].GetChannelId() != secret {
		t.Fatalf("in: %v", got)
	}
	if got := hits(root, "rollback"); len(got) != 1 || got[0].GetThreadRootSeq() != first.GetSeq() {
		t.Fatalf("thread reply hit: %v", got)
	}
	// FTS5 syntax in a query is treated as text, never as operators.
	if f := root.search(`release OR NOT* text:(x) ^ "`); f.GetError() != nil {
		t.Fatalf("operator-like query failed: %v", f.GetError())
	}
	bob.expectError(bob.send(&litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_Search{Search: &litecomv1.Search{Query: "release in:#secret"}}}), litecomv1.ErrorCode_ERROR_CODE_INVALID)
	bob.expectError(bob.send(&litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_Search{Search: &litecomv1.Search{Query: "from:@bob"}}}), litecomv1.ErrorCode_ERROR_CODE_INVALID)
}
