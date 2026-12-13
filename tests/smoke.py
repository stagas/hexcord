"""Run under xvfb-run. Uses two IRC sockets and Discord WebSocket and HTTP fixtures on loopback."""
import os
from pathlib import Path
import shutil
import socketserver
import subprocess
import sys
import tempfile
import threading
import time


class IRC(socketserver.StreamRequestHandler):
    def handle(self):
        def send(s):
            self.wfile.write((s + '\r\n').encode())
        name = self.server.network
        for line in self.rfile:
            msg = line.strip().decode()
            self.server.received.append(msg)
            if msg.startswith('CAP LS'):
                send(f':{name}.test CAP * LS :')
            if msg.startswith('NICK '):
                nick = msg[5:]
            if msg.startswith('USER '):
                send(f':{name}.test 001 {nick} :Welcome to {name}')
                send(f':{name}.test 005 {nick} NETWORK={name} :are supported')
                send(f':{name}.test 376 {nick} :End of MOTD')
            if msg.startswith('JOIN '):
                channel = msg.split()[1]
                send(f':{nick}!test@localhost JOIN :{channel}')
                send(f':{name}.test 353 {nick} = {channel} :{nick} friend')
                send(f':{name}.test 366 {nick} {channel} :End of names')
                send(f':friend!irc@localhost PRIVMSG {channel} :Hello from {name}')
                self.server.joined.set()
            if msg.startswith('PING '):
                send(f':{name}.test PONG {name}.test :{msg[5:]}')


def start_server(name):
    s = socketserver.ThreadingTCPServer(('127.0.0.1', 0), IRC)
    s.daemon_threads = True
    s.network = name
    s.joined = threading.Event()
    s.received = []
    threading.Thread(target=s.serve_forever, daemon=True).start()
    return s


def xdo(*args):
    return subprocess.check_output(['xdotool', *map(str, args)], text=True).strip()


def wait_until(check):
    for _ in range(100):
        if check():
            return
        time.sleep(0.08)
    raise AssertionError('timed out waiting for GTK or helper')


def title():
    return xdo('getwindowfocus', 'getwindowname')


def click(x, y):
    xdo('mousemove', x, y, 'click', '1')
    time.sleep(0.15)


def open_login():
    xdo('key', 'alt+x', 'Home', 'Down', 'Return')
    time.sleep(.25)
    xdo('search', '--onlyvisible', '--name', '^Discord — HexCord$', 'windowfocus')
    time.sleep(.1)


def smoke(root, exe):
    # A full Flatpak profile must win over a theme-only native directory.
    config = root / 'config'
    theme = config / 'hexchat'
    theme.mkdir(parents=True)
    (theme / 'colors.conf').write_text('# unused theme')
    src = root / '.var/app/io.github.Hexchat/config/hexchat'
    for folder in ('scrollback', 'logs', 'addons'):
        (src / folder).mkdir(parents=True)
        (src / folder / 'example').write_text('fixture')
    (src / 'startup.txt').write_text('quit\n')
    (src / 'link.conf').symlink_to(src / 'startup.txt')
    settings = """version = 2.16.2
gui_slist_skip = 1
gui_tab_layout = 0
gui_tab_trunc = 10
gui_tab_pos = 6
gui_tab_chans = 1
gui_tab_server = 1
gui_pane_left_size = 246
gui_win_width = 1000
gui_win_height = 660
gui_tray = 0
gui_quit_dialog = 0
irc_nick1 = fixture
irc_user_name = fixture
"""
    (src / 'hexchat.conf').write_text(settings)
    servers = [start_server(n) for n in ('Programming', 'Birch')]
    networks = 'v=2.16.2\n\n' + ''.join(
        f'N={s.network}\nF=10\nD=0\nS=127.0.0.1/{s.server_address[1]}\nJ=#{s.network.lower()}\n\n'
        for s in servers)
    (src / 'servlist.conf').write_text(networks)
    env = dict(os.environ, HOME=str(root), XDG_CONFIG_HOME=str(config),
               G_DEBUG='fatal-criticals', LC_ALL='C.UTF-8')
    binary = root / 'hexcord'
    shutil.copy2(exe, binary)
    helper = root / 'hexcord-discord'
    module = Path(__file__).resolve().parents[1] / 'discord'
    shutil.copytree(module, root / 'discord')
    shutil.copy2(Path(__file__).with_name('fixture.go'), root / 'discord')
    subprocess.run(['go', 'build', '-mod=readonly', '-o', helper, '.'],
                   cwd=root / 'discord', env=dict(os.environ, CGO_ENABLED='0'), check=True)
    log = root / 'events'
    dest = config / 'hexcord'
    subprocess.run([binary, '-v'], env=env, check=True)
    assert not dest.exists()
    p = subprocess.Popen([binary, '-n'], env=env, cwd=root)
    try:
        for s in servers:
            assert s.joined.wait(10), s.received
            assert 'NICK fixture' in s.received and any(
                msg.startswith('JOIN #' + s.network.lower()) for msg in s.received)
        assert (dest/'servlist.conf').read_text() == networks
        assert (dest/'hexchat.conf').read_text() == settings
        assert (dest/'logs/example').read_text() == (dest/'scrollback/example').read_text() == 'fixture'
        assert (dest/'servlist.conf').stat().st_mode & 0o077 == 0
        for forbidden in ('addons/example','link.conf','startup.txt','colors.conf'):
            assert not (dest / forbidden).exists()
        time.sleep(.45)
        xdo('search','--onlyvisible','--name','HexCord$', 'windowfocus')
        open_login()
        if os.getenv('HEXC_TEST_KEYRING'):
            xdo('key', 'alt+r')
            xdo('key', 'shift+Tab')
        xdo('type', 'Authorization: hexcord.test.token')
        xdo('key','Return')
        time.sleep(.55)
        xdo('search','--onlyvisible','--name','HexCord$', 'windowfocus')
        # No WM. Fixed GTK2 defaults in the isolated display. Four IRC
        # rows, Discord, Direct Messages, Maple Club, then two independent category headers.
        click(26, 161)
        click(110, 184)
        wait_until(lambda: 'Weekend plans' in title() and 'Direct Messages' in title())
        wait_until(lambda: log.exists() and 'open\t42' in log.read_text())
        click(110, 207)
        wait_until(lambda: 'Mary' in title() and 'Direct Messages' in title())
        xdo('type', 'Private hello')
        xdo('key', 'Return')
        wait_until(lambda: 'send\t41\tPrivate hello' in log.read_text())
        time.sleep(.2)
        click(110, 207)
        wait_until(lambda: 'Weekend plans' in title())
        click(26, 161)
        # READY lists Elm first. Discordo puts the standalone Maple
        # ahead of Elm, which belongs to a singleton folder.
        click(28, 184)
        click(100, 207)
        click(100, 276)
        click(110, 230)
        wait_until(lambda: 'Maple Club' in title() and '#general' in title())
        xdo('type','Hello from HexCord')
        xdo('key','Return')
        wait_until(lambda: log.exists() and 'send\t21\tHello from HexCord' in log.read_text())
        if os.getenv('HEXC_DEMO'):
            time.sleep(.35)
            subprocess.run(['import','-window','root',os.environ['HEXC_DEMO']],check=True)
        # Collapse All is local to Discord. Reopen just the root, where
        # the two servers must now be adjacent; reopening Maple shows
        # only its two categories. The four IRC rows stay expanded.
        click(26, 322)
        xdo('mousemove', 78, 138, 'click', '3')
        time.sleep(.2)
        if os.getenv('HEXC_DEMO'):
            menu_image = Path(os.environ['HEXC_DEMO']).with_name('collapse-menu.png')
            subprocess.run(['import','-window','root',str(menu_image)],check=True)
        xdo('key', 'Home', 'Return')
        time.sleep(.25)
        click(10, 138)
        click(100, 207)
        wait_until(lambda: 'Elm Club' in title() and '#general' not in title())
        click(26, 184)
        click(100, 230)
        click(110, 253)
        wait_until(lambda: '#events' in title())
        click(100, 207)
        click(110, 230)
        wait_until(lambda: '#general' in title() and 'Maple Club' in title())
        # Headers don't consume keyboard shortcuts.
        xdo('key','ctrl+Page_Down')
        wait_until(lambda: '#newcomers' in title())
        xdo('key','ctrl+Page_Down')
        wait_until(lambda: 'Maple Club' in title() and '#events' in title())
        wait_until(lambda: 'open\t24' in log.read_text())
        xdo('type', 'move')
        xdo('key', 'Return')
        wait_until(lambda: '#meetups' in title())
        xdo('type', 'after move')
        xdo('key', 'Return')
        wait_until(lambda: 'send\t24\tafter move' in log.read_text())
        # Switch to IRC and close all three levels. Alt+9 must expand
        # them again without opening a second copy of the moved channel.
        click(85, 69)
        click(100, 207)
        click(26, 184)
        click(10, 138)
        xdo('key', 'alt+9', 'ctrl+Page_Down', 'ctrl+Page_Down', 'ctrl+Page_Down')
        wait_until(lambda: '#meetups' in title())
        assert log.read_text().count('open\t24\n') == 1
        click(26, 299)
        click(110, 322)
        # Opening Elm triggers a settings change and a channel rename.
        # The selected chat follows its server to the top without reloading.
        wait_until(lambda: 'Elm Club' in title() and '#townhall' in title())
        click(110, 184)
        wait_until(lambda: 'Elm Club' in title() and '#' not in title())
        click(110, 207)
        wait_until(lambda: 'Elm Club' in title() and '#townhall' in title())
        assert log.read_text().count('open\t23\n') == 1
        click(110, 276)
        wait_until(lambda: 'Maple Club' in title() and '#general' in title())
        # A live group DM while browsing a server moves that chat to the top.
        click(26, 161)
        click(110, 184)
        wait_until(lambda: 'Weekend plans' in title())
        assert log.read_text().count('open\t42\n') == 1
        if os.getenv('HEXC_DEMO'):
            image = Path(os.environ['HEXC_DEMO']).with_name('dm-list.png')
            subprocess.run(['import','-window','root',str(image)],check=True)
        for s in servers:
            assert all('Hello from HexCord' not in line and 'Private hello' not in line for line in s.received)
        open_login()
        xdo('key','alt+d')
        time.sleep(.4)
        xdo('search','--onlyvisible','--name','HexCord$', 'windowfocus')
        # The root spans several server objects. Closing it must offer
        # one confirmation and preserve the independent IRC connections.
        open_login()
        xdo('type', 'hexcord.test.token')
        xdo('key', 'Return')
        time.sleep(.65)
        xdo('search','--onlyvisible','--name','^Discord — HexCord$', 'windowfocus')
        xdo('mousemove', 78, 138, 'click', '3')
        time.sleep(.2)
        xdo('key', 'Home', 'Down', 'Return')
        time.sleep(.3)
        xdo('search', '--onlyvisible', '--name', '^Disconnect from Discord$', 'windowfocus')
        xdo('key', 'alt+o')
        time.sleep(.35)
        xdo('search','--onlyvisible','--name','HexCord$', 'windowfocus')
        assert 'Discord' not in title()
        click(85, 69)
        xdo('type','still on IRC')
        xdo('key','Return')
        wait_until(lambda: any(any('PRIVMSG #' in x and 'still on IRC' in x for x in s.received) for s in servers))
        xdo('key','ctrl+q')
        assert p.wait(8)==0
        assert (src/'hexchat.conf').read_text()==settings
        assert (src/'servlist.conf').read_text()==networks
        assert all(b'hexcord.test.token' not in file.read_bytes() for file in dest.rglob('*') if file.is_file())
        assert 'gui_tab_layout = 2' in (dest/'hexchat.conf').read_text()
        # A second launch must keep local edits.
        (src/'hexchat.conf').write_text('gui_slist_skip = 0\n')
        p = subprocess.Popen([binary,'-a','-n'],env=env,cwd=root)
        time.sleep(.6)
        xdo('search','--onlyvisible','--name','^HexCord$', 'windowfocus','key','ctrl+q')
        assert p.wait(8)==0 and 'gui_tab_layout = 2' in (dest/'hexchat.conf').read_text()
        if os.getenv('HEXC_TEST_KEYRING'):
            assert 'discord_auto = 1' in (dest/'hexchat.conf').read_text()
            (dest/'servlist.conf').write_text(networks.replace('F=10', 'F=2'))
            p = subprocess.Popen([binary, '-n'], env=env, cwd=root)
            time.sleep(1.3)
            xdo('search','--onlyvisible','--name','^Discord — HexCord$', 'windowfocus')
            xdo("key", "alt+6")
            wait_until(lambda: 'Maple Club' in title())
            open_login()
            xdo('key', 'alt+f')
            wait_until(lambda: 'discord_auto = 0' in (dest/'hexchat.conf').read_text())
            xdo('search','--onlyvisible','--name','HexCord$', 'windowfocus')
            xdo('key','ctrl+q')
            assert p.wait(8) == 0
            print('Keyring save, no-auto, automatic Discord login and forget passed.')
        print('Profile import, two IRC connections, Discord server order, categories, Collapse All, channel moves, routing, disconnect and relaunch passed.')
    except Exception:
        if os.getenv('HEXC_DEMO'):
            subprocess.run(['import','-window','root',os.environ['HEXC_DEMO']])
        print('IRC fixture traffic', [s.received for s in servers])
        print('Discord fixture traffic', log.read_text() if log.exists() else 'none')
        raise
    finally:
        if p.poll() is None:
            p.terminate()
            p.wait()
        for s in servers:
            s.shutdown()
            s.server_close()


if __name__ == '__main__':
    with tempfile.TemporaryDirectory() as temp:
        smoke(Path(temp), Path(sys.argv[1]).resolve())
