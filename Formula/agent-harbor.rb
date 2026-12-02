class AgentHarbor < Formula
  desc "AI CLI sessions with Profiles, conversation recovery and optional routing"
  homepage "https://github.com/JesseZen/agent-harbor"
  version "0.1.0-dev.19"
  license "MIT"

  on_macos do
    depends_on arch: :arm64
    url "https://github.com/JesseZen/agent-harbor/releases/download/v0.1.0-dev.19/agent-harbor-v0.1.0-dev.19-darwin-arm64.tar.gz"
    sha256 "f0bb81d4dc154a207de4013fa86645d8fd9f4e749174c4d05185d65cece1d19e"
  end

  on_linux do
    if Hardware::CPU.arm?
      url "https://github.com/JesseZen/agent-harbor/releases/download/v0.1.0-dev.19/agent-harbor-v0.1.0-dev.19-linux-arm64.tar.gz"
      sha256 "c11adf7cadc6f93a4f1cd14896957053b744b5a7c0165bad4ead34fdd96afe06"
    else
      url "https://github.com/JesseZen/agent-harbor/releases/download/v0.1.0-dev.19/agent-harbor-v0.1.0-dev.19-linux-amd64.tar.gz"
      sha256 "ad97f72f95b318840b62b5ef57eaa6a4e1c9b20335bc3cdcc309be2be3ffedeb"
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
      Run `ah` after upgrading and reopen any open Harbor popup. On a previously prepared remote workspace, run `ah remote prepare --state <STATE_DIR>` once on the server with the existing state directory.
    HARBOR_CAVEATS
    message + "\nRelease notes: https://github.com/JesseZen/agent-harbor/releases/tag/v0.1.0-dev.19\n"
  end

  test do
    assert_match version.to_s, shell_output("#{bin}/ah version")
  end
end
