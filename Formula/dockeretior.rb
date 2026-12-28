class Dockeretior < Formula
  desc "Interactive Docker/Compose TUI with AutoDoctor and headless OpenTelemetry/Prometheus exporter"
  homepage "https://github.com/mario-ezquerro/dockeretior"
  version "1.5.1"
  license "MIT"

  on_macos do
    on_arm do
      url "https://github.com/mario-ezquerro/dockeretior/releases/download/v#{version}/dockeretior-darwin-arm64.tar.gz"
      sha256 "793bc0d85d4fe46190c93118435ab5a8bb0db15489bc30d4e3c797c0bc0d2150"
    end

    on_intel do
      url "https://github.com/mario-ezquerro/dockeretior/releases/download/v#{version}/dockeretior-darwin-amd64.tar.gz"
      sha256 "8b2d72265c20c05e61945d2a1cf3b04d6464c9e199d3ae69ad1f15eb2b936157"
    end
  end

  on_linux do
    on_arm do
      url "https://github.com/mario-ezquerro/dockeretior/releases/download/v#{version}/dockeretior-linux-arm64.tar.gz"
      sha256 "f9092f1ce65d97fed905bd9b7e6beba23fc0f7ea4ea130776c7ce45809e461f3"
    end

    on_intel do
      url "https://github.com/mario-ezquerro/dockeretior/releases/download/v#{version}/dockeretior-linux-amd64.tar.gz"
      sha256 "9c761bbaa948c7130217af58caa7d4ce1f075f797fad8d623690b3024d3fb418"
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
