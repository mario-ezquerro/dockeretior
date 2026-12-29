#!/bin/sh
set -e

if [ -d /run/systemd/system ] && command -v systemctl >/dev/null 2>&1; then
    systemctl daemon-reload >/dev/null 2>&1 || true
    if [ "$1" = "upgrade" ] || [ "${1:-0}" -ge 2 ] 2>/dev/null; then
        systemctl try-restart dockeretior.service >/dev/null 2>&1 || true
    fi
fi

echo "Dockeretior instalado correctamente (alias: dockereitor)."
echo "  • Residente automático en SSH: /etc/profile.d/zz-dockeretior.sh"
echo "    Reconecta por SSH y pulsa Ctrl+\\ o F12 (o Ctrl+Alt+Espacio) para abrir el menú."
echo "    Para desactivar en tu usuario: dockeretior --ssh-disable"
echo "  • Para activar Basic Auth estilo node_exporter en /etc/dockeretior.conf (0600):"
echo "    sudo dockeretior --daemon-ctl set-auth prometheus"
echo "  • Para activar el daemon OpenTelemetry (:8080/metrics):"
echo "    sudo systemctl enable --now dockeretior.service"
echo "  • Para abrir el panel directo o el editor Notepad:"
echo "    dockeretior --tui   |   dockeretior --notepad [archivo]"
