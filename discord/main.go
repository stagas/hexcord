// HexCord Discord transport. GPL-3.0, see LICENSE.
package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/ayn2op/arikawa/v3/api"
	"github.com/ayn2op/arikawa/v3/discord"
	"github.com/ayn2op/arikawa/v3/utils/httputil"
	"github.com/ayn2op/arikawa/v3/utils/ws"
	"github.com/ayn2op/ningen/v3"
)

var errInvalidToken = errors.New("invalid token")

type bridge struct {
	client        *api.Client
	state         *ningen.State
	output        io.Writer
	writeMu       sync.Mutex
	mu            sync.Mutex
	opened        map[discord.ChannelID]*timeline
	dmLatest      map[discord.ChannelID]discord.MessageID
	memberChannel discord.ChannelID
	memberPage    int
	order         guildOrder // owned by the synchronous gateway handler
}

type timeline struct {
	loading bool
	pending []discord.Message
	recent  [128]discord.MessageID
	next    int
}

// One record per line on the private stdout pipe. Never let Discord content
// introduce another record, a field separator or IRC formatting codes.
func (b *bridge) emit(fields ...string) {
	for i, field := range fields {
		fields[i] = strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return ' '
			}
			return r
		}, field)
	}
	b.writeMu.Lock()
	defer b.writeMu.Unlock()
	fmt.Fprintln(b.output, strings.Join(fields, "\t"))
}

func (b *bridge) message(t *timeline, m discord.Message) {
	for _, id := range t.recent {
		if m.ID == id {
			return
		}
	}
	t.recent[t.next] = m.ID
	t.next = (t.next + 1) % len(t.recent)
	name := m.Author.DisplayOrUsername()
	content := m.Content
	for _, a := range m.Attachments {
		content += " " + string(a.URL)
	}
	if content == "" {
		content = "[embedded message] " + m.URL()
	}
	b.emit("message", m.ChannelID.String(), strconv.FormatInt(m.Timestamp.Time().Unix(), 10), name, content)
}

func (b *bridge) live(m discord.Message) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.state != nil && !m.GuildID.IsValid() {
		if ch, err := b.state.Cabinet.Channel(m.ChannelID); err == nil && isDM(ch) {
			if b.dmLatest == nil {
				b.dmLatest = make(map[discord.ChannelID]discord.MessageID)
			}
			if m.ID > b.dmLatest[m.ChannelID] {
				b.dmLatest[m.ChannelID] = m.ID
				b.emit("dmactivity", m.ChannelID.String())
			}
		}
	}
	if t := b.opened[m.ChannelID]; t != nil {
		if t.loading {
			t.pending = append(t.pending, m)
		} else {
			b.message(t, m)
		}
	}
}

func (b *bridge) history(id discord.ChannelID) {
	b.mu.Lock()
	t := &timeline{loading: true}
	b.opened[id] = t
	b.mu.Unlock()
	msgs, err := b.client.Messages(id, 50)
	b.mu.Lock()
	defer b.mu.Unlock()
	if err != nil {
		b.emit("failed", id.String(), "Could not load messages. "+reason(err))
	} else {
		for i := len(msgs) - 1; i >= 0; i-- {
			b.message(t, msgs[i])
		}
		if len(msgs) == 0 {
			b.emit("notice", id.String(), "No recent messages.")
		}
	}
	t.loading = false
	for _, m := range t.pending {
		b.message(t, m)
	}
	t.pending = nil
}

// Commands are serialized so successive sends preserve the input order.
func (b *bridge) command(line string) {
	fields := strings.SplitN(line, "\t", 3)
	if len(fields) < 2 {
		return
	}
	n, err := strconv.ParseUint(fields[1], 10, 64)
	if err != nil || n == 0 {
		return
	}
	id := discord.ChannelID(n)
	switch fields[0] {
	case "members":
		if len(fields) == 3 {
			page, err := strconv.Atoi(fields[2])
			if err == nil && page >= 0 && page < 100000 {
				b.requestMembers(id, page)
			}
		}
	case "open":
		b.history(id)
	case "close":
		b.mu.Lock()
		delete(b.opened, id)
		b.mu.Unlock()
	case "send":
		if len(fields) != 3 || strings.TrimSpace(fields[2]) == "" {
			return
		}
		msg, err := b.client.SendMessage(id, fields[2])
		if err != nil {
			b.emit("notice", id.String(), "Message not sent. "+reason(err))
			return
		}
		b.live(*msg)
	}
}

// Use stable diagnostics. Raw library errors can include request details.
func reason(err error) string {
	if err == errInvalidToken {
		return "Paste one token or a single Authorization header."
	}
	if e, ok := errors.AsType[*ws.CloseEvent](err); ok && e.Code == 4004 {
		return "Discord rejected the account token."
	}
	if e, ok := errors.AsType[*httputil.HTTPError](err); ok {
		switch e.Status {
		case 401:
			return "Discord rejected this token or it has expired."
		case 403:
			return "This token lacks the required scope or permission."
		case 429:
			return "Discord rate limit reached. Try again later."
		default:
			return fmt.Sprintf("Discord returned HTTP %d.", e.Status)
		}
	}
	return "Could not reach Discord. Check your connection and token."
}

// OAuth2 grants are REST credentials. They must never be passed to IDENTIFY.
func (b *bridge) bearer() error {
	guilds, err := b.client.AllGuilds()
	if err != nil {
		return err
	}
	b.emit("ready", "OAuth2")
	for _, g := range guilds {
		b.guild(g)
	}
	restricted := 0
	for _, g := range guilds {
		channels, err := b.client.Channels(g.ID)
		if err != nil {
			restricted++
			b.emit("restricted", g.ID.String(), "Channels unavailable. The OAuth2 guilds scope only grants server information. "+reason(err))
			continue
		}
		b.channels(g.ID, channels)
	}
	b.emit("synced", fmt.Sprint(len(guilds)))
	if restricted > 0 {
		b.emit("warning", fmt.Sprintf("Could not load channels for %d of %d servers. The OAuth2 guilds scope only covers server information. Select a server for details.", restricted, len(guilds)))
	}
	return nil
}

// Arikawa uses the supplied string verbatim as the Authorization header.
// Discordo also uses that same unprefixed account token for gateway IDENTIFY.
func authorization(input string) (value string, oauth bool, err error) {
	if strings.IndexFunc(input, unicode.IsControl) >= 0 {
		return "", false, errInvalidToken
	}
	value = strings.TrimSpace(input)
	if name, rest, found := strings.Cut(value, ":"); found {
		if !strings.EqualFold(name, "Authorization") {
			return "", false, errInvalidToken
		}
		value = strings.TrimSpace(rest)
	}
	token := value
	if scheme, rest, found := strings.Cut(value, " "); found && strings.EqualFold(scheme, "Bearer") {
		oauth = true
		token = strings.TrimSpace(rest)
	}
	if token == "" || strings.EqualFold(token, "Bearer") || strings.Contains(token, ":") ||
		strings.IndexFunc(token, unicode.IsSpace) >= 0 {
		return "", false, errInvalidToken
	}
	return value, oauth, nil
}

func (b *bridge) connect(auth, url string, done chan<- error) {
	value, oauth, err := authorization(auth)
	if err != nil {
		done <- err
		return
	}
	b.client = newClient(value)
	if oauth {
		go func() {
			if err := b.bearer(); err != nil {
				done <- err
			}
		}()
		return
	}
	b.state = newState(b.client, url)
	b.state.AddSyncHandler(b.onEvent)
	go b.listen(done)
}

func (b *bridge) listen(done chan<- error) {
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	if err := b.state.Open(ctx); err != nil {
		done <- err
		return
	}
	done <- b.state.Wait(context.Background())
}

func main() {
	log.SetOutput(io.Discard)
	input := bufio.NewScanner(os.Stdin)
	if !input.Scan() {
		return
	}
	b := &bridge{output: os.Stdout, opened: make(map[discord.ChannelID]*timeline)}
	done := make(chan error, 1)
	b.connect(input.Text(), gatewayURL, done)
	commands := make(chan string, 128)
	go func() {
		for input.Scan() {
			commands <- input.Text()
		}
		close(commands)
	}()
	for {
		select {
		case err := <-done:
			b.emit("error", reason(err))
			return
		case cmd, ok := <-commands:
			if !ok {
				return
			}
			if b.client != nil {
				b.command(cmd)
			}
		}
	}
}
