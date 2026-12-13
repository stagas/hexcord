package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ayn2op/arikawa/v3/api"
	"github.com/ayn2op/arikawa/v3/discord"
	"github.com/ayn2op/arikawa/v3/gateway"
	"github.com/gorilla/websocket"
)

func testBridge(output io.Writer) *bridge {
	return &bridge{output: output, opened: make(map[discord.ChannelID]*timeline)}
}

func TestAuthorization(t *testing.T) {
	for _, test := range []struct {
		input, want string
		oauth       bool
	}{
		{"fixture", "fixture", false},
		{"  Authorization: fixture  ", "fixture", false},
		{"authorization:fixture", "fixture", false},
		{"Bearer fixture", "Bearer fixture", true},
		{"Authorization: Bearer fixture", "Bearer fixture", true},
	} {
		value, oauth, err := authorization(test.input)
		if err != nil || value != test.want || oauth != test.oauth {
			t.Errorf("unexpected authorization result for %q", test.input)
		}
	}
	for _, input := range []string{
		"", "Authorization:", "Bearer ", "Cookie: fixture", "first second", "fixture\r\nX-Test: value",
		"fixture\tother", "first\u00a0second", "Bearer \tfixture",
	} {
		if _, _, err := authorization(input); err != errInvalidToken {
			t.Errorf("accepted invalid input %q", input)
		}
	}
}

func TestGuildOrder(t *testing.T) {
	o := guildOrder{members: []discord.GuildID{1, 2, 3, 4, 5, 6}}
	check := func(want ...discord.GuildID) {
		t.Helper()
		if got := o.ids(); !slices.Equal(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
	o.update(nil)
	check(1, 2, 3, 4, 5, 6)
	o.update(&gateway.UserSettings{
		GuildFolders: []gateway.GuildFolder{
			{GuildIDs: []discord.GuildID{5}},
			{ID: 42, GuildIDs: []discord.GuildID{3, 2, 7}},
		},
	})
	// Discordo falls back to READY order for standalone servers only.
	check(1, 4, 6, 5, 3, 2)
	o.update(&gateway.UserSettings{GuildPositions: []discord.GuildID{2, 4, 7, 1, 4, 5}})
	// Skip stale and repeated IDs. Keep 6, missing from both settings lists.
	check(4, 1, 5, 3, 2, 6)
	if o.update(&gateway.UserSettings{}) {
		t.Fatal("an unrelated settings event requested a reorder")
	}
	o.update(&gateway.UserSettings{GuildFolders: []gateway.GuildFolder{}})
	check(2, 4, 1, 5, 3, 6)
	o.update(&gateway.UserSettings{GuildPositions: []discord.GuildID{}})
	check(1, 2, 3, 4, 5, 6)
}

func TestChannelGroups(t *testing.T) {
	channels := []discord.Channel{
		{ID: 31, Type: discord.GuildCategory, Name: "Club", Position: 1},
		{ID: 32, Type: discord.GuildCategory, Name: "Club", Position: 2},
		{ID: 33, Type: discord.GuildCategory, Name: "Private"},
		{ID: 21, ParentID: 31, Name: "news", Position: 1},
		{ID: 22, ParentID: 31, Name: "general"},
		{ID: 23, ParentID: 32, Name: "general"},
		{ID: 24, ParentID: 33, Name: "secret"},
		{ID: 25, Name: "welcome"},
		{ID: 26, ParentID: 99, Name: "missing-parent"},
		{ID: 27, ParentID: 22, Type: discord.GuildPublicThread, Name: "chat"},
	}
	var rows []string
	channelRows(channels, func(id discord.ChannelID) bool { return id != 24 }, func(c discord.Channel, label string) {
		rows = append(rows, c.ID.String()+":"+label)
	})
	want := "25:#welcome/26:#missing-parent/31:Club/22:#general/27:↳ chat  ·  general/21:#news/32:Club/23:#general"
	if strings.Join(rows, "/") != want {
		t.Fatal(rows)
	}
}

func TestBearer(t *testing.T) {
	var out bytes.Buffer
	oldMe, oldGuilds, oldChannels := api.EndpointMe, api.EndpointGuilds, api.EndpointChannels
	defer func() { api.EndpointMe, api.EndpointGuilds, api.EndpointChannels = oldMe, oldGuilds, oldChannels }()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture" {
			t.Error("wrong authorization scheme")
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/users/@me/guilds":
			io.WriteString(w, `[{"id":"100","name":"Garden"},{"id":"200","name":"Private"}]`)
		case "/guilds/100/channels":
			io.WriteString(w, `[{"id":"103","name":"news","type":5,"position":1,"parent_id":"101"},
				{"id":"102","name":"lobby","type":0,"position":2},
				{"id":"101","name":"Community","type":4}]`)
		case "/guilds/200/channels":
			w.WriteHeader(403)
			io.WriteString(w, `{"message":"fixture"}`)
		case "/channels/102/messages":
			if r.Method == "POST" {
				var req struct{ Content string }
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Content != "Hi there" {
					t.Error("wrong message", err)
				}
				io.WriteString(w, `{"id":"12","channel_id":"102","content":"Hi there","author":{"username":"self"}}`)
			} else {
				io.WriteString(w, `[{"id":"11","channel_id":"102","content":"newer","author":{"username":"alice"}},
				{"id":"10","channel_id":"102","content":"older\nmessage\ttext","author":{"username":"bob"}}]`)
			}
		default:
			t.Error("unexpected request", r.URL.Path)
		}
	}))
	defer srv.Close()
	api.EndpointMe = srv.URL + "/users/@me"
	api.EndpointGuilds = srv.URL + "/guilds/"
	api.EndpointChannels = srv.URL + "/channels/"
	b := testBridge(&out)
	b.client = newClient("Bearer fixture")
	if err := b.bearer(); err != nil {
		t.Fatal(err)
	}
	b.command("open\t102")
	b.command("send\t102\tHi there")
	b.live(discord.Message{ChannelID: 102, ID: 12, Content: "Hi there"})
	b.command("close\t102")
	b.live(discord.Message{ChannelID: 102, ID: 13, Content: "ignored"})
	result := out.String()
	for _, want := range []string{"guild\t100\tGarden", "guild\t200\tPrivate", "channel\t100\t102\t#lobby", "category\t100\t101\tCommunity\nchannel\t100\t103\t#news", "end\t100\t2", "restricted\t200", "synced\t2", "warning\tCould not load channels for 1 of 2 servers", "older message text", "newer", "Hi there"} {
		if !strings.Contains(result, want) {
			t.Errorf("missing %q in %q", want, result)
		}
	}
	if strings.Contains(result, "fixture") || strings.Contains(result, "ignored") || strings.Count(result, "Hi there") != 1 || strings.Index(result, "older") > strings.Index(result, "newer") {
		t.Fatal(result)
	}
}

// Exercise the same websocket, IDENTIFY, READY decoding, state storage and
// permissions as production. No credentials or external connections.
func TestGateway(t *testing.T) {
	done := make(chan error, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
		c, err := u.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer c.Close()
		write := func(s string) {
			if err := c.WriteMessage(websocket.TextMessage, []byte(s)); err != nil {
				t.Error(err)
			}
		}
		write(`{"op":10,"d":{"heartbeat_interval":45000}}`)
		var identify struct {
			Op int
			D  struct{ Token string }
		}
		if err := c.ReadJSON(&identify); err != nil || identify.Op != 2 || identify.D.Token != "fixture" {
			t.Error("missing IDENTIFY", err)
			return
		}
		write(`{"op":0,"s":1,"t":"READY","d":{"v":9,"session_id":"local",
			"user":{"id":"99","username":"tester"},
			"guilds":[{"id":"100","name":"Garden","owner_id":"88",
				"roles":[{"id":"100","name":"@everyone","permissions":"1024"}],
				"channels":[{"id":"101","name":"general","type":0},
					{"id":"102","name":"hidden","type":0,"permission_overwrites":[{"id":"100","type":0,"deny":"1024","allow":"0"}]}]}],
			"merged_members":[[{"user_id":"99","roles":[]}]]}}`)
		write(`{"op":0,"s":2,"t":"READY_SUPPLEMENTAL","d":{}}`)
		write(`{"op":0,"s":3,"t":"CHANNEL_CREATE","d":{"id":"103","name":"news","type":0,"guild_id":"100"}}`)
		for {
			var sub struct {
				D gateway.GuildSubscriptionsBulkCommand
			}
			if err := c.ReadJSON(&sub); err != nil {
				return
			}
			if ranges := sub.D.Subscriptions[100].Channels[101]; len(ranges) > 0 && ranges[0] == [2]int{0, 99} {
				break
			}
		}
		write(`{"op":0,"s":4,"t":"GUILD_MEMBER_LIST_UPDATE","d":{"guild_id":"100","id":"restricted","online_count":1,
			"ops":[{"op":"SYNC","range":[0,99],"items":[{"member":{"user":{"id":"55","username":"private-user"}}}]}]}}`)
		write(`{"op":0,"s":5,"t":"GUILD_MEMBER_LIST_UPDATE","d":{"guild_id":"100","id":"everyone","online_count":104,
			"ops":[{"op":"SYNC","range":[0,99],"items":[{"member":{"user":{"id":"88","username":"guest"},"nick":"Guest name","presence":{"status":"online"}}}]}]}}`)
		write(`{"op":0,"s":6,"t":"GUILD_MEMBER_LIST_UPDATE","d":{"guild_id":"100","id":"everyone","online_count":104,
			"ops":[{"op":"UPDATE","index":0,"item":{"member":{"user":{"id":"88","username":"guest"},"nick":"New name","presence":{"status":"idle"}}}}]}}`)
		write(`{"op":0,"s":7,"t":"MESSAGE_CREATE","d":{"id":"105","channel_id":"101","guild_id":"100","content":"live message","author":{"id":"88","username":"guest"}}}`)
		for {
			if _, _, err := c.ReadMessage(); err != nil {
				return
			}
		}
	}))
	defer srv.Close()
	r, w := io.Pipe()
	defer r.Close()
	b := testBridge(w)
	b.opened[101] = &timeline{}
	b.connect("fixture", "ws"+strings.TrimPrefix(srv.URL, "http"), done)
	defer b.state.Close()
	lines := make(chan string, 32)
	go func() {
		scanner := bufio.NewScanner(r)
		for scanner.Scan() {
			lines <- scanner.Text()
		}
	}()
	var got string
	timeout := time.After(5 * time.Second)
	for {
		select {
		case line := <-lines:
			got += line + "\n"
			if line == "synced\t1" {
				b.command("members\t101\t0")
			}
			if strings.Contains(line, "private-user") || strings.Contains(line, "#hidden") {
				t.Fatal("hidden channel exposed")
			}
			if strings.Contains(line, "live message") {
				if !strings.Contains(got, "members\t101\t0\t104\ttrue\tGuest name\t@guest\tonline") || !strings.Contains(got, "New name\t@guest\tidle") {
					t.Fatal(got)
				}
				if !strings.Contains(got, "#news") || !strings.Contains(got, "channel\t100\t101\t#general") || !strings.Contains(got, "synced\t1") {
					t.Fatal(got)
				}
				return
			}
		case err := <-done:
			t.Fatal("connection closed early", err)
		case <-timeout:
			t.Fatalf("gateway timed out: %q", got)
		}
	}
}

func TestPrivateChannels(t *testing.T) {
	var out bytes.Buffer
	b := testBridge(&out)
	channels := []discord.Channel{
		{ID: 11, Type: discord.DirectMessage, DMRecipients: []discord.User{{Username: "sam", DisplayName: "Sam"}}},
		{ID: 12, Type: discord.GroupDM, LastMessageID: 80, DMRecipients: []discord.User{{Username: "sam"}, {Username: "jo"}}},
		{ID: 13, Type: discord.GroupDM, LastMessageID: 40, Name: "Book club"},
		{ID: 14, Type: discord.GuildText, Name: "server-only"},
	}
	b.writeDMList(channels)
	want := "guild\tdm\tDirect Messages\nbegin\tdm\nchannel\tdm\t12\tsam, jo\t\nchannel\tdm\t13\tBook club\t\nchannel\tdm\t11\tSam\t\nend\tdm\t3\n"
	if out.String() != want {
		t.Fatal(out.String())
	}
	out.Reset()
	b.dmLatest = map[discord.ChannelID]discord.MessageID{11: 95}
	b.writeDMList(channels)
	if !strings.HasPrefix(out.String(), "guild\tdm\tDirect Messages\nbegin\tdm\nchannel\tdm\t11\tSam") {
		t.Fatal(out.String())
	}
}
