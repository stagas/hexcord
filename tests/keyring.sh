#!/bin/sh
# Run only against a private D-Bus and temporary GNOME Keyring.
set -eu
sandbox=$(mktemp -d)
trap 'rm -rf "$sandbox"' EXIT
env -i HOME="$sandbox" XDG_RUNTIME_DIR="$sandbox" PATH="$PATH" LANG=C.UTF-8 \
    GOPATH="$(go env GOPATH)" GOCACHE="$(go env GOCACHE)" HEXC_TEST_KEYRING=1 \
    dbus-run-session -- sh -ec '
    printf "dummy" | gnome-keyring-daemon --unlock --components=secrets
    xvfb-run -a -s "-screen 0 1000x660x24" python3 tests/smoke.py "$1"
' sh "$1"
