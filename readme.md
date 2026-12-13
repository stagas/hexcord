# HexCord

HexCord brings IRC and Discord into HexChat's GTK window. Each IRC network has its own branch. The **Discord** branch groups servers, their categories, and channels in one tree.

## Running on Linux

Open **HexCord** in the application launcher, or run `hexcord`. To start without automatically connecting to IRC or Discord, use `hexcord --no-auto`.

* **IRC** — Open **HexCord → Network List** with Ctrl+S. Connect to one network, then repeat for each additional network. Saved auto-connect and favorite channel settings apply on startup.
* **Discord** — Choose **HexCord → Discord…** or **Discord…** in the Network List. Paste the raw account token or the full `Authorization: <token>` line into the masked field. Like Discordo, HexCord uses the same token for the HTTP `Authorization` header and the gateway login. Only include the `Bearer ` prefix for OAuth2. Use the same dialog to disconnect or change accounts.

Connecting switches to Tree view. Expand **Discord → ◆ Server → Category** and select a channel. Uncategorized channels appear directly under the server. Click a category to toggle it without opening a new chat. Right-click **Discord** and choose **Collapse All** to fold every Discord server and category while leaving IRC branches alone. Expand **Discord** again to see just the server list.

Account logins use Discordo's server ordering. HexCord lists standalone servers in their saved positions, then walks Discord's folder list in order, keeping the servers from each folder together. All servers remain directly under **Discord**. Servers missing from the saved list appear at the end. When Discord sends updated positions or folders, the tree reorders in place. OAuth2 logins use the membership order returned by the REST API.

Expand **Discord → Direct Messages** above the servers to see existing one-to-one and group conversations in recent activity order. Select a conversation to load its history and participants, then use the usual chat input to reply. Sending or receiving a DM moves the conversation to the top. Starting a new DM with someone outside the list is not yet supported. DMs require an account login.

On an account login, the right-hand panel shows the members Discord makes visible for the selected channel. It uses server nicknames, then display names, then usernames. Hover over a name for the username. Use the arrows below the list to browse additional pages. Discord can omit offline members, especially in large servers. The OAuth2 membership list does not include this gateway feature.

The topic bar shows the channel topic. The last 50 messages load when you select a channel. HexCord uses Discord IDs to route messages, including when names repeat or a channel moves between categories.

| Authorization value | Access |
| --- | --- |
| `<account token>` | Uses Discordo's gateway session and permission checks to show visible channels, fetch history and receive live messages in opened channels. Discord [prohibits user-account automation](https://support.discord.com/hc/en-us/articles/115002192352-Automated-User-Accounts-Self-Bots) and may terminate accounts. |
| `Bearer <OAuth2 token>` | Lists memberships with the [guilds scope](https://docs.discord.com/developers/topics/oauth2). This scope alone does not grant channel or message access. HexCord requests channels over REST and reports denied access in the server pane. |

Check **Remember key and connect on startup** when signing in to save the key after a successful login. HexCord stores it in the desktop password store (Secret Service on Linux, Credential Manager on Windows) for this profile. Only the `discord_auto` preference goes in the settings file. **Disconnect** ends the current session. **Forget Key** deletes the saved key and disables automatic login. The token passes to the helper through a private stdin pipe. Keep tokens out of chat and screenshots.

Discord supports one account at a time and basic text chat. The tree shows voice and forum channels and available threads. Voice calls, uploads, edits, and reactions are outside this version. Use an IRC tab for IRC commands. Type `//` to send a literal leading slash.

## First launch and data

HexCord creates `$XDG_CONFIG_HOME/hexcord` (usually `~/.config/hexcord`). On first launch it checks the native HexChat directory, the Flatpak profile at `~/.var/app/io.github.Hexchat/config/hexchat`, and the Snap profile. A profile containing both `hexchat.conf` and `servlist.conf` takes priority, with modification time breaking ties.

It copies settings, saved IRC credentials, network definitions, logs, scrollback, certificates, sounds and icons. Large logs can take a little time to copy. The copy is private and independent. Existing HexCord directories and explicit `--cfgdir PATH` profiles skip migration. The importer skips symlinks, downloads, addons and `startup.txt`. Network-specific connect commands in `servlist.conf` remain in effect. Use `hexcord --configdir` to check the location.

## Building

Use Meson 0.60 or newer, Ninja, a C compiler, pkg-config, Python 3, gettext, GTK 2.24, GLib/GIO 2.44 or newer, OpenSSL and Go 1.27. The Go module pins the toolchain and dependency versions. An older Go installation with automatic toolchain selection can download the requested version.

On Ubuntu, the main development packages are `build-essential pkg-config meson ninja-build libglib2.0-dev libgtk2.0-dev libsecret-1-dev libssl-dev gettext`. For the GUI smoke test install `xvfb xauth xdotool`. Add `desktop-file-utils` for launcher validation.

```sh
meson setup build --prefix="$HOME/.local"
meson compile -C build
env -i HOME="$HOME" PATH="$PATH" LANG=C.UTF-8 meson test -C build --print-errorlogs
meson install -C build
```

To run from the build directory, launch `./build/src/fe-gtk/hexcord`. Keep `hexcord-discord` next to it. The two processes communicate over pipes. Each guild uses a HexChat server context with no IRC socket. Discord history stays in the GUI for the session. The default build keeps TLS, plugin support, checksum and FiSH enabled. Scripting plugins and the shared HexChat D-Bus service are disabled by default.

Meson includes inherited environment variables in its test logs. The Linux command above limits the environment to the entries needed for testing.

The Linux GUI test uses a temporary home, two loopback IRC servers and a simulated Discord gateway and HTTP service. It checks that both services receive the same raw token. Go tests also exercise permissions, server ordering and message delivery. For race detection run `cd discord && go test -race ./...`. These tests use no live credentials. Run `sh tests/keyring.sh build/src/fe-gtk/hexcord` for the optional automatic login test with a private D-Bus session and temporary GNOME Keyring.

## Windows preparation

Use the Meson build in an MSYS2 MINGW64 shell. The [Windows workflow](.github/workflows/msys-build.yml) lists the dependencies and commands. The targets are `hexcord.exe` and `hexcord-discord.exe` in the same directory. The regular profile is `%APPDATA%\\HexCord` with import from `%APPDATA%\\HexChat`. The upstream Visual Studio installer under `win32/` still targets HexChat. Windows GTK execution and packaging remain to be verified.

To cross-compile the standalone helper on Linux, run the following from the project root after creating the build directory.

```sh
python3 discord/build.py "$(command -v go)" windows x86_64 build/hexcord-discord.exe
```

## Source and licenses

* The IRC client and GTK UI derive from [HexChat b544ac3](https://github.com/hexchat/hexchat/tree/b544ac3350e85d4cc41fe3414cbdb82d75ce5d7a). See [COPYING](COPYING) and [upstream credits and OpenSSL exception](docs/hexchat-upstream.md).
* The standalone Go helper adapts the gateway, standard HTTP client, session setup, guild ordering and channel logic from [Discordo 976d758](https://github.com/ayn2op/discordo/tree/976d7584f1a9db706c4304eba0d2b1782ffc4450), copyright 2025–present ayn2op. See [GPL version 3](discord/LICENSE) and [Go dependencies](discord/go.mod).
