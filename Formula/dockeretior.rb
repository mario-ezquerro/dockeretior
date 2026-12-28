class Dockeretior < Formula
  desc "Interactive Docker/Compose TUI with AutoDoctor and headless OpenTelemetry/Prometheus exporter"
  homepage "https://github.com/mario-ezquerro/dockeretior"
  version "1.6.0"
  license "MIT"

  on_macos do
    on_arm do
      url "https://github.com/mario-ezquerro/dockeretior/releases/download/v#{version}/dockeretior-darwin-arm64.tar.gz"
      sha256 "619ee1815cf4e70c90376f4f78836192fbde73c3267267a8354f3542f0554541"
    end

    on_intel do
      url "https://github.com/mario-ezquerro/dockeretior/releases/download/v#{version}/dockeretior-darwin-amd64.tar.gz"
      sha256 "6848759fc0e13c0e7178018837566fc13b984064688fb3a10d1d6b8282cb8dff"
    end
  end

  on_linux do
    on_arm do
      url "https://github.com/mario-ezquerro/dockeretior/releases/download/v#{version}/dockeretior-linux-arm64.tar.gz"
      sha256 "2ab0189c9cc804221cc67bfc72ef5f5a6851ecc053025264f89f318af6cfdb35"
    end

    on_intel do
      url "https://github.com/mario-ezquerro/dockeretior/releases/download/v#{version}/dockeretior-linux-amd64.tar.gz"
      sha256 "4d2bbee69dd8a237000a4843709a97662eadd606addeeca63b2aefe84040efba"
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
