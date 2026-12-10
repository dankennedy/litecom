package chat

import (
	"context"
	"regexp"
	"strings"

	litecomv1 "github.com/dankennedy/litecom/gen/litecom/v1"
	"github.com/dankennedy/litecom/internal/apierr"
	"github.com/dankennedy/litecom/internal/store"
)

const (
	defaultSearchLimit = 20
	maxSearchLimit     = 50
	searchBackfillKey  = "search_backfilled"
)

var searchToken = regexp.MustCompile(`"[^"]*"|\S+`)

// searchText is what a message is found by: its text and the names of its files.
func searchText(mp *litecomv1.MessagePosted) string {
	parts := []string{mp.GetText()}
	for _, f := range mp.GetFiles() {
		parts = append(parts, f.GetName())
	}
	return strings.TrimSpace(strings.Join(parts, " "))
}

// ftsQuote makes a term safe for FTS5: always a quoted string, so user input cannot use FTS5's
// own operators or column filters.
func ftsQuote(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

func (s *Service) search(ctx context.Context, u store.User, req *litecomv1.Search) (*litecomv1.ServerFrame, error) {
	q := store.SearchQuery{}
	var terms []string
	for _, tok := range searchToken.FindAllString(req.GetQuery(), 20) {
		lower := strings.ToLower(tok)
		switch {
		case strings.HasPrefix(lower, "in:#") || strings.HasPrefix(lower, "in:"):
			name := strings.TrimPrefix(strings.TrimPrefix(lower, "in:"), "#")
			chans, _, err := s.store.ChannelsForUser(ctx, u.ID)
			if err != nil {
				return nil, err
			}
			for _, c := range chans {
				if strings.EqualFold(c.Name, name) {
					q.ChannelID = c.ID
				}
			}
			if q.ChannelID == 0 {
				return nil, apierr.Invalid("you are not in a channel called #%s", name)
			}
		case strings.HasPrefix(lower, "from:"):
			who, err := s.store.UserByUsername(ctx, strings.TrimPrefix(strings.TrimPrefix(lower, "from:"), "@"))
			if err != nil {
				return nil, apierr.Invalid("no user %s", strings.TrimPrefix(tok, "from:"))
			}
			q.AuthorID = who.ID
		case strings.HasPrefix(tok, `"`):
			if phrase := strings.Trim(tok, `"`); strings.TrimSpace(phrase) != "" {
				terms = append(terms, ftsQuote(phrase))
			}
		default:
			// Words match as prefixes, so "deplo" finds "deploying".
			terms = append(terms, ftsQuote(tok)+"*")
		}
	}
	if len(terms) == 0 {
		return nil, apierr.Invalid("search for at least one word")
	}
	q.Terms = strings.Join(terms, " ")
	limit := int(req.GetLimit())
	if limit <= 0 {
		limit = defaultSearchLimit
	}
	hits, err := s.store.Search(ctx, u.ID, q, min(limit, maxSearchLimit))
	if err != nil {
		return nil, err
	}
	out := &litecomv1.SearchResults{}
	for _, h := range hits {
		out.Hits = append(out.Hits, &litecomv1.SearchHit{
			ChannelId: h.ChannelID, Seq: h.Seq, ThreadRootSeq: h.ThreadRootSeq, AuthorId: h.AuthorID,
			CreatedUnixMs: h.CreatedAt.UnixMilli(), Snippet: h.Snippet,
		})
	}
	return &litecomv1.ServerFrame{Kind: &litecomv1.ServerFrame_SearchResults{SearchResults: out}}, nil
}

// backfillSearch indexes messages stored before search existed. It runs once, before the
// service accepts work, so it cannot race with new posts and edits.
func (s *Service) backfillSearch(ctx context.Context) error {
	if done, err := s.store.Meta(ctx, searchBackfillKey); err != nil || done == "1" {
		return err
	}
	ids, err := s.store.ChannelIDs(ctx)
	if err != nil {
		return err
	}
	for _, ch := range ids {
		authors := map[int64]int64{}
		for after := int64(0); ; {
			evs, err := s.store.Events(ctx, ch, after, 500)
			if err != nil {
				return err
			}
			for _, ev := range evs {
				after = ev.Seq
				pe, err := decodeEvent(ev)
				if err != nil {
					return err
				}
				switch b := pe.GetBody().(type) {
				case *litecomv1.Event_MessagePosted:
					authors[ev.Seq] = ev.AuthorID
					err = s.store.IndexMessage(ctx, ch, ev.Seq, ev.AuthorID, searchText(b.MessagePosted))
				case *litecomv1.Event_MessageEdited:
					err = s.store.IndexMessage(ctx, ch, ev.TargetSeq, authors[ev.TargetSeq], b.MessageEdited.GetText())
				case *litecomv1.Event_MessageDeleted:
					err = s.store.UnindexMessage(ctx, ch, ev.TargetSeq)
				}
				if err != nil {
					return err
				}
			}
			if len(evs) < 500 {
				break
			}
		}
	}
	return s.store.SetMeta(ctx, searchBackfillKey, "1")
}
