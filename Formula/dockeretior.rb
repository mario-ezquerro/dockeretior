class Dockeretior < Formula
  desc "Interactive Docker/Compose TUI with AutoDoctor and headless OpenTelemetry/Prometheus exporter"
  homepage "https://github.com/mario-ezquerro/dockeretior"
  version "1.5.2"
  license "MIT"

  on_macos do
    on_arm do
      url "https://github.com/mario-ezquerro/dockeretior/releases/download/v#{version}/dockeretior-darwin-arm64.tar.gz"
      sha256 "2ffb14ecaab56729501f403fe0ced2fcb302ea584338b3c2c30117a4e9a67e5f"
    end

    on_intel do
      url "https://github.com/mario-ezquerro/dockeretior/releases/download/v#{version}/dockeretior-darwin-amd64.tar.gz"
      sha256 "919fa804c75527e0f7dad309964bc70e1a13d7fc5a6ee5516c8ad443951ba31f"
    end
  end

  on_linux do
    on_arm do
      url "https://github.com/mario-ezquerro/dockeretior/releases/download/v#{version}/dockeretior-linux-arm64.tar.gz"
      sha256 "df6397cbff8e7d30227ea4f5977dc81cc0f102c57310dbc397044e559e9e7588"
    end

    on_intel do
      url "https://github.com/mario-ezquerro/dockeretior/releases/download/v#{version}/dockeretior-linux-amd64.tar.gz"
      sha256 "a03a860e8fe54b4456d07ab4ff8f016a843d6450a79507b4debbd3dd754d96ad"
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
