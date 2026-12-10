// Package store defines the storage contract every litecom backend implements. Implementations
// must pass the conformance suite in package storetest.
package store

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"
)

var (
	// ErrNotFound is returned when a referenced user, session or channel does not exist.
	ErrNotFound = errors.New("store: not found")
	// ErrExists is returned when a unique value (username, channel name) is already taken.
	ErrExists = errors.New("store: already exists")
	// ErrConflict is returned when a client message id was already used by the same author in a
	// different channel.
	ErrConflict = errors.New("store: client message id reused in another channel")
)

type Role int

const (
	RoleMember Role = 1
	RoleAdmin  Role = 2
	// RoleBot is an integration's identity; it has no password and cannot sign in.
	RoleBot Role = 3
)

type User struct {
	ID          int64
	Username    string
	DisplayName string
	// Email is where the user's invite was sent; empty for accounts created without one.
	Email         string
	PasswordHash  []byte
	Role          Role
	AvatarVersion int64
	// AvatarKey is the blob key prefix of an uploaded avatar, or empty for the identicon.
	AvatarKey string
	Status    Status
	CreatedAt time.Time
}

// Status is a user's custom status; Expires is zero when it does not expire.
type Status struct {
	Emoji   string
	Text    string
	Expires time.Time
}

type NewUser struct {
	Username     string
	DisplayName  string
	Email        string
	PasswordHash []byte
	Role         Role
}

type Session struct {
	TokenHash  []byte
	UserID     int64
	CreatedAt  time.Time
	LastUsedAt time.Time
	ExpiresAt  time.Time
}

// Invite lets one person create an account. Only the token's hash is stored.
type Invite struct {
	TokenHash []byte
	Email     string
	CreatedBy int64
	CreatedAt time.Time
	ExpiresAt time.Time
	UsedAt    time.Time // zero until used
	UsedBy    int64
}

type ChannelKind int

const (
	ChannelPublic  ChannelKind = 1
	ChannelPrivate ChannelKind = 2
	ChannelDirect  ChannelKind = 3
)

type Channel struct {
	ID    int64
	Kind  ChannelKind
	Name  string // empty for direct channels
	Topic string
	// DirectKey identifies a direct channel by its member set (see DirectKey); empty otherwise.
	DirectKey string
	CreatedBy int64
	CreatedAt time.Time
	LastSeq   int64
	// RetentionDays is how long messages are kept; 0 means the server default.
	RetentionDays int
}

type NewChannel struct {
	Kind      ChannelKind
	Name      string
	Topic     string
	DirectKey string
	CreatedBy int64
	MemberIDs []int64
}

type NotifyLevel int

const (
	NotifyAll      NotifyLevel = 1
	NotifyMentions NotifyLevel = 2
	NotifyNone     NotifyLevel = 3
)

type Member struct {
	ChannelID   int64
	UserID      int64
	JoinedAt    time.Time
	ReadSeq     int64
	NotifyLevel NotifyLevel
	// MentionCount is set by ChannelsForUser and MemberOf: events after ReadSeq, by others, that
	// mention the user or the whole channel.
	MentionCount int64
}

type Reaction struct {
	TargetSeq int64
	UserID    int64
	Emoji     string
}

// EventKind mirrors the Event body cases in the protocol. The store does not interpret it; it is
// kept as a column so later features (search, retention) can filter without decoding payloads.
type EventKind int

type Event struct {
	Pos           int64
	ChannelID     int64
	Seq           int64
	AuthorID      int64
	ClientMsgID   string
	Kind          EventKind
	ThreadRootSeq int64
	TargetSeq     int64
	// Payload is the encoded event body. Stores keep it opaque.
	Payload   []byte
	CreatedAt time.Time
}

type NewEvent struct {
	ChannelID int64
	AuthorID  int64
	// ClientMsgID makes the append idempotent per author; empty for server-generated events.
	ClientMsgID   string
	Kind          EventKind
	ThreadRootSeq int64
	TargetSeq     int64
	Payload       []byte
	// Change, when set, is applied in the same transaction as the event, so a membership or
	// channel change can never be stored without the event that announces it.
	Change *ChannelChange
	// Outbox lists outgoing webhooks to deliver the event to. Their outbox rows are written in
	// the same transaction, so a stored event can never miss its deliveries.
	Outbox []int64
}

// ChannelChange alters a channel alongside an event. Zero fields are left alone.
type ChannelChange struct {
	AddMember    int64
	RemoveMember int64
	Name         string
	Topic        *string // nil leaves the topic unchanged; "" clears it
	// AddReaction fails with ErrExists if the user already has it; RemoveReaction fails with
	// ErrNotFound if they do not.
	AddReaction    *Reaction
	RemoveReaction *Reaction
	// Mentions records who the event mentions (user id 0 for the whole channel), for unread
	// mention counts.
	Mentions []int64
	// AttachFiles attaches uploads to the event's message. Each must be the author's own and
	// not yet attached, or the whole append fails with ErrNotFound.
	AttachFiles []string
	// DeleteFilesOf marks the files of the message with this seq deleted, for a delete event.
	DeleteFilesOf int64
	// Index sets the searchable text of a message: this event's own (Seq 0, for a post) or an
	// earlier one's (for an edit). Unindex removes a message from search (for a delete).
	Index   *SearchEntry
	Unindex int64
	// Pin and Unpin pin or unpin a message (ErrExists if already pinned, ErrNotFound if not);
	// ClearPin unpins it if pinned, for a delete.
	Pin, Unpin, ClearPin int64
	// Follow records thread interest for a reply: Users start following the thread unless they
	// already chose, and Reader's read marker moves to this event's seq.
	Follow *ThreadFollowChange
	// StartCall records the channel's active call, started by this event (ErrExists if the
	// channel already has one); its ChannelID and StartedSeq are taken from the event. EndCall
	// removes the active call with this id (ErrNotFound if there is none).
	StartCall *ActiveCall
	EndCall   string
}

// ActiveCall is a call that has started and not yet ended. Only its existence is stored, so a
// restart can end the calls it interrupted; who is in a call lives in memory.
type ActiveCall struct {
	ID         string
	ChannelID  int64
	StartedSeq int64
	StartedBy  int64
	Video      bool
	StartedAt  time.Time
}

type ThreadFollowChange struct {
	RootSeq int64
	Users   []int64
	Reader  int64
}

type Pin struct {
	Seq      int64
	PinnedBy int64
	PinnedAt time.Time
}

type ThreadFollow struct {
	ChannelID int64
	RootSeq   int64
	Following bool
	ReadSeq   int64
}

type SearchEntry struct {
	Seq  int64 // 0 means the event being appended
	Text string
}

type SearchQuery struct {
	// Terms is an FTS5 match expression built by the caller.
	Terms     string
	ChannelID int64
	AuthorID  int64
}

type SearchHit struct {
	ChannelID     int64
	Seq           int64
	ThreadRootSeq int64
	AuthorID      int64
	CreatedAt     time.Time
	Snippet       string
}

// File is an upload. ChannelID and Seq are zero until it is attached to a message.
type File struct {
	ID         string
	UploaderID int64
	Name       string
	MimeType   string
	Size       int64
	Width      int
	Height     int
	HasPreview bool
	ChannelID  int64
	Seq        int64
	Deleted    bool
	CreatedAt  time.Time
}

// Command is an extension slash command registered by an admin.
type Command struct {
	ID          int64
	Name        string
	URL         string
	Secret      string
	Description string
	Usage       string
	CreatedBy   int64
	CreatedAt   time.Time
}

type WebhookKind int

const (
	WebhookIncoming WebhookKind = 1
	WebhookOutgoing WebhookKind = 2
)

type Webhook struct {
	ID           int64
	Kind         WebhookKind
	Name         string
	ChannelID    int64
	TokenHash    []byte
	URL          string
	Secret       string
	TriggerWords []string
	BotUserID    int64
	CreatedBy    int64
	CreatedAt    time.Time
}

// OutboxItem is one pending delivery of an event to an outgoing webhook.
type OutboxItem struct {
	ID        int64
	WebhookID int64
	ChannelID int64
	Seq       int64
	Attempts  int
	CreatedAt time.Time
}

// Passkey is a registered WebAuthn credential. Data is the verified credential, opaque to the store.
type Passkey struct {
	ID         []byte
	UserID     int64
	Name       string
	Data       []byte
	CreatedAt  time.Time
	LastUsedAt time.Time
}

// Store is the persistence contract. All methods are safe for concurrent use.
type Store interface {
	CreateUser(ctx context.Context, u NewUser) (User, error)
	// CreateFirstUser creates u only if no user exists yet, atomically; otherwise ErrExists.
	CreateFirstUser(ctx context.Context, u NewUser) (User, error)
	CountUsers(ctx context.Context) (int, error)
	UserByID(ctx context.Context, id int64) (User, error)
	UserByUsername(ctx context.Context, username string) (User, error)
	ListUsers(ctx context.Context) ([]User, error)
	UpdateDisplayName(ctx context.Context, userID int64, name string) (User, error)
	SetStatus(ctx context.Context, userID int64, s Status) (User, error)
	// ClearExpiredStatuses clears statuses that expired at or before now and returns those users.
	ClearExpiredStatuses(ctx context.Context, now time.Time) ([]User, error)
	// SetAvatar records a new avatar (or "" for the identicon) and increments AvatarVersion.
	SetAvatar(ctx context.Context, userID int64, key string) (User, error)

	CreateSession(ctx context.Context, s Session) error
	SessionByTokenHash(ctx context.Context, tokenHash []byte) (Session, error)
	DeleteSession(ctx context.Context, tokenHash []byte) error
	DeleteSessionsForUser(ctx context.Context, userID int64) error
	// TouchSession records use of a session and extends its expiry.
	TouchSession(ctx context.Context, tokenHash []byte, lastUsed, expires time.Time) error

	CreateInvite(ctx context.Context, inv Invite) error
	InviteByTokenHash(ctx context.Context, tokenHash []byte) (Invite, error)
	// RegisterWithInvite atomically consumes an unused, unexpired invite and creates the user.
	// A missing, used or expired invite is ErrNotFound; a taken username is ErrExists and leaves
	// the invite unused.
	RegisterWithInvite(ctx context.Context, tokenHash []byte, u NewUser, now time.Time) (User, error)

	// CreateChannel creates the channel and adds MemberIDs as members in one transaction.
	CreateChannel(ctx context.Context, c NewChannel) (Channel, error)
	ChannelByID(ctx context.Context, id int64) (Channel, error)
	ChannelByDirectKey(ctx context.Context, key string) (Channel, error)
	// PublicChannels lists every public channel, for the channel directory.
	PublicChannels(ctx context.Context) ([]Channel, error)
	// ChannelsForUser returns the channels the user belongs to, with the user's membership.
	ChannelsForUser(ctx context.Context, userID int64) ([]Channel, []Member, error)
	AddMember(ctx context.Context, channelID, userID int64) error
	RemoveMember(ctx context.Context, channelID, userID int64) error
	Members(ctx context.Context, channelID int64) ([]Member, error)
	// MemberOf returns one membership with its mention count; ErrNotFound if not a member.
	MemberOf(ctx context.Context, channelID, userID int64) (Member, error)
	SetNotifyLevel(ctx context.Context, channelID, userID int64, level NotifyLevel) error
	// Reactions returns the current reactions on a message.
	Reactions(ctx context.Context, channelID, targetSeq int64) ([]Reaction, error)

	// AppendEvent durably stores an event with the channel's next seq and a new pos. When the
	// author already stored an event with the same ClientMsgID in the same channel, it returns
	// that event and duplicate=true without writing anything. A Change that fails (for example a
	// taken name) fails the whole append.
	AppendEvent(ctx context.Context, e NewEvent) (ev Event, duplicate bool, err error)
	EventBySeq(ctx context.Context, channelID, seq int64) (Event, error)
	// EventByClientMsgID finds an author's event by its idempotency key.
	EventByClientMsgID(ctx context.Context, authorID int64, clientMsgID string) (Event, error)
	// EventsInThread returns a thread's root, its replies and every event targeting them, oldest
	// first, up to limit.
	EventsInThread(ctx context.Context, channelID, rootSeq int64, limit int) ([]Event, error)
	// EventsTargeting returns the events whose TargetSeq is seq (edits, deletes), oldest first.
	EventsTargeting(ctx context.Context, channelID, seq int64) ([]Event, error)
	// Events returns up to limit events of a channel with seq > afterSeq, oldest first.
	Events(ctx context.Context, channelID, afterSeq int64, limit int) ([]Event, error)
	// EventsBefore returns up to limit events of a channel with seq < beforeSeq, newest first.
	EventsBefore(ctx context.Context, channelID, beforeSeq int64, limit int) ([]Event, error)
	// EventsSince returns up to limit events with pos > afterPos from the channels the user
	// currently belongs to, in pos order. Used to resume a client.
	EventsSince(ctx context.Context, userID, afterPos int64, limit int) ([]Event, error)
	// HeadPos returns the highest pos stored, or 0.
	HeadPos(ctx context.Context) (int64, error)

	// SetReadMarker moves the user's read marker forward to seq and returns the effective value,
	// which is never lower than before.
	SetReadMarker(ctx context.Context, channelID, userID, seq int64) (int64, error)

	CreateCommand(ctx context.Context, c Command) (Command, error)
	ListCommands(ctx context.Context) ([]Command, error)
	DeleteCommand(ctx context.Context, id int64) error

	CreateWebhook(ctx context.Context, w Webhook) (Webhook, error)
	ListWebhooks(ctx context.Context, kind WebhookKind) ([]Webhook, error)
	WebhookByTokenHash(ctx context.Context, tokenHash []byte) (Webhook, error)
	// DeleteWebhook removes a webhook and its pending deliveries.
	DeleteWebhook(ctx context.Context, id int64) error

	// DueOutbox returns up to limit pending deliveries due at or before now, oldest first.
	DueOutbox(ctx context.Context, now time.Time, limit int) ([]OutboxItem, error)
	CompleteOutbox(ctx context.Context, id int64) error
	// RetryOutbox records a failed attempt and when to try again.
	RetryOutbox(ctx context.Context, id int64, next time.Time, lastErr string) error
	// AbandonOutbox gives up on a delivery.
	AbandonOutbox(ctx context.Context, id int64, lastErr string) error
	// PendingOutbox counts deliveries not yet completed or abandoned.
	PendingOutbox(ctx context.Context) (int, error)

	CreateFile(ctx context.Context, f File) error
	FileByID(ctx context.Context, id string) (File, error)
	// FilesToSweep returns files to remove: deleted ones, and unattached ones created before
	// staleBefore.
	FilesToSweep(ctx context.Context, staleBefore time.Time, limit int) ([]File, error)
	DeleteFileRecord(ctx context.Context, id string) error

	// Search finds messages in channels the user currently belongs to, newest first.
	Search(ctx context.Context, userID int64, q SearchQuery, limit int) ([]SearchHit, error)
	// IndexMessage and UnindexMessage maintain the search index outside an append, for backfill.
	IndexMessage(ctx context.Context, channelID, seq, authorID int64, text string) error
	UnindexMessage(ctx context.Context, channelID, seq int64) error
	Meta(ctx context.Context, key string) (string, error)
	SetMeta(ctx context.Context, key, value string) error
	// ChannelIDs lists every channel, for maintenance jobs.
	ChannelIDs(ctx context.Context) ([]int64, error)

	Pins(ctx context.Context, channelID int64) ([]Pin, error)
	// ThreadFollows lists the user's thread states in channels they belong to.
	ThreadFollows(ctx context.Context, userID int64) ([]ThreadFollow, error)
	// MarkThreadRead moves the read marker forward, without changing whether the user follows.
	MarkThreadRead(ctx context.Context, userID, channelID, rootSeq, seq int64) error
	SetThreadFollow(ctx context.Context, userID, channelID, rootSeq int64, follow bool) error

	SetChannelRetention(ctx context.Context, channelID int64, days int) error
	// EventsCreatedBefore returns up to limit events of a channel created before the time, with
	// seq > afterSeq, oldest first; for retention.
	EventsCreatedBefore(ctx context.Context, channelID int64, before time.Time, afterSeq int64, limit int) ([]Event, error)
	// ExpireMessage replaces a message event's payload and removes what made it findable or
	// downloadable (search entry, files, mention rows), in one transaction. ScrubEvent replaces
	// only the payload, for an edit of an expired message.
	ExpireMessage(ctx context.Context, channelID, seq int64, payload []byte) error
	ScrubEvent(ctx context.Context, channelID, seq int64, payload []byte) error

	AddPasskey(ctx context.Context, p Passkey) error
	PasskeysForUser(ctx context.Context, userID int64) ([]Passkey, error)
	// UsePasskey records a sign-in: the updated credential (its sign count) and when.
	UsePasskey(ctx context.Context, id, data []byte, at time.Time) error
	DeletePasskey(ctx context.Context, userID int64, id []byte) error

	// ActiveCalls lists calls that have started and not ended, oldest first.
	ActiveCalls(ctx context.Context) ([]ActiveCall, error)
	Ping(ctx context.Context) error
	Close() error
}

// DirectKey is the canonical key of a direct channel between exactly these users: their sorted,
// de-duplicated ids. A unique index on it stops concurrent opens creating two channels.
func DirectKey(userIDs []int64) string {
	ids := slices.Clone(userIDs)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = strconv.FormatInt(id, 10)
	}
	return strings.Join(parts, ",")
}
