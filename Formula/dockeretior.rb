class Dockeretior < Formula
  desc "Interactive Docker/Compose TUI with AutoDoctor and headless OpenTelemetry/Prometheus exporter"
  homepage "https://github.com/mario-ezquerro/dockeretior"
  version "1.7.1"
  license "MIT"

  on_macos do
    on_arm do
      url "https://github.com/mario-ezquerro/dockeretior/releases/download/v#{version}/dockeretior-darwin-arm64.tar.gz"
      sha256 "b542fa59f061641e4fa6616dd829b825a64b44abb40b48cbf505d04af985cbed"
    end

    on_intel do
      url "https://github.com/mario-ezquerro/dockeretior/releases/download/v#{version}/dockeretior-darwin-amd64.tar.gz"
      sha256 "14109426017cc4245f8775cb4e8dc0956f0989276afe901bf8e2f2afa3fc3f7f"
    end
  end

  on_linux do
    on_arm do
      url "https://github.com/mario-ezquerro/dockeretior/releases/download/v#{version}/dockeretior-linux-arm64.tar.gz"
      sha256 "e94a5a5307ac2914b04234517fbce98029dc69eeb6f9439cee0d807cf163eb75"
    end

    on_intel do
      url "https://github.com/mario-ezquerro/dockeretior/releases/download/v#{version}/dockeretior-linux-amd64.tar.gz"
      sha256 "7e24c4ad34e20731dd3eac10061d9f7b6bfe16ee2a3769abc9642b3a336b9e18"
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
