package client_test

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dankennedy/litecom/clients/go/client"
	litecomv1 "github.com/dankennedy/litecom/gen/litecom/v1"
	"github.com/dankennedy/litecom/internal/auth"
	"github.com/dankennedy/litecom/internal/chat"
	"github.com/dankennedy/litecom/internal/server"
	"github.com/dankennedy/litecom/internal/store/sqlite"
)

func startServer(t *testing.T, cfg chat.Config) (url, token string) {
	t.Helper()
	st, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "litecom.db"))
	if err != nil {
		t.Fatal(err)
	}
	a := auth.New(st, auth.Config{})
	setup, _ := a.PrepareSetup(t.Context())
	res, err := a.Setup(t.Context(), &litecomv1.SetupRequest{SetupToken: setup, Username: "root", Password: "long enough"})
	if err != nil {
		t.Fatal(err)
	}
	cs, err := chat.New(t.Context(), st, a, cfg)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(server.New(server.Deps{Store: st, Auth: a, Chat: cs}).Handler())
	t.Cleanup(func() { cs.Close(); srv.Close(); st.Close() })
	return "ws" + strings.TrimPrefix(srv.URL, "http") + "/v1/ws", res.Token
}

func run(t *testing.T, c *client.Client) {
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { c.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
}

// A client too far behind gets a truncated Welcome and must still end up with full history.
func TestTruncatedResumeRefills(t *testing.T) {
	url, token := startServer(t, chat.Config{ReplayLimit: 3})
	writer := client.New(client.Config{URL: url, Token: token})
	run(t, writer)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	r, err := writer.Request(ctx, &litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_CreateChannel{CreateChannel: &litecomv1.CreateChannel{
		Kind: litecomv1.ChannelKind_CHANNEL_KIND_PUBLIC, Name: "general",
	}}})
	if err != nil {
		t.Fatal(err)
	}
	ch := r.GetMembership().GetChannel().GetId()
	for i := range 10 {
		writer.Post(ch, fmt.Sprint("message ", i))
	}
	if err := writer.WaitFor(ctx, func(v client.View) bool { return v.Pending() == 0 }); err != nil {
		t.Fatal(err)
	}

	reader := client.New(client.Config{URL: url, Token: token, JSON: true})
	run(t, reader)
	if err := reader.WaitFor(ctx, func(v client.View) bool { return len(v.Log(ch)) == 11 }); err != nil {
		reader.Inspect(func(v client.View) { t.Fatalf("reader has %d events: %s", len(v.Log(ch)), v.ChannelDebug(ch)) })
	}
}

func TestBadSessionStopsRun(t *testing.T) {
	url, _ := startServer(t, chat.Config{})
	c := client.New(client.Config{URL: url, Token: "wrong"})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	err := c.Run(ctx)
	var se *client.ServerError
	if !errors.As(err, &se) || se.Code != litecomv1.ErrorCode_ERROR_CODE_UNAUTHENTICATED {
		t.Fatalf("Run returned %v, want an unauthenticated error", err)
	}
}
