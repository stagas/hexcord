hexchat_gtk_sources = [
  'ascii.c',
  'banlist.c',
  'chanlist.c',
  'chanview.c',
  'custom-list.c',
  'dccgui.c',
  'discord.c',
  'editlist.c',
  'fe-gtk.c',
  'fkeys.c',
  'gtkutil.c',
  'ignoregui.c',
  'joind.c',
  'menu.c',
  'maingui.c',
  'notifygui.c',
  'palette.c',
  'pixmaps.c',
  'plugin-tray.c',
  'plugin-notification.c',
  'rawlog.c',
  'servlistgui.c',
  'setup.c',
  'sexy-spell-entry.c',
  'textgui.c',
  'urlgrab.c',
  'userlistgui.c',
  'xtext.c'
]

gtk_dep = dependency('gtk+-2.0', version: '>= 2.24.0')
hexchat_gtk_deps = [
  hexchat_common_dep,
  libgmodule_dep, # used by libsexy
  gtk_dep
]

if gtk_dep.get_pkgconfig_variable('target') == 'x11'
  hexchat_gtk_deps += dependency('x11')
endif

hexchat_gtk_cflags = []

hexchat_gtk_ldflags = []

if host_machine.system() == 'windows'
  hexchat_gtk_ldflags += '-ladvapi32'
  hexchat_gtk_sources += 'notifications/notification-windows.c'

  # TODO: mingw doesn't have these headers or libs
  # add_languages('cpp')
  # shared_module('hcnotifications-winrt',
  #  sources: 'notifications/notification-winrt.cpp'
  #)

else
  hexchat_gtk_deps += dependency('libsecret-1')
  hexchat_gtk_sources += 'notifications/notification-freedesktop.c'
endif

iso_codes = dependency('iso-codes', required: false)
if iso_codes.found()
  hexchat_gtk_sources += 'sexy-iso-codes.c'
  iso_codes_prefix = iso_codes.get_pkgconfig_variable('prefix')
  hexchat_gtk_cflags += '-DISO_CODES_PREFIX="@0@"'.format(iso_codes_prefix)
  hexchat_gtk_cflags += '-DISO_CODES_LOCALEDIR="@0@"'.format(
                        join_paths(iso_codes_prefix, 'share/locale'))
endif

if get_option('plugin')
  hexchat_gtk_sources += 'plugingui.c'
endif

resources = gnome.compile_resources('resources',
  '../../data/hexchat.gresource.xml',
  source_dir: '../../data', # TODO: Fix upstream
  c_name: 'hexchat',
  extra_args: ['--manual-register']
)

if host_machine.system() == 'windows'
  hexchat_gtk_ldflags += '-Wl,-e,mainCRTStartup'
endif

go = find_program('go', native: true)
python = import('python').find_installation()
helper_name = 'hexcord-discord'
if host_machine.system() == 'windows'
  helper_name += '.exe'
endif
discord_helper = custom_target('discord-helper',
  input: files('../../discord/build.py', '../../discord/main.go',
               '../../discord/client.go', '../../discord/tree.go',
               '../../discord/go.mod', '../../discord/go.sum'),
  output: helper_name,
  command: [python, '@INPUT0@', go, host_machine.system(), host_machine.cpu_family(), '@OUTPUT@'],
  build_by_default: true,
  install: true,
  install_dir: get_option('bindir'),
  install_mode: 'rwxr-xr-x'
)

hexcord = executable('hexcord',
  link_depends: discord_helper,
  sources:  resources + hexchat_gtk_sources,
  dependencies: hexchat_gtk_deps,
  c_args: hexchat_gtk_cflags,
  link_args: hexchat_gtk_ldflags,
  pie: true,
  install: true,
  gui_app: true,
)

test('Discord transport', go, args: ['test', '-mod=readonly', './...'],
     workdir: join_paths(meson.project_source_root(), 'discord'), timeout: 120)

if host_machine.system() == 'linux' and not meson.is_cross_build()
  xvfb = find_program('xvfb-run', required: false)
  xdotool = find_program('xdotool', required: false)
  xauth = find_program('xauth', required: false)
  if xvfb.found() and xdotool.found() and xauth.found()
    test('IRC and Discord GTK smoke test', xvfb,
      args: ['-a', '-s', '-screen 0 1000x660x24', python.full_path(),
             files('../../tests/smoke.py'), hexcord], timeout: 45)
  endif
endif
