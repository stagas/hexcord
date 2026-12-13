// Adapted from Discordo internal/gateway, internal/http/client_std.go and
// internal/ui/chat/model.go, © 2025-present ayn2op. GPL-3.0, see LICENSE.
package main

import (
	"net/http"
	"net/http/cookiejar"
	"runtime"
	"time"

	"github.com/ayn2op/arikawa/v3/api"
	"github.com/ayn2op/arikawa/v3/gateway"
	"github.com/ayn2op/arikawa/v3/session"
	"github.com/ayn2op/arikawa/v3/state"
	"github.com/ayn2op/arikawa/v3/state/store/defaultstore"
	"github.com/ayn2op/arikawa/v3/utils/handler"
	"github.com/ayn2op/arikawa/v3/utils/httputil"
	"github.com/ayn2op/arikawa/v3/utils/httputil/httpdriver"
	"github.com/ayn2op/arikawa/v3/utils/ws"
	"github.com/ayn2op/ningen/v3"
	"github.com/gorilla/websocket"
)

var gatewayURL = "wss://gateway.discord.gg"

const userAgent = "HexCord/2.16.2 (Discordo; Arikawa)"

func newClient(token string) *api.Client {
	jar, _ := cookiejar.New(nil)
	stdClient := http.Client{Jar: jar, Timeout: 25 * time.Second}
	httpClient := httputil.NewClientWithDriver(httpdriver.WrapClient(stdClient))
	client := api.NewCustomClient(token, httpClient)
	client.UserAgent = userAgent
	return client
}

func newState(client *api.Client, url string) *ningen.State {
	id := gateway.NewIdentifier(gateway.IdentifyCommand{
		Token: client.Token,
		Properties: gateway.IdentifyProperties{
			gateway.IdentifyOS:      runtime.GOOS,
			gateway.IdentifyDevice:  "HexCord",
			gateway.IdentifyBrowser: "HexCord",
		},
		Capabilities: gateway.LazyUserNotes |
			gateway.VersionedReadStates |
			gateway.VersionedUserGuildSetttings |
			gateway.DedupeUserObjects |
			gateway.PrioritizedReadyPayload |
			gateway.MultipleGuildExperimentPopulations |
			gateway.NonChannelReadStates |
			gateway.AuthTokenRefresh |
			gateway.DebounceMessageReactions,
	})
	codec := ws.NewCodec(gateway.NewOpUnmarshalers(id.Capabilities))
	codec.Headers.Set("Origin", api.BaseEndpoint)
	codec.Headers.Set("User-Agent", userAgent)
	dialer := *websocket.DefaultDialer
	dialer.EnableCompression = true
	conn := ws.NewConnWithDialer(codec, dialer)
	socket := ws.NewCustomWebsocket(conn, gateway.AddGatewayParams(url))
	gw := gateway.FromWebsocketGateway(ws.NewGateway(socket, &gateway.DefaultGatewayOpts), gateway.State{Identifier: id})
	s := session.NewWithGateway(gw, handler.New())
	s.Client = client
	return ningen.FromState(state.NewFromSession(s, defaultstore.New()))
}
