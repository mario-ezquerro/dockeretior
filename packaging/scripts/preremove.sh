#!/bin/sh
set -e

if [ "${1:-0}" = "0" ] || [ "$1" = "remove" ]; then
    if [ -d /run/systemd/system ] && command -v systemctl >/dev/null 2>&1; then
        systemctl --no-reload disable --now dockeretior.service >/dev/null 2>&1 || true
    fi
fi
