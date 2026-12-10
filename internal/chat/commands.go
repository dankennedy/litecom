package chat

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	litecomv1 "github.com/dankennedy/litecom/gen/litecom/v1"
	"github.com/dankennedy/litecom/internal/apierr"
	"github.com/dankennedy/litecom/internal/signing"
	"github.com/dankennedy/litecom/internal/store"
)

const (
	extensionTimeout = 3 * time.Second
	giphyTimeout     = 5 * time.Second
	maxResponseBytes = 64 << 10
)

var commandNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

type builtin struct {
	usage, description string
	run                func(s *Service, ctx context.Context, c *conn, id uint64, u store.User, cmd *litecomv1.RunCommand, args string) error
}

// builtins is filled in init because /help lists it, which would otherwise be an initialisation
// cycle.
var builtins map[string]builtin

func init() {
	builtins = map[string]builtin{
		"help":   {"/help", "List the available commands", (*Service).cmdHelp},
		"me":     {"/me <action>", "Post an action, such as \"/me is away until 3pm\"", (*Service).cmdMe},
		"topic":  {"/topic <text>", "Set the channel topic", (*Service).cmdTopic},
		"invite": {"/invite @user [@user...]", "Add people to this channel", (*Service).cmdInvite},
		"leave":  {"/leave", "Leave this channel", (*Service).cmdLeave},
		"mute":   {"/mute", "Stop notifications for this channel", (*Service).cmdMute},
		"unmute": {"/unmute", "Notify about every message in this channel again", (*Service).cmdUnmute},
		"giphy":  {"/giphy <search>", "Post a GIF from Giphy (needs internet access and an API key)", (*Service).cmdGiphy},
	}
}

func (s *Service) loadCommands(ctx context.Context) error {
	cmds, err := s.store.ListCommands(ctx)
	if err != nil {
		return err
	}
	s.cmdMu.Lock()
	defer s.cmdMu.Unlock()
	s.extensions = map[string]store.Command{}
	for _, c := range cmds {
		s.extensions[c.Name] = c
	}
	return nil
}

// CreateCommand registers an extension command and returns it with its signing secret.
func (s *Service) CreateCommand(ctx context.Context, by store.User, name, rawURL, description, usage string) (store.Command, error) {
	if by.Role != store.RoleAdmin {
		return store.Command{}, apierr.Forbidden
	}
	name = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(name)), "/")
	if !commandNamePattern.MatchString(name) {
		return store.Command{}, apierr.Invalid("command names are 1 to 32 characters: lower case letters, digits, '-' or '_'")
	}
	if _, ok := builtins[name]; ok {
		return store.Command{}, apierr.New(litecomv1.ErrorCode_ERROR_CODE_CONFLICT, "/%s is built in", name)
	}
	if u, err := url.Parse(rawURL); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return store.Command{}, apierr.Invalid("url must be an absolute http or https URL")
	}
	secret := make([]byte, 32)
	_, _ = rand.Read(secret)
	cmd, err := s.store.CreateCommand(ctx, store.Command{
		Name: name, URL: rawURL, Secret: hex.EncodeToString(secret), Description: description, Usage: usage, CreatedBy: by.ID,
	})
	if errors.Is(err, store.ErrExists) {
		return store.Command{}, apierr.New(litecomv1.ErrorCode_ERROR_CODE_CONFLICT, "/%s already exists", name)
	}
	if err != nil {
		return store.Command{}, err
	}
	return cmd, s.loadCommands(ctx)
}

func (s *Service) ListExtensionCommands(ctx context.Context, by store.User) ([]store.Command, error) {
	if by.Role != store.RoleAdmin {
		return nil, apierr.Forbidden
	}
	return s.store.ListCommands(ctx)
}

func (s *Service) DeleteCommand(ctx context.Context, by store.User, id int64) error {
	if by.Role != store.RoleAdmin {
		return apierr.Forbidden
	}
	if err := s.store.DeleteCommand(ctx, id); err != nil {
		return storeErr(err)
	}
	return s.loadCommands(ctx)
}

func (s *Service) commandList() []*litecomv1.CommandInfo {
	var out []*litecomv1.CommandInfo
	for name, b := range builtins {
		out = append(out, &litecomv1.CommandInfo{Name: name, Description: b.description, Usage: b.usage})
	}
	s.cmdMu.RLock()
	for _, c := range s.extensions {
		usage := c.Usage
		if usage == "" {
			usage = "/" + c.Name
		}
		out = append(out, &litecomv1.CommandInfo{Name: c.Name, Description: c.Description, Usage: usage})
	}
	s.cmdMu.RUnlock()
	slices.SortFunc(out, func(a, b *litecomv1.CommandInfo) int { return strings.Compare(a.GetName(), b.GetName()) })
	return out
}

func (s *Service) runCommand(ctx context.Context, c *conn, id uint64, u store.User, cmd *litecomv1.RunCommand) error {
	if err := s.requireMember(cmd.GetChannelId(), u.ID); err != nil {
		return err
	}
	// A retry of a command that already posted gets the original ack without running it again,
	// which matters for extension commands with side effects.
	if cmd.GetClientMsgId() != "" {
		if prior, err := s.store.EventByClientMsgID(ctx, u.ID, cmd.GetClientMsgId()); err == nil {
			c.reply(id, &litecomv1.ServerFrame{Kind: &litecomv1.ServerFrame_SendAck{SendAck: &litecomv1.SendAck{
				ClientMsgId: cmd.GetClientMsgId(), ChannelId: prior.ChannelID, Seq: prior.Seq, Pos: prior.Pos, Duplicate: true,
			}}})
			return nil
		}
	}
	text := strings.TrimSpace(cmd.GetText())
	name, args, _ := strings.Cut(strings.TrimPrefix(text, "/"), " ")
	name, args = strings.ToLower(name), strings.TrimSpace(args)
	if !strings.HasPrefix(text, "/") || !commandNamePattern.MatchString(name) {
		return apierr.Invalid("commands start with / followed by a name")
	}
	if b, ok := builtins[name]; ok {
		return b.run(s, ctx, c, id, u, cmd, args)
	}
	s.cmdMu.RLock()
	ext, ok := s.extensions[name]
	s.cmdMu.RUnlock()
	if !ok {
		return apierr.Invalid("unknown command /%s; try /help", name)
	}
	return s.runExtension(ctx, c, id, u, cmd, ext, args)
}

func (s *Service) ephemeral(c *conn, id uint64, cmd *litecomv1.RunCommand, text string, atts ...*litecomv1.Attachment) error {
	c.reply(id, &litecomv1.ServerFrame{Kind: &litecomv1.ServerFrame_Ephemeral{Ephemeral: &litecomv1.Ephemeral{
		ChannelId: cmd.GetChannelId(), ThreadRootSeq: cmd.GetThreadRootSeq(), Text: text, Attachments: atts,
	}}})
	return nil
}

// post sends a message on the user's behalf as the result of a command.
func (s *Service) post(ctx context.Context, c *conn, id uint64, u store.User, cmd *litecomv1.RunCommand, mp *litecomv1.MessagePosted) error {
	msgID := cmd.GetClientMsgId()
	if msgID == "" {
		return apierr.Invalid("client_msg_id is required for commands that post")
	}
	return s.sendAs(ctx, c, id, u, &litecomv1.Send{
		ChannelId: cmd.GetChannelId(), ClientMsgId: msgID, ThreadRootSeq: cmd.GetThreadRootSeq(),
		Body: &litecomv1.Send_MessagePosted{MessagePosted: mp},
	}, true)
}

func (s *Service) cmdHelp(_ context.Context, c *conn, id uint64, _ store.User, cmd *litecomv1.RunCommand, _ string) error {
	var b strings.Builder
	b.WriteString("Available commands:\n")
	for _, info := range s.commandList() {
		fmt.Fprintf(&b, "- `%s`: %s\n", info.GetUsage(), info.GetDescription())
	}
	return s.ephemeral(c, id, cmd, b.String())
}

func (s *Service) cmdMe(ctx context.Context, c *conn, id uint64, u store.User, cmd *litecomv1.RunCommand, args string) error {
	if args == "" {
		return apierr.Invalid("usage: /me <action>")
	}
	return s.post(ctx, c, id, u, cmd, &litecomv1.MessagePosted{Text: args, Action: true})
}

func (s *Service) cmdTopic(ctx context.Context, c *conn, id uint64, u store.User, cmd *litecomv1.RunCommand, args string) error {
	if args == "" {
		return apierr.Invalid("usage: /topic <text>")
	}
	return s.updateChannel(ctx, c, id, u, &litecomv1.UpdateChannel{ChannelId: cmd.GetChannelId(), Topic: args})
}

func (s *Service) cmdInvite(ctx context.Context, c *conn, id uint64, u store.User, cmd *litecomv1.RunCommand, args string) error {
	var ids []int64
	for _, f := range strings.Fields(args) {
		target, err := s.store.UserByUsername(ctx, strings.ToLower(strings.TrimPrefix(f, "@")))
		if err != nil {
			return apierr.Invalid("no user %s", f)
		}
		ids = append(ids, target.ID)
	}
	if len(ids) == 0 {
		return apierr.Invalid("usage: /invite @user [@user...]")
	}
	return s.addMembers(ctx, c, id, u, &litecomv1.AddMembers{ChannelId: cmd.GetChannelId(), UserIds: ids})
}

func (s *Service) cmdLeave(ctx context.Context, c *conn, id uint64, u store.User, cmd *litecomv1.RunCommand, _ string) error {
	return s.leaveChannel(ctx, c, id, u, cmd.GetChannelId())
}

func (s *Service) cmdMute(ctx context.Context, c *conn, id uint64, u store.User, cmd *litecomv1.RunCommand, _ string) error {
	return s.setNotifyLevel(ctx, c, id, u, &litecomv1.SetNotifyLevel{ChannelId: cmd.GetChannelId(), Level: litecomv1.NotifyLevel_NOTIFY_LEVEL_NONE})
}

func (s *Service) cmdUnmute(ctx context.Context, c *conn, id uint64, u store.User, cmd *litecomv1.RunCommand, _ string) error {
	return s.setNotifyLevel(ctx, c, id, u, &litecomv1.SetNotifyLevel{ChannelId: cmd.GetChannelId(), Level: litecomv1.NotifyLevel_NOTIFY_LEVEL_ALL})
}

// cmdGiphy needs an API key and the internet, neither of which litecom can assume (plan 001), so
// every failure is an ephemeral explanation rather than an error.
func (s *Service) cmdGiphy(ctx context.Context, c *conn, id uint64, u store.User, cmd *litecomv1.RunCommand, args string) error {
	if args == "" {
		return apierr.Invalid("usage: /giphy <search>")
	}
	if s.cfg.GiphyAPIKey == "" {
		return s.ephemeral(c, id, cmd, "/giphy is not set up on this server (it needs LITECOM_GIPHY_API_KEY and internet access).")
	}
	q := url.Values{"api_key": {s.cfg.GiphyAPIKey}, "q": {args}, "limit": {"1"}, "rating": {"g"}}
	gctx, cancel := context.WithTimeout(ctx, giphyTimeout)
	defer cancel()
	req, _ := http.NewRequestWithContext(gctx, http.MethodGet, strings.TrimRight(s.cfg.GiphyBaseURL, "/")+"/v1/gifs/search?"+q.Encode(), nil)
	res, err := s.httpClient.Do(req)
	if err != nil {
		return s.ephemeral(c, id, cmd, "Giphy could not be reached; the internet may be unavailable.")
	}
	defer res.Body.Close()
	var out struct {
		Data []struct {
			URL    string `json:"url"`
			Title  string `json:"title"`
			Images struct {
				FixedHeight struct {
					URL string `json:"url"`
				} `json:"fixed_height"`
			} `json:"images"`
		} `json:"data"`
	}
	if res.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(res.Body, maxResponseBytes*16)).Decode(&out) != nil {
		return s.ephemeral(c, id, cmd, fmt.Sprintf("Giphy returned an error (HTTP %d).", res.StatusCode))
	}
	if len(out.Data) == 0 || out.Data[0].Images.FixedHeight.URL == "" {
		return s.ephemeral(c, id, cmd, fmt.Sprintf("No GIFs found for %q.", args))
	}
	gif := out.Data[0]
	return s.post(ctx, c, id, u, cmd, &litecomv1.MessagePosted{
		Text:        "/giphy " + args,
		Attachments: []*litecomv1.Attachment{{Title: gif.Title, TitleUrl: gif.URL, ImageUrl: gif.Images.FixedHeight.URL}},
	})
}

// extensionResponse is the Slack-compatible reply an extension command may return.
type extensionResponse struct {
	ResponseType string `json:"response_type"`
	Text         string `json:"text"`
	Attachments  []struct {
		Title     string `json:"title"`
		TitleLink string `json:"title_link"`
		Text      string `json:"text"`
		ImageURL  string `json:"image_url"`
		Color     string `json:"color"`
	} `json:"attachments"`
}

func (s *Service) runExtension(ctx context.Context, c *conn, id uint64, u store.User, cmd *litecomv1.RunCommand, ext store.Command, args string) error {
	ch, err := s.store.ChannelByID(ctx, cmd.GetChannelId())
	if err != nil {
		return storeErr(err)
	}
	form := url.Values{
		"command":         {"/" + ext.Name},
		"text":            {args},
		"user_id":         {strconv.FormatInt(u.ID, 10)},
		"user_name":       {u.Username},
		"channel_id":      {strconv.FormatInt(ch.ID, 10)},
		"channel_name":    {ch.Name},
		"thread_root_seq": {strconv.FormatInt(cmd.GetThreadRootSeq(), 10)},
		"response_url":    {s.newResponseURL(u, ch.ID, cmd.GetThreadRootSeq())},
	}
	body := []byte(form.Encode())
	ectx, cancel := context.WithTimeout(ctx, extensionTimeout)
	defer cancel()
	req, _ := http.NewRequestWithContext(ectx, http.MethodPost, ext.URL, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", "litecom/"+s.cfg.Version)
	signing.Sign(req, ext.Secret, time.Now(), body)
	res, err := s.httpClient.Do(req)
	if err != nil {
		s.log.Warn("extension command failed", "command", ext.Name, "error", err)
		return s.ephemeral(c, id, cmd, fmt.Sprintf("/%s did not respond.", ext.Name))
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, maxResponseBytes))
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return s.ephemeral(c, id, cmd, fmt.Sprintf("/%s failed (HTTP %d).", ext.Name, res.StatusCode))
	}
	var out extensionResponse
	if len(bytes.TrimSpace(raw)) == 0 {
		c.reply(id, &litecomv1.ServerFrame{Kind: &litecomv1.ServerFrame_Ok{Ok: &litecomv1.Ok{}}})
		return nil
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		// Slack accepts a plain-text body as an ephemeral reply.
		return s.ephemeral(c, id, cmd, string(raw))
	}
	var atts []*litecomv1.Attachment
	for _, a := range out.Attachments {
		atts = append(atts, &litecomv1.Attachment{Title: a.Title, TitleUrl: a.TitleLink, Text: a.Text, ImageUrl: a.ImageURL, Color: a.Color})
	}
	if out.ResponseType == "in_channel" {
		return s.post(ctx, c, id, u, cmd, &litecomv1.MessagePosted{Text: out.Text, Attachments: atts})
	}
	return s.ephemeral(c, id, cmd, out.Text, atts...)
}
