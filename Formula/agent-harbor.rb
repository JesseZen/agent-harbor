class AgentHarbor < Formula
  desc "AI CLI sessions with Profiles, conversation recovery and optional routing"
  homepage "https://github.com/JesseZen/agent-harbor"
  version "0.1.0-dev.20"
  license "MIT"

  on_macos do
    depends_on arch: :arm64
    url "https://github.com/JesseZen/agent-harbor/releases/download/v0.1.0-dev.20/agent-harbor-v0.1.0-dev.20-darwin-arm64.tar.gz"
    sha256 "d62e31605febbf3ad177dc8794dd64691540cdc6e7007e84aa1fa02e8e89cd60"
  end

  on_linux do
    if Hardware::CPU.arm?
      url "https://github.com/JesseZen/agent-harbor/releases/download/v0.1.0-dev.20/agent-harbor-v0.1.0-dev.20-linux-arm64.tar.gz"
      sha256 "402d738d8b0a14be62c9df82311c97402cc5be01aa8b52100b8a3749f07201d0"
    else
      url "https://github.com/JesseZen/agent-harbor/releases/download/v0.1.0-dev.20/agent-harbor-v0.1.0-dev.20-linux-amd64.tar.gz"
      sha256 "6457d694aaecddea1852b70fb69f1fbf457a227a63fa91fc8f006bf4a7dcb99a"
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
      Run `ah` after upgrading and reopen any open Harbor popup.
    HARBOR_CAVEATS
    message + "\nRelease notes: https://github.com/JesseZen/agent-harbor/releases/tag/v0.1.0-dev.20\n"
  end

  test do
    assert_match version.to_s, shell_output("#{bin}/ah version")
  end
end
