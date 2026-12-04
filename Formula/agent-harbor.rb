class AgentHarbor < Formula
  desc "AI CLI sessions with Profiles, conversation recovery and optional routing"
  homepage "https://github.com/JesseZen/agent-harbor"
  version "0.1.0-dev.21"
  license "MIT"

  on_macos do
    depends_on arch: :arm64
    url "https://github.com/JesseZen/agent-harbor/releases/download/v0.1.0-dev.21/agent-harbor-v0.1.0-dev.21-darwin-arm64.tar.gz"
    sha256 "a2fc53dabebb538958fd704e97b6ad4d5753d0cf50c1b36cd03da9c70fa3041f"
  end

  on_linux do
    if Hardware::CPU.arm?
      url "https://github.com/JesseZen/agent-harbor/releases/download/v0.1.0-dev.21/agent-harbor-v0.1.0-dev.21-linux-arm64.tar.gz"
      sha256 "d737c75e70acbb4522bef42b3d2a0cb53e74bd2d6e99fdd5346bd011c249238d"
    else
      url "https://github.com/JesseZen/agent-harbor/releases/download/v0.1.0-dev.21/agent-harbor-v0.1.0-dev.21-linux-amd64.tar.gz"
      sha256 "f27e92197b36837c2b99229bd085899c67e501392c294c8df14f3c286ecf7992"
    end
  end

  def install
    libexec.install "agent-harbor", "herdr", "magpie", "codex-auth"
    bin.install_symlink libexec/"agent-harbor"
    bin.install_symlink libexec/"agent-harbor" => "ah"
    (pkgshare/"licenses").install Dir["licenses/*"]
  end

  def caveats
    message = <<~CAVEATS
      #{Tty.bold}#{Tty.green}Agent Harbor is ready#{Tty.reset}

      Run ah or agent-harbor. Install the native Codex CLI separately.
      Update: brew upgrade agent-harbor. Uninstall: brew uninstall agent-harbor.
      Accounts, configuration and conversations are retained on uninstall.
      This is a development candidate with local Herdr and Magpie patches.
    CAVEATS
    message += "\n#{Tty.bold}#{Tty.yellow}After upgrading#{Tty.reset}\n"
    message += <<~'HARBOR_CAVEATS'
      After upgrading, detach from Herdr with `Ctrl+B q` and run `ah` again to load the updated sidebar.
    HARBOR_CAVEATS
    message + "\nRelease notes: https://github.com/JesseZen/agent-harbor/releases/tag/v0.1.0-dev.21\n"
  end

  test do
    assert_match version.to_s, shell_output("#{bin}/ah version")
  end
end
