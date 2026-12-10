// Package sqlite is the default store.Store, an embedded SQLite database (decision 0004).
package sqlite

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/dankennedy/litecom/internal/store"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Store implements store.Store. Writes go through a single connection, so SQLite never sees
// competing writers and per-channel sequence numbers are assigned without contention; reads use a
// separate read-only pool and run alongside writes under WAL.
type Store struct {
	write *sql.DB
	read  *sql.DB
}

var _ store.Store = (*Store)(nil)

// Open opens or creates the database file at path and applies pending migrations.
func Open(ctx context.Context, path string) (*Store, error) {
	// synchronous(FULL) makes every commit durable against power loss, not only process crashes;
	// acks promise durability, and write volume for a small team is low enough to afford it.
	pragmas := []string{"foreign_keys(1)", "journal_mode(WAL)", "synchronous(FULL)", "busy_timeout(10000)"}
	dsn := func(extra ...string) string {
		q := url.Values{}
		for _, p := range append(pragmas, extra...) {
			q.Add("_pragma", p)
		}
		q.Set("_txlock", "immediate")
		return "file:" + filepath.ToSlash(path) + "?" + q.Encode()
	}

	write, err := sql.Open("sqlite", dsn())
	if err != nil {
		return nil, err
	}
	write.SetMaxOpenConns(1)
	write.SetConnMaxIdleTime(0)
	if err := migrate(ctx, write); err != nil {
		_ = write.Close()
		return nil, fmt.Errorf("sqlite: migrate: %w", err)
	}

	read, err := sql.Open("sqlite", dsn("query_only(1)"))
	if err != nil {
		_ = write.Close()
		return nil, err
	}
	read.SetMaxOpenConns(max(4, runtime.GOMAXPROCS(0)))
	return &Store{write: write, read: read}, nil
}

func migrate(ctx context.Context, db *sql.DB) error {
	if _, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (version TEXT PRIMARY KEY) STRICT`); err != nil {
		return err
	}
	names, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		return err
	}
	sort.Strings(names)
	for _, name := range names {
		version := strings.TrimSuffix(filepath.Base(name), ".sql")
		var applied int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM schema_migrations WHERE version = ?`, version).Scan(&applied); err != nil {
			return err
		}
		if applied > 0 {
			continue
		}
		body, err := migrations.ReadFile(name)
		if err != nil {
			return err
		}
		err = inTx(ctx, db, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, string(body)); err != nil {
				return fmt.Errorf("%s: %w", version, err)
			}
			_, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations (version) VALUES (?)`, version)
			return err
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func inTx(ctx context.Context, db *sql.DB, fn func(*sql.Tx) error) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

// mapErr translates SQLite constraint failures into the store's sentinel errors.
func mapErr(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return store.ErrNotFound
	}
	var se *sqlite.Error
	if errors.As(err, &se) {
		switch se.Code() {
		case sqlite3.SQLITE_CONSTRAINT_UNIQUE, sqlite3.SQLITE_CONSTRAINT_PRIMARYKEY:
			return fmt.Errorf("%w: %v", store.ErrExists, err)
		case sqlite3.SQLITE_CONSTRAINT_FOREIGNKEY:
			return fmt.Errorf("%w: %v", store.ErrNotFound, err)
		}
	}
	return err
}

func ms(t time.Time) int64     { return t.UnixMilli() }
func fromMS(v int64) time.Time { return time.UnixMilli(v) }

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func (s *Store) Ping(ctx context.Context) error {
	if err := s.write.PingContext(ctx); err != nil {
		return err
	}
	return s.read.PingContext(ctx)
}

func (s *Store) Close() error {
	return errors.Join(s.read.Close(), s.write.Close())
}

// Users

const userCols = `id, username, display_name, email, password_hash, role, avatar_version, avatar_key, status_emoji, status_text, status_expires_unix_ms, created_unix_ms`

func scanUser(row interface{ Scan(...any) error }) (store.User, error) {
	var u store.User
	var created, expires int64
	err := row.Scan(&u.ID, &u.Username, &u.DisplayName, &u.Email, &u.PasswordHash, &u.Role, &u.AvatarVersion, &u.AvatarKey, &u.Status.Emoji, &u.Status.Text, &expires, &created)
	u.CreatedAt = fromMS(created)
	if expires != 0 {
		u.Status.Expires = fromMS(expires)
	}
	return u, err
}

type queryRower interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func insertUser(ctx context.Context, q queryRower, n store.NewUser) (store.User, error) {
	return scanUser(q.QueryRowContext(ctx,
		`INSERT INTO users (username, display_name, email, password_hash, role, created_unix_ms) VALUES (?, ?, ?, ?, ?, ?) RETURNING `+userCols,
		n.Username, n.DisplayName, n.Email, n.PasswordHash, n.Role, ms(time.Now())))
}

func (s *Store) CreateUser(ctx context.Context, n store.NewUser) (store.User, error) {
	u, err := insertUser(ctx, s.write, n)
	return u, mapErr(err)
}

func (s *Store) CreateFirstUser(ctx context.Context, n store.NewUser) (store.User, error) {
	var u store.User
	err := inTx(ctx, s.write, func(tx *sql.Tx) error {
		var count int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM users`).Scan(&count); err != nil {
			return err
		}
		if count > 0 {
			return store.ErrExists
		}
		var err error
		u, err = insertUser(ctx, tx, n)
		return err
	})
	return u, mapErr(err)
}

func (s *Store) UpdateDisplayName(ctx context.Context, userID int64, name string) (store.User, error) {
	u, err := scanUser(s.write.QueryRowContext(ctx, `UPDATE users SET display_name = ? WHERE id = ? RETURNING `+userCols, name, userID))
	return u, mapErr(err)
}

func (s *Store) SetStatus(ctx context.Context, userID int64, st store.Status) (store.User, error) {
	var expires int64
	if !st.Expires.IsZero() {
		expires = ms(st.Expires)
	}
	u, err := scanUser(s.write.QueryRowContext(ctx,
		`UPDATE users SET status_emoji = ?, status_text = ?, status_expires_unix_ms = ? WHERE id = ? RETURNING `+userCols,
		st.Emoji, st.Text, expires, userID))
	return u, mapErr(err)
}

func (s *Store) ClearExpiredStatuses(ctx context.Context, now time.Time) ([]store.User, error) {
	rows, err := s.write.QueryContext(ctx,
		`UPDATE users SET status_emoji = '', status_text = '', status_expires_unix_ms = 0
		  WHERE status_expires_unix_ms > 0 AND status_expires_unix_ms <= ? RETURNING `+userCols, ms(now))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []store.User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func (s *Store) SetAvatar(ctx context.Context, userID int64, key string) (store.User, error) {
	u, err := scanUser(s.write.QueryRowContext(ctx,
		`UPDATE users SET avatar_key = ?, avatar_version = avatar_version + 1 WHERE id = ? RETURNING `+userCols, key, userID))
	return u, mapErr(err)
}

func (s *Store) CountUsers(ctx context.Context) (int, error) {
	var n int
	err := s.read.QueryRowContext(ctx, `SELECT count(*) FROM users`).Scan(&n)
	return n, err
}

func (s *Store) UserByID(ctx context.Context, id int64) (store.User, error) {
	u, err := scanUser(s.read.QueryRowContext(ctx, `SELECT `+userCols+` FROM users WHERE id = ?`, id))
	return u, mapErr(err)
}

func (s *Store) UserByUsername(ctx context.Context, username string) (store.User, error) {
	u, err := scanUser(s.read.QueryRowContext(ctx, `SELECT `+userCols+` FROM users WHERE username = ?`, username))
	return u, mapErr(err)
}

func (s *Store) ListUsers(ctx context.Context) ([]store.User, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT `+userCols+` FROM users ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []store.User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// Sessions

func (s *Store) CreateSession(ctx context.Context, sess store.Session) error {
	_, err := s.write.ExecContext(ctx,
		`INSERT INTO sessions (token_hash, user_id, created_unix_ms, last_used_unix_ms, expires_unix_ms) VALUES (?, ?, ?, ?, ?)`,
		sess.TokenHash, sess.UserID, ms(sess.CreatedAt), ms(sess.LastUsedAt), ms(sess.ExpiresAt))
	return mapErr(err)
}

func (s *Store) SessionByTokenHash(ctx context.Context, tokenHash []byte) (store.Session, error) {
	sess := store.Session{TokenHash: tokenHash}
	var created, lastUsed, expires int64
	err := s.read.QueryRowContext(ctx,
		`SELECT user_id, created_unix_ms, last_used_unix_ms, expires_unix_ms FROM sessions WHERE token_hash = ?`, tokenHash).
		Scan(&sess.UserID, &created, &lastUsed, &expires)
	sess.CreatedAt, sess.LastUsedAt, sess.ExpiresAt = fromMS(created), fromMS(lastUsed), fromMS(expires)
	return sess, mapErr(err)
}

func (s *Store) DeleteSessionsForUser(ctx context.Context, userID int64) error {
	_, err := s.write.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ?`, userID)
	return err
}

func (s *Store) TouchSession(ctx context.Context, tokenHash []byte, lastUsed, expires time.Time) error {
	res, err := s.write.ExecContext(ctx,
		`UPDATE sessions SET last_used_unix_ms = ?, expires_unix_ms = ? WHERE token_hash = ?`,
		ms(lastUsed), ms(expires), tokenHash)
	return affectedOne(res, err)
}

func affectedOne(res sql.Result, err error) error {
	if err != nil {
		return mapErr(err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return store.ErrNotFound
	}
	return nil
}

// Invites

func (s *Store) CreateInvite(ctx context.Context, inv store.Invite) error {
	_, err := s.write.ExecContext(ctx,
		`INSERT INTO invites (token_hash, email, created_by, created_unix_ms, expires_unix_ms) VALUES (?, ?, ?, ?, ?)`,
		inv.TokenHash, inv.Email, inv.CreatedBy, ms(inv.CreatedAt), ms(inv.ExpiresAt))
	return mapErr(err)
}

func scanInvite(row interface{ Scan(...any) error }, tokenHash []byte) (store.Invite, error) {
	inv := store.Invite{TokenHash: tokenHash}
	var created, expires, used int64
	var usedBy sql.NullInt64
	err := row.Scan(&inv.Email, &inv.CreatedBy, &created, &expires, &used, &usedBy)
	inv.CreatedAt, inv.ExpiresAt, inv.UsedBy = fromMS(created), fromMS(expires), usedBy.Int64
	if used != 0 {
		inv.UsedAt = fromMS(used)
	}
	return inv, err
}

const inviteCols = `email, created_by, created_unix_ms, expires_unix_ms, used_unix_ms, used_by`

func (s *Store) InviteByTokenHash(ctx context.Context, tokenHash []byte) (store.Invite, error) {
	inv, err := scanInvite(s.read.QueryRowContext(ctx, `SELECT `+inviteCols+` FROM invites WHERE token_hash = ?`, tokenHash), tokenHash)
	return inv, mapErr(err)
}

func (s *Store) RegisterWithInvite(ctx context.Context, tokenHash []byte, n store.NewUser, now time.Time) (store.User, error) {
	var u store.User
	err := inTx(ctx, s.write, func(tx *sql.Tx) error {
		inv, err := scanInvite(tx.QueryRowContext(ctx, `SELECT `+inviteCols+` FROM invites WHERE token_hash = ?`, tokenHash), tokenHash)
		if err != nil {
			return err
		}
		if !inv.UsedAt.IsZero() || !now.Before(inv.ExpiresAt) {
			return store.ErrNotFound
		}
		if u, err = insertUser(ctx, tx, n); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE invites SET used_unix_ms = ?, used_by = ? WHERE token_hash = ?`, ms(now), u.ID, tokenHash)
		return err
	})
	return u, mapErr(err)
}

func (s *Store) DeleteSession(ctx context.Context, tokenHash []byte) error {
	_, err := s.write.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash = ?`, tokenHash)
	return err
}

// Channels and membership

const channelCols = `id, kind, coalesce(name, ''), topic, coalesce(direct_key, ''), created_by, created_unix_ms, last_seq, retention_days`

func scanChannel(row interface{ Scan(...any) error }, extra ...any) (store.Channel, error) {
	var c store.Channel
	var created int64
	err := row.Scan(append([]any{&c.ID, &c.Kind, &c.Name, &c.Topic, &c.DirectKey, &c.CreatedBy, &created, &c.LastSeq, &c.RetentionDays}, extra...)...)
	c.CreatedAt = fromMS(created)
	return c, err
}

func (s *Store) CreateChannel(ctx context.Context, n store.NewChannel) (store.Channel, error) {
	var c store.Channel
	err := inTx(ctx, s.write, func(tx *sql.Tx) error {
		now := ms(time.Now())
		var err error
		c, err = scanChannel(tx.QueryRowContext(ctx,
			`INSERT INTO channels (kind, name, topic, direct_key, created_by, created_unix_ms) VALUES (?, ?, ?, ?, ?, ?) RETURNING `+channelCols,
			n.Kind, nullIfEmpty(n.Name), n.Topic, nullIfEmpty(n.DirectKey), n.CreatedBy, now))
		if err != nil {
			return err
		}
		for _, uid := range n.MemberIDs {
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO members (channel_id, user_id, joined_unix_ms) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`,
				c.ID, uid, now); err != nil {
				return err
			}
		}
		return nil
	})
	return c, mapErr(err)
}

func (s *Store) ChannelByID(ctx context.Context, id int64) (store.Channel, error) {
	c, err := scanChannel(s.read.QueryRowContext(ctx, `SELECT `+channelCols+` FROM channels WHERE id = ?`, id))
	return c, mapErr(err)
}

func (s *Store) ChannelByDirectKey(ctx context.Context, key string) (store.Channel, error) {
	c, err := scanChannel(s.read.QueryRowContext(ctx, `SELECT `+channelCols+` FROM channels WHERE direct_key = ?`, key))
	return c, mapErr(err)
}

func (s *Store) PublicChannels(ctx context.Context) ([]store.Channel, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT `+channelCols+` FROM channels WHERE kind = ? ORDER BY name`, store.ChannelPublic)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []store.Channel
	for rows.Next() {
		c, err := scanChannel(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) ChannelsForUser(ctx context.Context, userID int64) ([]store.Channel, []store.Member, error) {
	rows, err := s.read.QueryContext(ctx,
		`SELECT `+channelCols+`, m.joined_unix_ms, m.read_seq, m.notify_level, `+mentionCount+`
		   FROM members m JOIN channels c ON c.id = m.channel_id
		  WHERE m.user_id = ? ORDER BY id`, userID)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var chans []store.Channel
	var members []store.Member
	for rows.Next() {
		m := store.Member{UserID: userID}
		var joined int64
		c, err := scanChannel(rows, &joined, &m.ReadSeq, &m.NotifyLevel, &m.MentionCount)
		if err != nil {
			return nil, nil, err
		}
		m.ChannelID, m.JoinedAt = c.ID, fromMS(joined)
		chans, members = append(chans, c), append(members, m)
	}
	return chans, members, rows.Err()
}

// mentionCount counts mentions of m.user_id after its read marker, by other authors. It expects
// the members row aliased as m.
const mentionCount = `(SELECT count(*) FROM mentions x
	WHERE x.channel_id = m.channel_id AND x.user_id IN (m.user_id, 0) AND x.seq > m.read_seq AND x.author_id <> m.user_id)`

func (s *Store) MemberOf(ctx context.Context, channelID, userID int64) (store.Member, error) {
	m := store.Member{ChannelID: channelID, UserID: userID}
	var joined int64
	err := s.read.QueryRowContext(ctx,
		`SELECT m.joined_unix_ms, m.read_seq, m.notify_level, `+mentionCount+` FROM members m WHERE m.channel_id = ? AND m.user_id = ?`,
		channelID, userID).Scan(&joined, &m.ReadSeq, &m.NotifyLevel, &m.MentionCount)
	m.JoinedAt = fromMS(joined)
	return m, mapErr(err)
}

func (s *Store) SetNotifyLevel(ctx context.Context, channelID, userID int64, level store.NotifyLevel) error {
	res, err := s.write.ExecContext(ctx, `UPDATE members SET notify_level = ? WHERE channel_id = ? AND user_id = ?`, level, channelID, userID)
	return affectedOne(res, err)
}

func (s *Store) AddMember(ctx context.Context, channelID, userID int64) error {
	_, err := s.write.ExecContext(ctx,
		`INSERT INTO members (channel_id, user_id, joined_unix_ms) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`,
		channelID, userID, ms(time.Now()))
	return mapErr(err)
}

func (s *Store) RemoveMember(ctx context.Context, channelID, userID int64) error {
	_, err := s.write.ExecContext(ctx, `DELETE FROM members WHERE channel_id = ? AND user_id = ?`, channelID, userID)
	return err
}

func (s *Store) Members(ctx context.Context, channelID int64) ([]store.Member, error) {
	rows, err := s.read.QueryContext(ctx,
		`SELECT user_id, joined_unix_ms, read_seq, notify_level FROM members WHERE channel_id = ? ORDER BY user_id`, channelID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []store.Member
	for rows.Next() {
		m := store.Member{ChannelID: channelID}
		var joined int64
		if err := rows.Scan(&m.UserID, &joined, &m.ReadSeq, &m.NotifyLevel); err != nil {
			return nil, err
		}
		m.JoinedAt = fromMS(joined)
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) SetReadMarker(ctx context.Context, channelID, userID, seq int64) (int64, error) {
	var effective int64
	err := s.write.QueryRowContext(ctx,
		`UPDATE members SET read_seq = max(read_seq, ?) WHERE channel_id = ? AND user_id = ? RETURNING read_seq`,
		seq, channelID, userID).Scan(&effective)
	return effective, mapErr(err)
}

// Events

const eventCols = `pos, channel_id, seq, author_id, coalesce(client_msg_id, ''), kind, thread_root_seq, target_seq, payload, created_unix_ms`

func scanEvent(row interface{ Scan(...any) error }) (store.Event, error) {
	var e store.Event
	var created int64
	err := row.Scan(&e.Pos, &e.ChannelID, &e.Seq, &e.AuthorID, &e.ClientMsgID, &e.Kind, &e.ThreadRootSeq, &e.TargetSeq, &e.Payload, &created)
	e.CreatedAt = fromMS(created)
	return e, err
}

func (s *Store) AppendEvent(ctx context.Context, n store.NewEvent) (store.Event, bool, error) {
	var ev store.Event
	var duplicate bool
	err := inTx(ctx, s.write, func(tx *sql.Tx) error {
		if n.ClientMsgID != "" {
			existing, err := scanEvent(tx.QueryRowContext(ctx,
				`SELECT `+eventCols+` FROM events WHERE author_id = ? AND client_msg_id = ?`, n.AuthorID, n.ClientMsgID))
			switch {
			case err == nil && existing.ChannelID != n.ChannelID:
				return store.ErrConflict
			case err == nil:
				ev, duplicate = existing, true
				return nil
			case !errors.Is(err, sql.ErrNoRows):
				return err
			}
		}
		var seq int64
		if err := tx.QueryRowContext(ctx,
			`UPDATE channels SET last_seq = last_seq + 1 WHERE id = ? RETURNING last_seq`, n.ChannelID).Scan(&seq); err != nil {
			return err
		}
		if err := applyChange(ctx, tx, n, seq); err != nil {
			return err
		}
		payload := n.Payload
		if payload == nil {
			payload = []byte{}
		}
		var err error
		ev, err = scanEvent(tx.QueryRowContext(ctx,
			`INSERT INTO events (channel_id, seq, author_id, client_msg_id, kind, thread_root_seq, target_seq, payload, created_unix_ms)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING `+eventCols,
			n.ChannelID, seq, n.AuthorID, nullIfEmpty(n.ClientMsgID), n.Kind, n.ThreadRootSeq, n.TargetSeq, payload, ms(time.Now())))
		if err != nil {
			return err
		}
		for _, hook := range n.Outbox {
			now := ms(time.Now())
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO outbox (webhook_id, channel_id, seq, next_attempt_unix_ms, created_unix_ms) VALUES (?, ?, ?, ?, ?)`,
				hook, n.ChannelID, seq, now, now); err != nil {
				return err
			}
		}
		return nil
	})
	return ev, duplicate, mapErr(err)
}

func applyChange(ctx context.Context, tx *sql.Tx, n store.NewEvent, seq int64) error {
	c, channelID := n.Change, n.ChannelID
	if c == nil {
		return nil
	}
	if r := c.AddReaction; r != nil {
		if _, err := tx.ExecContext(ctx, `INSERT INTO reactions (channel_id, target_seq, user_id, emoji) VALUES (?, ?, ?, ?)`,
			channelID, r.TargetSeq, r.UserID, r.Emoji); err != nil {
			return err
		}
	}
	if r := c.RemoveReaction; r != nil {
		res, err := tx.ExecContext(ctx, `DELETE FROM reactions WHERE channel_id = ? AND target_seq = ? AND user_id = ? AND emoji = ?`,
			channelID, r.TargetSeq, r.UserID, r.Emoji)
		if err := affectedOne(res, err); err != nil {
			return err
		}
	}
	for _, id := range c.AttachFiles {
		res, err := tx.ExecContext(ctx,
			`UPDATE files SET channel_id = ?, seq = ? WHERE id = ? AND uploader_id = ? AND channel_id = 0 AND deleted = 0`,
			channelID, seq, id, n.AuthorID)
		if err := affectedOne(res, err); err != nil {
			return err
		}
	}
	if e := c.Index; e != nil {
		target := e.Seq
		if target == 0 {
			target = seq
		}
		author := n.AuthorID
		if e.Seq != 0 {
			// An edit keeps the original author.
			if err := tx.QueryRowContext(ctx, `SELECT author_id FROM events WHERE channel_id = ? AND seq = ?`, channelID, target).Scan(&author); err != nil {
				return err
			}
		}
		if err := indexMessage(ctx, tx, channelID, target, author, e.Text); err != nil {
			return err
		}
	}
	if c.Unindex != 0 {
		if _, err := tx.ExecContext(ctx, `DELETE FROM message_search WHERE channel_id = ? AND seq = ?`, channelID, c.Unindex); err != nil {
			return err
		}
	}
	if c.Pin != 0 {
		if _, err := tx.ExecContext(ctx, `INSERT INTO pins (channel_id, seq, pinned_by, pinned_unix_ms) VALUES (?, ?, ?, ?)`,
			channelID, c.Pin, n.AuthorID, ms(time.Now())); err != nil {
			return err
		}
	}
	if c.Unpin != 0 {
		res, err := tx.ExecContext(ctx, `DELETE FROM pins WHERE channel_id = ? AND seq = ?`, channelID, c.Unpin)
		if err := affectedOne(res, err); err != nil {
			return err
		}
	}
	if c.ClearPin != 0 {
		if _, err := tx.ExecContext(ctx, `DELETE FROM pins WHERE channel_id = ? AND seq = ?`, channelID, c.ClearPin); err != nil {
			return err
		}
	}
	if f := c.Follow; f != nil {
		for _, uid := range f.Users {
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO thread_follows (user_id, channel_id, root_seq, following) VALUES (?, ?, ?, ?)
				 ON CONFLICT (user_id, channel_id, root_seq) DO UPDATE SET following = excluded.following WHERE following = ?`,
				uid, channelID, f.RootSeq, followYes, followUndecided); err != nil {
				return err
			}
		}
		if f.Reader != 0 {
			if err := markThreadRead(ctx, tx, f.Reader, channelID, f.RootSeq, seq); err != nil {
				return err
			}
		}
	}
	if a := c.StartCall; a != nil {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO active_calls (id, channel_id, started_seq, started_by, video, started_unix_ms) VALUES (?, ?, ?, ?, ?, ?)`,
			a.ID, channelID, seq, n.AuthorID, a.Video, ms(time.Now())); err != nil {
			return err
		}
	}
	if c.EndCall != "" {
		res, err := tx.ExecContext(ctx, `DELETE FROM active_calls WHERE id = ? AND channel_id = ?`, c.EndCall, channelID)
		if err := affectedOne(res, err); err != nil {
			return err
		}
	}
	if c.DeleteFilesOf != 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE files SET deleted = 1 WHERE channel_id = ? AND seq = ?`, channelID, c.DeleteFilesOf); err != nil {
			return err
		}
	}
	for _, uid := range c.Mentions {
		if _, err := tx.ExecContext(ctx, `INSERT INTO mentions (user_id, channel_id, seq, author_id) VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING`,
			uid, channelID, seq, n.AuthorID); err != nil {
			return err
		}
	}
	if c.AddMember != 0 {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO members (channel_id, user_id, joined_unix_ms) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`,
			channelID, c.AddMember, ms(time.Now())); err != nil {
			return err
		}
	}
	if c.RemoveMember != 0 {
		if _, err := tx.ExecContext(ctx, `DELETE FROM members WHERE channel_id = ? AND user_id = ?`, channelID, c.RemoveMember); err != nil {
			return err
		}
	}
	if c.Name != "" {
		if _, err := tx.ExecContext(ctx, `UPDATE channels SET name = ? WHERE id = ?`, c.Name, channelID); err != nil {
			return err
		}
	}
	if c.Topic != nil {
		if _, err := tx.ExecContext(ctx, `UPDATE channels SET topic = ? WHERE id = ?`, *c.Topic, channelID); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) EventsInThread(ctx context.Context, channelID, rootSeq int64, limit int) ([]store.Event, error) {
	return s.queryEvents(ctx,
		`SELECT `+eventCols+` FROM events
		  WHERE channel_id = ? AND (seq = ? OR thread_root_seq = ? OR target_seq = ?)
		  ORDER BY seq LIMIT ?`, channelID, rootSeq, rootSeq, rootSeq, limit)
}

func (s *Store) Reactions(ctx context.Context, channelID, targetSeq int64) ([]store.Reaction, error) {
	rows, err := s.read.QueryContext(ctx,
		`SELECT user_id, emoji FROM reactions WHERE channel_id = ? AND target_seq = ? ORDER BY emoji, user_id`, channelID, targetSeq)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []store.Reaction
	for rows.Next() {
		r := store.Reaction{TargetSeq: targetSeq}
		if err := rows.Scan(&r.UserID, &r.Emoji); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) EventsTargeting(ctx context.Context, channelID, seq int64) ([]store.Event, error) {
	return s.queryEvents(ctx,
		`SELECT `+eventCols+` FROM events WHERE channel_id = ? AND target_seq = ? ORDER BY seq`, channelID, seq)
}

func (s *Store) queryEvents(ctx context.Context, query string, args ...any) ([]store.Event, error) {
	rows, err := s.read.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []store.Event
	for rows.Next() {
		e, err := scanEvent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) EventBySeq(ctx context.Context, channelID, seq int64) (store.Event, error) {
	ev, err := scanEvent(s.read.QueryRowContext(ctx, `SELECT `+eventCols+` FROM events WHERE channel_id = ? AND seq = ?`, channelID, seq))
	return ev, mapErr(err)
}

func (s *Store) EventByClientMsgID(ctx context.Context, authorID int64, clientMsgID string) (store.Event, error) {
	ev, err := scanEvent(s.read.QueryRowContext(ctx, `SELECT `+eventCols+` FROM events WHERE author_id = ? AND client_msg_id = ?`, authorID, clientMsgID))
	return ev, mapErr(err)
}

func (s *Store) Events(ctx context.Context, channelID, afterSeq int64, limit int) ([]store.Event, error) {
	return s.queryEvents(ctx,
		`SELECT `+eventCols+` FROM events WHERE channel_id = ? AND seq > ? ORDER BY seq LIMIT ?`, channelID, afterSeq, limit)
}

func (s *Store) EventsBefore(ctx context.Context, channelID, beforeSeq int64, limit int) ([]store.Event, error) {
	return s.queryEvents(ctx,
		`SELECT `+eventCols+` FROM events WHERE channel_id = ? AND seq < ? ORDER BY seq DESC LIMIT ?`, channelID, beforeSeq, limit)
}

func (s *Store) EventsSince(ctx context.Context, userID, afterPos int64, limit int) ([]store.Event, error) {
	return s.queryEvents(ctx,
		`SELECT `+eventCols+` FROM events
		  WHERE pos > ? AND channel_id IN (SELECT channel_id FROM members WHERE user_id = ?)
		  ORDER BY pos LIMIT ?`, afterPos, userID, limit)
}

func (s *Store) HeadPos(ctx context.Context) (int64, error) {
	var head int64
	err := s.read.QueryRowContext(ctx, `SELECT coalesce(max(pos), 0) FROM events`).Scan(&head)
	return head, err
}

// Commands

const commandCols = `id, name, url, secret, description, usage, created_by, created_unix_ms`

func scanCommand(row interface{ Scan(...any) error }) (store.Command, error) {
	var c store.Command
	var created int64
	err := row.Scan(&c.ID, &c.Name, &c.URL, &c.Secret, &c.Description, &c.Usage, &c.CreatedBy, &created)
	c.CreatedAt = fromMS(created)
	return c, err
}

func (s *Store) CreateCommand(ctx context.Context, c store.Command) (store.Command, error) {
	out, err := scanCommand(s.write.QueryRowContext(ctx,
		`INSERT INTO commands (name, url, secret, description, usage, created_by, created_unix_ms) VALUES (?, ?, ?, ?, ?, ?, ?) RETURNING `+commandCols,
		c.Name, c.URL, c.Secret, c.Description, c.Usage, c.CreatedBy, ms(time.Now())))
	return out, mapErr(err)
}

func (s *Store) ListCommands(ctx context.Context) ([]store.Command, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT `+commandCols+` FROM commands ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []store.Command
	for rows.Next() {
		c, err := scanCommand(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) DeleteCommand(ctx context.Context, id int64) error {
	res, err := s.write.ExecContext(ctx, `DELETE FROM commands WHERE id = ?`, id)
	return affectedOne(res, err)
}

// Webhooks and the outbox

const webhookCols = `id, kind, name, channel_id, token_hash, url, secret, trigger_words, bot_user_id, created_by, created_unix_ms`

func scanWebhook(row interface{ Scan(...any) error }) (store.Webhook, error) {
	var w store.Webhook
	var triggers string
	var created int64
	err := row.Scan(&w.ID, &w.Kind, &w.Name, &w.ChannelID, &w.TokenHash, &w.URL, &w.Secret, &triggers, &w.BotUserID, &w.CreatedBy, &created)
	if triggers != "" {
		w.TriggerWords = strings.Split(triggers, "\n")
	}
	w.CreatedAt = fromMS(created)
	return w, err
}

func (s *Store) CreateWebhook(ctx context.Context, w store.Webhook) (store.Webhook, error) {
	out, err := scanWebhook(s.write.QueryRowContext(ctx,
		`INSERT INTO webhooks (kind, name, channel_id, token_hash, url, secret, trigger_words, bot_user_id, created_by, created_unix_ms)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING `+webhookCols,
		w.Kind, w.Name, w.ChannelID, w.TokenHash, w.URL, w.Secret, strings.Join(w.TriggerWords, "\n"), w.BotUserID, w.CreatedBy, ms(time.Now())))
	return out, mapErr(err)
}

func (s *Store) ListWebhooks(ctx context.Context, kind store.WebhookKind) ([]store.Webhook, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT `+webhookCols+` FROM webhooks WHERE kind = ? ORDER BY id`, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []store.Webhook
	for rows.Next() {
		w, err := scanWebhook(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (s *Store) WebhookByTokenHash(ctx context.Context, tokenHash []byte) (store.Webhook, error) {
	w, err := scanWebhook(s.read.QueryRowContext(ctx, `SELECT `+webhookCols+` FROM webhooks WHERE token_hash = ?`, tokenHash))
	return w, mapErr(err)
}

func (s *Store) DeleteWebhook(ctx context.Context, id int64) error {
	res, err := s.write.ExecContext(ctx, `DELETE FROM webhooks WHERE id = ?`, id)
	return affectedOne(res, err)
}

func (s *Store) DueOutbox(ctx context.Context, now time.Time, limit int) ([]store.OutboxItem, error) {
	rows, err := s.read.QueryContext(ctx,
		`SELECT id, webhook_id, channel_id, seq, attempts, created_unix_ms FROM outbox
		  WHERE status = 0 AND next_attempt_unix_ms <= ? ORDER BY next_attempt_unix_ms, id LIMIT ?`, ms(now), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []store.OutboxItem
	for rows.Next() {
		var it store.OutboxItem
		var created int64
		if err := rows.Scan(&it.ID, &it.WebhookID, &it.ChannelID, &it.Seq, &it.Attempts, &created); err != nil {
			return nil, err
		}
		it.CreatedAt = fromMS(created)
		out = append(out, it)
	}
	return out, rows.Err()
}

func (s *Store) CompleteOutbox(ctx context.Context, id int64) error {
	res, err := s.write.ExecContext(ctx, `UPDATE outbox SET status = 1, attempts = attempts + 1, last_error = '' WHERE id = ? AND status = 0`, id)
	return affectedOne(res, err)
}

func (s *Store) RetryOutbox(ctx context.Context, id int64, next time.Time, lastErr string) error {
	res, err := s.write.ExecContext(ctx,
		`UPDATE outbox SET attempts = attempts + 1, next_attempt_unix_ms = ?, last_error = ? WHERE id = ? AND status = 0`, ms(next), lastErr, id)
	return affectedOne(res, err)
}

func (s *Store) AbandonOutbox(ctx context.Context, id int64, lastErr string) error {
	res, err := s.write.ExecContext(ctx, `UPDATE outbox SET status = 2, attempts = attempts + 1, last_error = ? WHERE id = ? AND status = 0`, lastErr, id)
	return affectedOne(res, err)
}

func (s *Store) PendingOutbox(ctx context.Context) (int, error) {
	var n int
	err := s.read.QueryRowContext(ctx, `SELECT count(*) FROM outbox WHERE status = 0`).Scan(&n)
	return n, err
}

// Passkeys

func (s *Store) AddPasskey(ctx context.Context, p store.Passkey) error {
	_, err := s.write.ExecContext(ctx,
		`INSERT INTO passkeys (id, user_id, name, data, created_unix_ms) VALUES (?, ?, ?, ?, ?)`,
		p.ID, p.UserID, p.Name, p.Data, ms(p.CreatedAt))
	return mapErr(err)
}

func (s *Store) PasskeysForUser(ctx context.Context, userID int64) ([]store.Passkey, error) {
	rows, err := s.read.QueryContext(ctx,
		`SELECT id, name, data, created_unix_ms, last_used_unix_ms FROM passkeys WHERE user_id = ? ORDER BY created_unix_ms`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []store.Passkey
	for rows.Next() {
		p := store.Passkey{UserID: userID}
		var created, used int64
		if err := rows.Scan(&p.ID, &p.Name, &p.Data, &created, &used); err != nil {
			return nil, err
		}
		p.CreatedAt = fromMS(created)
		if used != 0 {
			p.LastUsedAt = fromMS(used)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) UsePasskey(ctx context.Context, id, data []byte, at time.Time) error {
	res, err := s.write.ExecContext(ctx, `UPDATE passkeys SET data = ?, last_used_unix_ms = ? WHERE id = ?`, data, ms(at), id)
	return affectedOne(res, err)
}

func (s *Store) DeletePasskey(ctx context.Context, userID int64, id []byte) error {
	res, err := s.write.ExecContext(ctx, `DELETE FROM passkeys WHERE id = ? AND user_id = ?`, id, userID)
	return affectedOne(res, err)
}

// Files

const fileCols = `id, uploader_id, name, mime_type, size, width, height, has_preview, channel_id, seq, deleted, created_unix_ms`

func scanFile(row interface{ Scan(...any) error }) (store.File, error) {
	var f store.File
	var preview, deleted, created int64
	err := row.Scan(&f.ID, &f.UploaderID, &f.Name, &f.MimeType, &f.Size, &f.Width, &f.Height, &preview, &f.ChannelID, &f.Seq, &deleted, &created)
	f.HasPreview, f.Deleted, f.CreatedAt = preview != 0, deleted != 0, fromMS(created)
	return f, err
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (s *Store) CreateFile(ctx context.Context, f store.File) error {
	_, err := s.write.ExecContext(ctx,
		`INSERT INTO files (id, uploader_id, name, mime_type, size, width, height, has_preview, created_unix_ms) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		f.ID, f.UploaderID, f.Name, f.MimeType, f.Size, f.Width, f.Height, boolInt(f.HasPreview), ms(f.CreatedAt))
	return mapErr(err)
}

func (s *Store) FileByID(ctx context.Context, id string) (store.File, error) {
	f, err := scanFile(s.read.QueryRowContext(ctx, `SELECT `+fileCols+` FROM files WHERE id = ?`, id))
	return f, mapErr(err)
}

func (s *Store) FilesToSweep(ctx context.Context, staleBefore time.Time, limit int) ([]store.File, error) {
	rows, err := s.read.QueryContext(ctx,
		`SELECT `+fileCols+` FROM files WHERE deleted = 1 OR (channel_id = 0 AND created_unix_ms < ?) LIMIT ?`, ms(staleBefore), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []store.File
	for rows.Next() {
		f, err := scanFile(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *Store) DeleteFileRecord(ctx context.Context, id string) error {
	_, err := s.write.ExecContext(ctx, `DELETE FROM files WHERE id = ?`, id)
	return err
}

// Search

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func indexMessage(ctx context.Context, db execer, channelID, seq, authorID int64, text string) error {
	if _, err := db.ExecContext(ctx, `DELETE FROM message_search WHERE channel_id = ? AND seq = ?`, channelID, seq); err != nil {
		return err
	}
	if strings.TrimSpace(text) == "" {
		return nil
	}
	_, err := db.ExecContext(ctx, `INSERT INTO message_search (text, channel_id, seq, author_id) VALUES (?, ?, ?, ?)`, text, channelID, seq, authorID)
	return err
}

func (s *Store) IndexMessage(ctx context.Context, channelID, seq, authorID int64, text string) error {
	return inTx(ctx, s.write, func(tx *sql.Tx) error { return indexMessage(ctx, tx, channelID, seq, authorID, text) })
}

func (s *Store) UnindexMessage(ctx context.Context, channelID, seq int64) error {
	_, err := s.write.ExecContext(ctx, `DELETE FROM message_search WHERE channel_id = ? AND seq = ?`, channelID, seq)
	return err
}

func (s *Store) Search(ctx context.Context, userID int64, q store.SearchQuery, limit int) ([]store.SearchHit, error) {
	query := `SELECT s.channel_id, s.seq, e.thread_root_seq, s.author_id, e.created_unix_ms,
	                 snippet(message_search, 0, char(1), char(2), '…', 16)
	            FROM message_search s
	            JOIN members m ON m.channel_id = s.channel_id AND m.user_id = ?
	            JOIN events e ON e.channel_id = s.channel_id AND e.seq = s.seq
	           WHERE message_search MATCH ?`
	args := []any{userID, q.Terms}
	if q.ChannelID != 0 {
		query += ` AND s.channel_id = ?`
		args = append(args, q.ChannelID)
	}
	if q.AuthorID != 0 {
		query += ` AND s.author_id = ?`
		args = append(args, q.AuthorID)
	}
	query += ` ORDER BY e.pos DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.read.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []store.SearchHit
	for rows.Next() {
		var h store.SearchHit
		var created int64
		if err := rows.Scan(&h.ChannelID, &h.Seq, &h.ThreadRootSeq, &h.AuthorID, &created, &h.Snippet); err != nil {
			return nil, err
		}
		h.CreatedAt = fromMS(created)
		out = append(out, h)
	}
	return out, rows.Err()
}

func (s *Store) Meta(ctx context.Context, key string) (string, error) {
	var v string
	err := s.read.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

func (s *Store) SetMeta(ctx context.Context, key, value string) error {
	_, err := s.write.ExecContext(ctx, `INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT (key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

func (s *Store) ChannelIDs(ctx context.Context) ([]int64, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT id FROM channels ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// Pins and threads

func (s *Store) Pins(ctx context.Context, channelID int64) ([]store.Pin, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT seq, pinned_by, pinned_unix_ms FROM pins WHERE channel_id = ? ORDER BY pinned_unix_ms DESC, seq DESC`, channelID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []store.Pin
	for rows.Next() {
		var p store.Pin
		var at int64
		if err := rows.Scan(&p.Seq, &p.PinnedBy, &at); err != nil {
			return nil, err
		}
		p.PinnedAt = fromMS(at)
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) ActiveCalls(ctx context.Context) ([]store.ActiveCall, error) {
	rows, err := s.read.QueryContext(ctx,
		`SELECT id, channel_id, started_seq, started_by, video, started_unix_ms FROM active_calls ORDER BY started_unix_ms, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []store.ActiveCall
	for rows.Next() {
		var a store.ActiveCall
		var at int64
		if err := rows.Scan(&a.ID, &a.ChannelID, &a.StartedSeq, &a.StartedBy, &a.Video, &at); err != nil {
			return nil, err
		}
		a.StartedAt = fromMS(at)
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) ThreadFollows(ctx context.Context, userID int64) ([]store.ThreadFollow, error) {
	rows, err := s.read.QueryContext(ctx,
		`SELECT f.channel_id, f.root_seq, f.following, f.read_seq FROM thread_follows f
		   JOIN members m ON m.channel_id = f.channel_id AND m.user_id = f.user_id
		  WHERE f.user_id = ?`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []store.ThreadFollow
	for rows.Next() {
		var f store.ThreadFollow
		var following int
		if err := rows.Scan(&f.ChannelID, &f.RootSeq, &following, &f.ReadSeq); err != nil {
			return nil, err
		}
		f.Following = following == followYes
		out = append(out, f)
	}
	return out, rows.Err()
}

// thread_follows.following: an explicit unfollow must survive later replies and mentions, but a
// thread that was only read (opened) has no decision yet, so a reply or mention may still follow it.
const (
	followNo        = 0
	followYes       = 1
	followUndecided = 2
)

func markThreadRead(ctx context.Context, db execer, userID, channelID, rootSeq, seq int64) error {
	_, err := db.ExecContext(ctx,
		`INSERT INTO thread_follows (user_id, channel_id, root_seq, following, read_seq) VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT (user_id, channel_id, root_seq) DO UPDATE SET read_seq = max(read_seq, excluded.read_seq)`,
		userID, channelID, rootSeq, followUndecided, seq)
	return err
}

func (s *Store) MarkThreadRead(ctx context.Context, userID, channelID, rootSeq, seq int64) error {
	return markThreadRead(ctx, s.write, userID, channelID, rootSeq, seq)
}

func (s *Store) SetThreadFollow(ctx context.Context, userID, channelID, rootSeq int64, follow bool) error {
	_, err := s.write.ExecContext(ctx,
		`INSERT INTO thread_follows (user_id, channel_id, root_seq, following) VALUES (?, ?, ?, ?)
		 ON CONFLICT (user_id, channel_id, root_seq) DO UPDATE SET following = excluded.following`,
		userID, channelID, rootSeq, map[bool]int{true: followYes, false: followNo}[follow])
	return err
}

// Retention

func (s *Store) SetChannelRetention(ctx context.Context, channelID int64, days int) error {
	res, err := s.write.ExecContext(ctx, `UPDATE channels SET retention_days = ? WHERE id = ?`, days, channelID)
	return affectedOne(res, err)
}

func (s *Store) EventsCreatedBefore(ctx context.Context, channelID int64, before time.Time, afterSeq int64, limit int) ([]store.Event, error) {
	return s.queryEvents(ctx,
		`SELECT `+eventCols+` FROM events WHERE channel_id = ? AND seq > ? AND created_unix_ms < ? ORDER BY seq LIMIT ?`,
		channelID, afterSeq, ms(before), limit)
}

func (s *Store) ExpireMessage(ctx context.Context, channelID, seq int64, payload []byte) error {
	return inTx(ctx, s.write, func(tx *sql.Tx) error {
		for _, q := range []string{
			`UPDATE events SET payload = ? WHERE channel_id = ? AND seq = ?`,
			`DELETE FROM message_search WHERE ? IS NOT NULL AND channel_id = ? AND seq = ?`,
			`UPDATE files SET deleted = 1 WHERE ? IS NOT NULL AND channel_id = ? AND seq = ?`,
			`DELETE FROM mentions WHERE ? IS NOT NULL AND channel_id = ? AND seq = ?`,
			`DELETE FROM pins WHERE ? IS NOT NULL AND channel_id = ? AND seq = ?`,
		} {
			if _, err := tx.ExecContext(ctx, q, payload, channelID, seq); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) ScrubEvent(ctx context.Context, channelID, seq int64, payload []byte) error {
	_, err := s.write.ExecContext(ctx, `UPDATE events SET payload = ? WHERE channel_id = ? AND seq = ?`, payload, channelID, seq)
	return err
}
