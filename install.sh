#!/bin/sh
set -eu

REPO="mario-ezquerro/dockeretior"
FALLBACK_VERSION="v1.4.0"

# Guard: este instalador es EXCLUSIVO para macOS para evitar conflictos con dnf/RPM/systemd.
OS="$(uname -s)"
if [ "$OS" != "Darwin" ]; then
    echo "⚠️  AVISO: Este script (install.sh) es exclusivo para macOS (Darwin)." >&2
    echo "   Sistema detectado: $OS" >&2
    echo "   Para evitar conflictos con gestores de paquetes (dnf/RPM) o servicios systemd," >&2
    echo "   la instalación se ha detenido y no se ha modificado nada." >&2
    echo "" >&2
    echo "   En Linux (Fedora / RHEL / Rocky / AlmaLinux) usa dnf:" >&2
    echo "     sudo dnf config-manager --add-repo https://mario-ezquerro.github.io/dockeretior/rpm/dockeretior.repo" >&2
    echo "     sudo dnf install dockereitor   # o: sudo dnf install dockeretior" >&2
    echo "     sudo systemctl enable --now dockeretior.service" >&2
    echo "" >&2
    echo "   O descarga el binario Linux desde:" >&2
    echo "     https://github.com/${REPO}/releases/latest" >&2
    exit 1
fi

ARCH="$(uname -m)"
case "$ARCH" in
    arm64|aarch64)
        PLATFORM="darwin-arm64"
        ARCH_LABEL="Apple Silicon (M1/M2/M3/M4)"
        ;;
    x86_64|amd64)
        PLATFORM="darwin-amd64"
        ARCH_LABEL="macOS Intel (x86_64)"
        ;;
    *)
        echo "❌ Arquitectura macOS no soportada: $ARCH" >&2
        exit 1
        ;;
esac

if ! command -v curl >/dev/null 2>&1; then
    echo "❌ Se requiere 'curl' para descargar Dockeretior." >&2
    exit 1
fi
if ! command -v tar >/dev/null 2>&1; then
    echo "❌ Se requiere 'tar' para extraer el archivo." >&2
    exit 1
fi

VERSION="${DOCKERETIOR_VERSION:-}"
if [ -z "$VERSION" ]; then
    VERSION="$(curl -fsSL "https://api.github.com/repos/${REPO}/releases/latest" 2>/dev/null \
        | sed -n 's/.*"tag_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n 1 || true)"
fi
if [ -z "$VERSION" ]; then
    VERSION="$FALLBACK_VERSION"
fi

TARBALL="dockeretior-${PLATFORM}.tar.gz"
BASE_URL="https://github.com/${REPO}/releases/download/${VERSION}"

TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT INT TERM

echo "⚓ Instalando Dockeretior ${VERSION} para ${ARCH_LABEL} (${PLATFORM})..."
curl -fsSL "${BASE_URL}/${TARBALL}" -o "${TMP_DIR}/${TARBALL}"
curl -fsSL "${BASE_URL}/SHA256SUMS.txt" -o "${TMP_DIR}/SHA256SUMS.txt"

if command -v shasum >/dev/null 2>&1; then
    EXPECTED="$(grep "  ${TARBALL}\$" "${TMP_DIR}/SHA256SUMS.txt" | awk '{print $1}')"
    if [ -z "$EXPECTED" ]; then
        echo "❌ No se encontró el checksum de ${TARBALL} en SHA256SUMS.txt." >&2
        exit 1
    fi
    ACTUAL="$(shasum -a 256 "${TMP_DIR}/${TARBALL}" | awk '{print $1}')"
    if [ "$EXPECTED" != "$ACTUAL" ]; then
        echo "❌ Error de integridad SHA256 para ${TARBALL}." >&2
        echo "   Esperado: $EXPECTED" >&2
        echo "   Obtenido: $ACTUAL" >&2
        exit 1
    fi
    echo "✔ Checksum SHA256 verificado."
else
    echo "⚠️  'shasum' no encontrado; omitiendo verificación SHA256." >&2
fi

tar -xzf "${TMP_DIR}/${TARBALL}" -C "${TMP_DIR}"
BIN_SRC="${TMP_DIR}/dockeretior-${PLATFORM}"
if [ ! -f "$BIN_SRC" ]; then
    echo "❌ No se encontró el binario esperado (${BIN_SRC}) tras extraer." >&2
    exit 1
fi

if [ -n "${INSTALL_DIR:-}" ]; then
    TARGET_DIR="$INSTALL_DIR"
elif [ -d "/opt/homebrew/bin" ] && [ -w "/opt/homebrew/bin" ]; then
    TARGET_DIR="/opt/homebrew/bin"
else
    TARGET_DIR="/usr/local/bin"
fi

SUDO=""
if [ ! -d "$TARGET_DIR" ]; then
    if [ -w "$(dirname "$TARGET_DIR")" ]; then
        mkdir -p "$TARGET_DIR"
    else
        SUDO="sudo"
        $SUDO mkdir -p "$TARGET_DIR"
    fi
elif [ ! -w "$TARGET_DIR" ]; then
    SUDO="sudo"
fi

$SUDO install -m 755 "$BIN_SRC" "${TARGET_DIR}/dockeretior"
$SUDO ln -sf "${TARGET_DIR}/dockeretior" "${TARGET_DIR}/dockereitor"

if command -v xattr >/dev/null 2>&1; then
    $SUDO xattr -d com.apple.quarantine "${TARGET_DIR}/dockeretior" 2>/dev/null || true
fi

echo ""
echo "✔ Instalado correctamente en ${TARGET_DIR}/dockeretior (alias: dockereitor)"
"${TARGET_DIR}/dockeretior" --version
echo ""
echo "Siguientes pasos:"
echo "  • Asegúrate de tener Docker Desktop, OrbStack o Colima iniciado."
echo "  • Ejecuta: dockeretior   (o: dockereitor)"
echo "  • Para el daemon OpenTelemetry (:8080/metrics): dockeretior --daemon-ctl start"
