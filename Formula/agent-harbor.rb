class AgentHarbor < Formula
  desc "AI CLI sessions with Profiles, conversation recovery and optional routing"
  homepage "https://github.com/JesseZen/agent-harbor"
  version "0.1.0-dev.33"
  license "MIT"

  on_macos do
    depends_on arch: :arm64
    url "https://github.com/JesseZen/agent-harbor/releases/download/v0.1.0-dev.33/agent-harbor-v0.1.0-dev.33-darwin-arm64.tar.gz"
    sha256 "d7284d0b6759a5c38a890d41e311a7ce306bab0b993bff17e0c1ff117747a0a9"
  end

  on_linux do
    if Hardware::CPU.arm?
      url "https://github.com/JesseZen/agent-harbor/releases/download/v0.1.0-dev.33/agent-harbor-v0.1.0-dev.33-linux-arm64.tar.gz"
      sha256 "e7090dbf717102825ca8d717083202fea0a11a40d892c529f21745e38c530d2a"
    else
      url "https://github.com/JesseZen/agent-harbor/releases/download/v0.1.0-dev.33/agent-harbor-v0.1.0-dev.33-linux-amd64.tar.gz"
      sha256 "1ada90a9376cbbae2f3eef859def3ce6268cdabf127e03799a401187bda48ff0"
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
    message + "\nRelease notes: https://github.com/JesseZen/agent-harbor/releases/tag/v0.1.0-dev.33\n"
  end

  test do
    assert_match version.to_s, shell_output("#{bin}/ah version")
  end
end
