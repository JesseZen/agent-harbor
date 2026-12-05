class AgentHarbor < Formula
  desc "AI CLI sessions with Profiles, conversation recovery and optional routing"
  homepage "https://github.com/JesseZen/agent-harbor"
  version "0.1.0-dev.24"
  license "MIT"

  on_macos do
    depends_on arch: :arm64
    url "https://github.com/JesseZen/agent-harbor/releases/download/v0.1.0-dev.24/agent-harbor-v0.1.0-dev.24-darwin-arm64.tar.gz"
    sha256 "13c6701c3bee0a3e91753d2fd79d0a5f390bb22483f8fb2d10e7bab6969ecd8b"
  end

  on_linux do
    if Hardware::CPU.arm?
      url "https://github.com/JesseZen/agent-harbor/releases/download/v0.1.0-dev.24/agent-harbor-v0.1.0-dev.24-linux-arm64.tar.gz"
      sha256 "e0b6920cce431f4f12e9128c41e6f99173950bb1329f24274acb6a51d30481b7"
    else
      url "https://github.com/JesseZen/agent-harbor/releases/download/v0.1.0-dev.24/agent-harbor-v0.1.0-dev.24-linux-amd64.tar.gz"
      sha256 "f8b6335ac6cbff8512b2e0b5c78045652d81b536e80ba131d9a03c294457889d"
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
    message + "\nRelease notes: https://github.com/JesseZen/agent-harbor/releases/tag/v0.1.0-dev.24\n"
  end

  test do
    assert_match version.to_s, shell_output("#{bin}/ah version")
  end
end
