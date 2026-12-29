class Dockeretior < Formula
  desc "Interactive Docker/Compose TUI with AutoDoctor and headless OpenTelemetry/Prometheus exporter"
  homepage "https://github.com/mario-ezquerro/dockeretior"
  version "1.6.1"
  license "MIT"

  on_macos do
    on_arm do
      url "https://github.com/mario-ezquerro/dockeretior/releases/download/v#{version}/dockeretior-darwin-arm64.tar.gz"
      sha256 "220a917edadf2f45a9d63a4bafcfe512004c747c269b561b3dd4bc81d29aea42"
    end

    on_intel do
      url "https://github.com/mario-ezquerro/dockeretior/releases/download/v#{version}/dockeretior-darwin-amd64.tar.gz"
      sha256 "5a6cdd8a2f3ea255fc90cd144b1c5593723748bda92c9f0427f4e29ea47e7f88"
    end
  end

  on_linux do
    on_arm do
      url "https://github.com/mario-ezquerro/dockeretior/releases/download/v#{version}/dockeretior-linux-arm64.tar.gz"
      sha256 "1b520bc8d7b7c4c18647a92fae9569ae6ac03e14b146ae0426605f1a1bf9347f"
    end

    on_intel do
      url "https://github.com/mario-ezquerro/dockeretior/releases/download/v#{version}/dockeretior-linux-amd64.tar.gz"
      sha256 "2c5885948027baa92caa2ad6053bb758b935ee7e84705bf7ab1990455095c9fd"
    end
  end

  def install
    binary = Dir["dockeretior-*"].first || "dockeretior"
    bin.install binary => "dockeretior"
    bin.install_symlink "dockeretior" => "dockereitor"
  end

  service do
    run [opt_bin/"dockeretior", "--daemon", "--metrics-addr", ":8080"]
    keep_alive true
    log_path var/"log/dockeretior.log"
    error_log_path var/"log/dockeretior.log"
  end

  def caveats
    <<~EOS
      Dockeretior también queda disponible como: dockereitor

      En macOS detecta automáticamente el socket de:
        • Docker Desktop : ~/.docker/run/docker.sock
        • OrbStack       : ~/.orbstack/run/docker.sock
        • Colima         : ~/.colima/default/docker.sock
        • Personalizado  : variable de entorno DOCKER_HOST

      Para iniciar el daemon OpenTelemetry/Prometheus (:8080/metrics) en segundo plano:
        brew services start dockeretior

      O gestionarlo desde el menú principal de la TUI:
        dockeretior
    EOS
  end

  test do
    assert_match version.to_s, shell_output("#{bin}/dockeretior --version")
  end
end
