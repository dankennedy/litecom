package chat

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	litecomv1 "github.com/dankennedy/litecom/gen/litecom/v1"
	"github.com/dankennedy/litecom/internal/store"
)

const maxMentions = 50

// A mention is "@name" not preceded by a word character (so email addresses do not match) or a
// backslash (an escaped "\@", which clients render as plain text).
var mentionPattern = regexp.MustCompile(`(?:^|[^\w@.\\])@([a-zA-Z0-9][a-zA-Z0-9._-]{1,31})`)

// mentions finds who text mentions among the channel's members. It returns the protocol form
// and the rows for unread counts: mentioned users other than the author, 0 for @channel, and the
// online members for @here.
func (s *Service) mentions(ctx context.Context, channelID, authorID int64, text string) (*litecomv1.Mentions, []int64, error) {
	out := &litecomv1.Mentions{}
	var rows []int64
	seen := map[string]bool{}
	for _, m := range mentionPattern.FindAllStringSubmatch(text, -1) {
		name := strings.TrimRight(strings.ToLower(m[1]), "._-")
		if seen[name] || len(seen) >= maxMentions {
			continue
		}
		seen[name] = true
		switch name {
		case "channel", "everyone":
			out.Channel = true
			continue
		case "here":
			out.Here = true
			continue
		}
		u, err := s.store.UserByUsername(ctx, name)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		if !s.hub.isMember(channelID, u.ID) || slices.Contains(out.UserIds, u.ID) {
			continue
		}
		out.UserIds = append(out.UserIds, u.ID)
		if u.ID != authorID {
			rows = append(rows, u.ID)
		}
	}
	if out.Channel {
		rows = append(rows, 0)
	} else if out.Here {
		for _, uid := range s.hub.memberIDs(channelID) {
			if uid != authorID && s.hub.presenceOf(uid) == litecomv1.Presence_PRESENCE_ONLINE && !slices.Contains(rows, uid) {
				rows = append(rows, uid)
			}
		}
	}
	slices.Sort(out.UserIds)
	return out, rows, nil
}

var shortcodePattern = regexp.MustCompile(`^:[a-z0-9_+-]{1,32}:$`)

// validEmoji accepts a :shortcode: or a short emoji sequence: no letters, spaces or control
// characters (digits are allowed for keycaps such as 1️⃣).
func validEmoji(e string) bool {
	if shortcodePattern.MatchString(e) {
		return true
	}
	if e == "" || len(e) > 32 || !utf8.ValidString(e) {
		return false
	}
	for _, r := range e {
		if unicode.IsSpace(r) || unicode.IsLetter(r) || unicode.IsControl(r) {
			return false
		}
	}
	return true
}
