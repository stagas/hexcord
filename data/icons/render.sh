#!/bin/sh
# Render the application and tray assets from the shared vector artwork.
set -eu
cd "$(dirname "$0")"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
render() {
  sed '/<\/svg>/d' hexchat.svg > "$tmp/$1.svg"
  cat >> "$tmp/$1.svg"
  echo '</svg>' >> "$tmp/$1.svg"
  gdk-pixbuf-thumbnailer -s 48 "$tmp/$1.svg" "$1.png"
}
render hexchat </dev/null
render tray_highlight <<'SVG'
<g fill="#FF486D" stroke="white" stroke-width="3">
  <path d="M22 14 C20 1 44 1 42 14 L37 41 Q32 45 27 41 Z"/>
  <circle cx="32" cy="52" r="7"/>
</g>
SVG
render tray_message <<'SVG'
<g fill="#FF72C8" stroke="white" stroke-width="3" stroke-linejoin="round">
  <rect x="11" y="17" width="42" height="30" rx="4"/>
  <path d="M12 20 L32 34 L52 20" fill="none"/>
</g>
SVG
render tray_fileoffer <<'SVG'
<path d="M24 13 H40 V32 H54 L32 55 L10 32 H24 Z" fill="#23CF86" stroke="white" stroke-width="3" stroke-linejoin="round"/>
SVG
set --
for size in 10 16 24 32 40 48 64 128 256; do
  gdk-pixbuf-thumbnailer -s "$size" hexchat.svg "$tmp/$size.png"
  set -- "$@" "$tmp/$size.png"
done
convert "$@" hexchat.ico
