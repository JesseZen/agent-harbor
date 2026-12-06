class AgentHarbor < Formula
  desc "AI CLI sessions with Profiles, conversation recovery and optional routing"
  homepage "https://github.com/JesseZen/agent-harbor"
  version "0.1.0-dev.30"
  license "MIT"

  on_macos do
    depends_on arch: :arm64
    url "https://github.com/JesseZen/agent-harbor/releases/download/v0.1.0-dev.30/agent-harbor-v0.1.0-dev.30-darwin-arm64.tar.gz"
    sha256 "fdc7ee53d065355c9f1989a3c0f657eb698b0fa77dedb3692e777464252cb411"
  end

  on_linux do
    if Hardware::CPU.arm?
      url "https://github.com/JesseZen/agent-harbor/releases/download/v0.1.0-dev.30/agent-harbor-v0.1.0-dev.30-linux-arm64.tar.gz"
      sha256 "12dcba32d28c7fd4c80f2f2969c6d3496c916a11838160e73ae26415295ca9fd"
    else
      url "https://github.com/JesseZen/agent-harbor/releases/download/v0.1.0-dev.30/agent-harbor-v0.1.0-dev.30-linux-amd64.tar.gz"
      sha256 "f005cbfdcdf16981760560869355fdcecde951f04d4ba41c8170a96ec19e3828"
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
    message + "\nRelease notes: https://github.com/JesseZen/agent-harbor/releases/tag/v0.1.0-dev.30\n"
  end

  test do
    assert_match version.to_s, shell_output("#{bin}/ah version")
  end
end
