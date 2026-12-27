#!/bin/sh
set -e

if [ -d /run/systemd/system ] && command -v systemctl >/dev/null 2>&1; then
    systemctl daemon-reload >/dev/null 2>&1 || true
    if [ "$1" = "upgrade" ] || [ "${1:-0}" -ge 2 ] 2>/dev/null; then
        systemctl try-restart dockeretior.service >/dev/null 2>&1 || true
    else
        echo "Dockeretior instalado. Para activar el daemon OpenTelemetry (:8080/metrics):"
        echo "  sudo systemctl enable --now dockeretior.service"
        echo "O desde la TUI: ejecuta 'dockeretior' (o 'dockereitor') -> Daemon OpenTelemetry."
    fi
fi
