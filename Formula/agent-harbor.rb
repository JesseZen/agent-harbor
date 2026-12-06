class AgentHarbor < Formula
  desc "AI CLI sessions with Profiles, conversation recovery and optional routing"
  homepage "https://github.com/JesseZen/agent-harbor"
  version "0.1.0-dev.31"
  license "MIT"

  on_macos do
    depends_on arch: :arm64
    url "https://github.com/JesseZen/agent-harbor/releases/download/v0.1.0-dev.31/agent-harbor-v0.1.0-dev.31-darwin-arm64.tar.gz"
    sha256 "2ab0a5870aa22297e7f5e990749a5eac65d7a41c07db3e6cb76c133cd37c6ce6"
  end

  on_linux do
    if Hardware::CPU.arm?
      url "https://github.com/JesseZen/agent-harbor/releases/download/v0.1.0-dev.31/agent-harbor-v0.1.0-dev.31-linux-arm64.tar.gz"
      sha256 "e79e981f6949b45a1ee85ae81fcc279f8c751054a5192e6e0580b974a1982b1a"
    else
      url "https://github.com/JesseZen/agent-harbor/releases/download/v0.1.0-dev.31/agent-harbor-v0.1.0-dev.31-linux-amd64.tar.gz"
      sha256 "a55ee2ed05d5ffd7fb3e2b278fb47fecdaca40ca62df566c3c23e1403ccac95f"
    end
  end

  def install
    libexec.install "agent-harbor", "herdr", "magpie"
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
    message + "\nRelease notes: https://github.com/JesseZen/agent-harbor/releases/tag/v0.1.0-dev.31\n"
  end

  test do
    assert_match version.to_s, shell_output("#{bin}/ah version")
  end
end
