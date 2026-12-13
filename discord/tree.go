// Adapted from Discordo internal/ui/channel.go and internal/ui/chat/guildstree,
// © 2025-present ayn2op. GPL-3.0, see LICENSE.
package main

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/ayn2op/arikawa/v3/discord"
	"github.com/ayn2op/arikawa/v3/gateway"
)

// Keep only the ordering metadata from READY. Subsequent settings events
// may supply just one field, including an explicit empty list to clear it.
type guildOrder struct {
	members   []discord.GuildID
	positions []discord.GuildID
	folders   []gateway.GuildFolder
}

func (o *guildOrder) update(settings *gateway.UserSettings) bool {
	if settings == nil {
		return false
	}
	if settings.GuildPositions != nil {
		o.positions = settings.GuildPositions
	}
	if settings.GuildFolders != nil {
		o.folders = settings.GuildFolders
	}
	return settings.GuildPositions != nil || settings.GuildFolders != nil
}

// Match Discordo's guildstree.rebuild: standalone servers in saved position
// order first, then folder entries (including unnamed singletons) in order.
// Keep HexCord's flat server level and append any unlisted memberships once.
func (o *guildOrder) ids() []discord.GuildID {
	remaining := make(map[discord.GuildID]bool, len(o.members))
	for _, id := range o.members {
		remaining[id] = true
	}
	foldered := make(map[discord.GuildID]bool)
	for _, folder := range o.folders {
		for _, id := range folder.GuildIDs {
			foldered[id] = true
		}
	}
	out := make([]discord.GuildID, 0, len(remaining))
	add := func(id discord.GuildID) {
		if remaining[id] {
			out = append(out, id)
			delete(remaining, id)
		}
	}
	positions := o.positions
	if len(positions) == 0 {
		positions = o.members
	}
	for _, id := range positions {
		if !foldered[id] {
			add(id)
		}
	}
	for _, folder := range o.folders {
		for _, id := range folder.GuildIDs {
			add(id)
		}
	}
	for _, id := range o.members {
		add(id)
	}
	return out
}

func (b *bridge) sendOrder(ids []discord.GuildID) {
	fields := []string{"order"}
	for _, id := range ids {
		fields = append(fields, id.String())
	}
	b.emit(fields...)
}

func channelLabel(c discord.Channel) string {
	switch c.Type {
	case discord.GuildVoice, discord.GuildStageVoice:
		return "♪ " + c.Name
	case discord.GuildForum:
		return "▤ " + c.Name
	case discord.GuildPublicThread, discord.GuildPrivateThread, discord.GuildAnnouncementThread:
		return "↳ " + c.Name
	default:
		return "#" + c.Name
	}
}

// Emit uncategorized channels first, then each nonempty category and its
// visible channels. Threads stay alongside their parent in the same category.
func channelRows(channels []discord.Channel, visible func(discord.ChannelID) bool, add func(discord.Channel, string)) {
	slices.SortStableFunc(channels, func(a, b discord.Channel) int {
		return cmp.Compare(a.Position, b.Position)
	})
	parents := make(map[discord.ChannelID]discord.Channel)
	for _, ch := range channels {
		parents[ch.ID] = ch
	}
	children := make(map[discord.ChannelID][]discord.Channel)
	categories := []discord.ChannelID{0}
	for _, ch := range channels {
		if ch.Type == discord.GuildCategory {
			categories = append(categories, ch.ID)
			continue
		}
		if !visible(ch.ID) {
			continue
		}
		parent := ch.ParentID
		if _, ok := parents[parent]; !ok {
			parent = 0
		}
		children[parent] = append(children[parent], ch)
	}
	for _, id := range categories {
		if id != 0 && len(children[id]) != 0 {
			add(parents[id], parents[id].Name)
		}
		for _, ch := range children[id] {
			add(ch, channelLabel(ch))
			for _, thread := range children[ch.ID] {
				add(thread, channelLabel(thread)+"  ·  "+ch.Name)
			}
		}
	}
}

func (b *bridge) guild(g discord.Guild) {
	name := g.Name
	if name == "" {
		name = fmt.Sprintf("Unavailable (%s)", g.ID)
	}
	b.emit("guild", g.ID.String(), name)
}

func (b *bridge) channels(id discord.GuildID, channels []discord.Channel) {
	visible := func(ch discord.ChannelID) bool { return true }
	if b.state != nil {
		cache := b.state.Offline()
		visible = func(ch discord.ChannelID) bool {
			return cache.HasPermissions(ch, discord.PermissionViewChannel)
		}
	}
	count := 0
	b.emit("begin", id.String())
	channelRows(channels, visible, func(c discord.Channel, label string) {
		if c.Type == discord.GuildCategory {
			b.emit("category", id.String(), c.ID.String(), label)
			return
		}
		b.emit("channel", id.String(), c.ID.String(), label, c.Topic)
		count++
	})
	b.emit("end", id.String(), fmt.Sprint(count))
}

func (b *bridge) refresh(id discord.GuildID) {
	if !id.IsValid() {
		return
	}
	if g, err := b.state.Cabinet.Guild(id); err == nil {
		b.guild(*g)
		channels, _ := b.state.Cabinet.Channels(id)
		b.channels(id, channels)
	}
}

func (b *bridge) onEvent(ev gateway.Event) {
	switch e := ev.(type) {
	case *gateway.ReadyEvent:
		b.emit("ready", e.User.Username)
		b.order = guildOrder{}
		b.order.update(e.UserSettings)
		byID := make(map[discord.GuildID]int, len(e.Guilds))
		for i, g := range e.Guilds {
			b.order.members = append(b.order.members, g.ID)
			byID[g.ID] = i
		}
		ids := b.order.ids()
		for _, id := range ids {
			b.guild(e.Guilds[byID[id]].Guild)
		}
		// A new READY after reconnect may reuse existing GTK rows.
		b.sendOrder(ids)
		for _, id := range ids {
			channels, _ := b.state.Cabinet.Channels(id)
			b.channels(id, channels)
		}
		b.emit("synced", fmt.Sprint(len(ids)))
	case *gateway.UserSettingsUpdateEvent:
		if b.order.update(&e.UserSettings) {
			b.sendOrder(b.order.ids())
		}
	case *gateway.ReadySupplementalEvent:
		// Some memberships arrive only in the second READY payload.
		ready := b.state.Ready()
		for i, members := range e.MergedMembers {
			if i >= len(ready.Guilds) {
				break
			}
			for _, member := range members {
				if member.UserID == ready.User.ID {
					b.refresh(ready.Guilds[i].ID)
					break
				}
			}
		}
	case *gateway.GuildCreateEvent:
		b.refresh(e.ID)
		if !slices.Contains(b.order.members, e.ID) {
			b.order.members = append(b.order.members, e.ID)
			b.sendOrder(b.order.ids())
		}
	case *gateway.GuildUpdateEvent:
		b.guild(e.Guild)
	case *gateway.GuildDeleteEvent:
		if !e.Unavailable {
			if i := slices.Index(b.order.members, e.ID); i >= 0 {
				b.order.members = slices.Delete(b.order.members, i, i+1)
			}
			b.emit("remove", e.ID.String())
		}
	case *gateway.ChannelCreateEvent:
		b.refresh(e.GuildID)
	case *gateway.ChannelDeleteEvent:
		b.refresh(e.GuildID)
	case *gateway.ChannelUpdateEvent:
		b.refresh(e.GuildID)
	case *gateway.ThreadCreateEvent:
		b.refresh(e.GuildID)
	case *gateway.ThreadUpdateEvent:
		b.refresh(e.GuildID)
	case *gateway.ThreadListSyncEvent:
		b.refresh(e.GuildID)
	case *gateway.GuildRoleUpdateEvent:
		b.refresh(e.GuildID)
	case *gateway.GuildRoleDeleteEvent:
		b.refresh(e.GuildID)
	case *gateway.ThreadDeleteEvent:
		b.refresh(e.GuildID)
	case *gateway.GuildMemberUpdateEvent:
		if me, err := b.state.Cabinet.Me(); err == nil && e.User.ID == me.ID {
			b.refresh(e.GuildID)
		}
	case *gateway.MessageCreateEvent:
		b.live(e.Message)
	}
}
