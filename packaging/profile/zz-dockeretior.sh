# Dockeretior resident SSH supervisor (Borland SideKick / Norton Commander mode)
# Se activa automáticamente solo en sesiones SSH interactivas.
# Para desactivarlo en tu usuario: dockeretior --ssh-disable (o export DOCKERETIOR_DISABLE=1).

if [ -z "${DOCKERETIOR_ACTIVE:-}" ] && [ -z "${DOCKERETIOR_DISABLE:-}" ] && [ ! -f "${HOME:-}/.dockeretior_disabled" ]; then
    case "$-" in
        *i*)
            if [ -n "${SSH_TTY:-}${SSH_CONNECTION:-}" ] && [ -t 0 ] && [ -t 1 ] && [ "${TERM:-dumb}" != "dumb" ]; then
                if [ -x /usr/bin/dockeretior ] && /usr/bin/dockeretior --version >/dev/null 2>&1; then
                    exec /usr/bin/dockeretior --supervisor --login-shell
                fi
            fi
            ;;
    esac
fi
