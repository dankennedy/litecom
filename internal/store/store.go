// Package store defines the storage contract every litecom backend implements. Implementations
// must pass the conformance suite in package storetest.
package store

import (
	"context"
	"errors"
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
)

type User struct {
	ID            int64
	Username      string
	DisplayName   string
	PasswordHash  []byte
	Role          Role
	AvatarVersion int64
	CreatedAt     time.Time
}

type NewUser struct {
	Username     string
	DisplayName  string
	PasswordHash []byte
	Role         Role
}

type Session struct {
	TokenHash []byte
	UserID    int64
	CreatedAt time.Time
	ExpiresAt time.Time
}

type ChannelKind int

const (
	ChannelPublic  ChannelKind = 1
	ChannelPrivate ChannelKind = 2
	ChannelDirect  ChannelKind = 3
)

type Channel struct {
	ID        int64
	Kind      ChannelKind
	Name      string // empty for direct channels
	Topic     string
	CreatedBy int64
	CreatedAt time.Time
	LastSeq   int64
}

type NewChannel struct {
	Kind      ChannelKind
	Name      string
	Topic     string
	CreatedBy int64
	MemberIDs []int64
}

type Member struct {
	ChannelID int64
	UserID    int64
	JoinedAt  time.Time
	ReadSeq   int64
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
}

// Store is the persistence contract. All methods are safe for concurrent use.
type Store interface {
	CreateUser(ctx context.Context, u NewUser) (User, error)
	UserByID(ctx context.Context, id int64) (User, error)
	UserByUsername(ctx context.Context, username string) (User, error)
	ListUsers(ctx context.Context) ([]User, error)

	CreateSession(ctx context.Context, s Session) error
	SessionByTokenHash(ctx context.Context, tokenHash []byte) (Session, error)
	DeleteSession(ctx context.Context, tokenHash []byte) error

	// CreateChannel creates the channel and adds MemberIDs as members in one transaction.
	CreateChannel(ctx context.Context, c NewChannel) (Channel, error)
	ChannelByID(ctx context.Context, id int64) (Channel, error)
	// ChannelsForUser returns the channels the user belongs to, with the user's membership.
	ChannelsForUser(ctx context.Context, userID int64) ([]Channel, []Member, error)
	AddMember(ctx context.Context, channelID, userID int64) error
	RemoveMember(ctx context.Context, channelID, userID int64) error
	Members(ctx context.Context, channelID int64) ([]Member, error)

	// AppendEvent durably stores an event with the channel's next seq and a new pos. When the
	// author already stored an event with the same ClientMsgID in the same channel, it returns
	// that event and duplicate=true without writing anything.
	AppendEvent(ctx context.Context, e NewEvent) (ev Event, duplicate bool, err error)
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

	Ping(ctx context.Context) error
	Close() error
}
