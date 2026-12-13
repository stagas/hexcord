// Compiled only into the isolated smoke-test copy of the Discord helper.
// The installed build has no endpoint overrides or test credentials.
package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"

	"github.com/ayn2op/arikawa/v3/api"
	"github.com/gorilla/websocket"
)

// Require the same raw value at IDENTIFY and on REST requests.
const fixtureToken = "hexcord.test.token"

var moveChannel = make(chan struct{}, 1)
var reorderGuilds = make(chan struct{}, 1)

func gatewayFixture(w http.ResponseWriter, r *http.Request) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	conn.WriteMessage(websocket.TextMessage, []byte(`{"op":10,"d":{"heartbeat_interval":45000}}`))
	var identify struct {
		Op int
		D  struct{ Token string }
	}
	if conn.ReadJSON(&identify) != nil || identify.Op != 2 || identify.D.Token != fixtureToken {
		return
	}
	conn.WriteMessage(websocket.TextMessage, []byte(`{"op":0,"s":1,"t":"READY","d":{
		"v":9,"session_id":"local","user":{"id":"99","username":"tester"},
		"users":[{"id":"98","username":"mary","global_name":"Mary"},{"id":"97","username":"alex","global_name":"Alex"}],
		"private_channels":[
			{"id":"41","type":1,"last_message_id":"101","recipient_ids":["98"]},
			{"id":"42","type":3,"name":"Weekend plans","last_message_id":"119","recipient_ids":["97","98"]}],
		"user_settings":{"guild_positions":["12","11"],"guild_folders":[{"id":null,"guild_ids":["12"]}]},
		"guilds":[
			{"id":"12","name":"Elm Club","roles":[{"id":"12","permissions":"1024"}],
			 "channels":[{"id":"23","type":0,"name":"general"}]},
			{"id":"11","name":"Maple Club","roles":[{"id":"11","permissions":"1024"}],
			 "channels":[{"id":"31","type":4,"name":"Club"},{"id":"21","parent_id":"31","type":0,"name":"general","topic":"Welcome to Maple"},{"id":"22","parent_id":"31","type":0,"name":"newcomers","position":1},
				{"id":"32","type":4,"name":"Community","position":1},{"id":"24","parent_id":"32","type":0,"name":"events"}]}],
		"merged_members":[[{"user_id":"99","roles":[]}],[{"user_id":"99","roles":[]}]]}}`))
	conn.WriteMessage(websocket.TextMessage, []byte(`{"op":0,"s":2,"t":"READY_SUPPLEMENTAL","d":{}}`))
	for {
		var req struct {
			D struct {
				Subscriptions map[string]struct{ Channels map[string][][2]int }
			}
		}
		if conn.ReadJSON(&req) != nil {
			return
		}
		if len(req.D.Subscriptions["11"].Channels["21"]) != 0 {
			break
		}
	}
	conn.WriteMessage(websocket.TextMessage, []byte(`{"op":0,"s":3,"t":"GUILD_MEMBER_LIST_UPDATE","d":{
		"guild_id":"11","id":"everyone","member_count":3,"online_count":2,
		"groups":[{"id":"online","count":2},{"id":"offline","count":1}],
		"ops":[{"op":"SYNC","range":[0,99],"items":[
			{"group":{"id":"online","count":2}},
			{"member":{"user":{"id":"98","username":"mary"},"nick":"Mary","presence":{"status":"online"}}},
			{"member":{"user":{"id":"99","username":"tester"},"presence":{"status":"online"}}},
			{"group":{"id":"offline","count":1}},
			{"member":{"user":{"id":"97","username":"alex","global_name":"Alex"},"presence":{"status":"offline"}}}
		]}]}}`))
	// Move the active chat to Club. Community should disappear when empty.
	<-moveChannel
	conn.WriteMessage(websocket.TextMessage, []byte(`{"op":0,"s":4,"t":"CHANNEL_UPDATE","d":{
		"guild_id":"11","id":"24","parent_id":"31","type":0,"name":"meetups","position":2}}`))
	// Clearing just the folders restores Elm's saved position at the top.
	<-reorderGuilds
	conn.WriteMessage(websocket.TextMessage, []byte(`{"op":0,"s":5,"t":"USER_SETTINGS_UPDATE","d":{"guild_folders":[]}}`))
	conn.WriteMessage(websocket.TextMessage, []byte(`{"op":0,"s":6,"t":"MESSAGE_CREATE","d":{
		"id":"125","channel_id":"42","author":{"id":"97","username":"alex"},"content":"See you there!"}}`))
	conn.WriteMessage(websocket.TextMessage, []byte(`{"op":0,"s":7,"t":"CHANNEL_UPDATE","d":{
		"guild_id":"12","id":"23","type":0,"name":"townhall"}}`))
	for {
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
	}
}

func init() {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if websocket.IsWebSocketUpgrade(r) {
			gatewayFixture(w, r)
			return
		}
		if r.Header.Get("Authorization") != fixtureToken {
			w.WriteHeader(401)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/channels/41/messages", "/channels/42/messages", "/channels/21/messages", "/channels/22/messages", "/channels/23/messages", "/channels/24/messages":
			id := r.URL.Path[10:12]
			f, err := os.OpenFile("events", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
			if err != nil {
				panic(err)
			}
			defer f.Close()
			if r.Method == "POST" {
				var req struct{ Content string }
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					panic(err)
				}
				fmt.Fprintf(f, "send\t%s\t%s\n", id, req.Content)
				if id == "24" && req.Content == "move" {
					moveChannel <- struct{}{}
				}
				fmt.Fprintf(w, `{"id":"122","channel_id":"%s","author":{"username":"tester"},"timestamp":"2026-01-10T12:15:18Z","content":%q}`, id, req.Content)
			} else {
				fmt.Fprintf(f, "open\t%s\n", id)
				if id == "23" {
					reorderGuilds <- struct{}{}
				}
				fmt.Fprintf(w, `[{"id":"121","channel_id":"%s","author":{"username":"Mary"},"timestamp":"2026-01-10T12:14:32Z","content":"Hello there"}]`, id)
			}
		default:
			w.WriteHeader(404)
		}
	}))
	gatewayURL = "ws" + strings.TrimPrefix(server.URL, "http")
	api.EndpointMe = server.URL + "/users/@me"
	api.EndpointGuilds = server.URL + "/guilds/"
	api.EndpointChannels = server.URL + "/channels/"
}
