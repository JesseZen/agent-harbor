class AgentHarbor < Formula
  desc "AI CLI sessions with Profiles, conversation recovery and optional routing"
  homepage "https://github.com/JesseZen/agent-harbor"
  version "0.1.0-dev.23"
  license "MIT"

  on_macos do
    depends_on arch: :arm64
    url "https://github.com/JesseZen/agent-harbor/releases/download/v0.1.0-dev.23/agent-harbor-v0.1.0-dev.23-darwin-arm64.tar.gz"
    sha256 "f112c6b927c995f4f28bee9e018f9a0fb6787a96a91381f13090636880c7c41c"
  end

  on_linux do
    if Hardware::CPU.arm?
      url "https://github.com/JesseZen/agent-harbor/releases/download/v0.1.0-dev.23/agent-harbor-v0.1.0-dev.23-linux-arm64.tar.gz"
      sha256 "d62cb9c010e4995092b92f9b1c23ab4c6bc3ade2f454e1bbdf87bb94b4b01822"
    else
      url "https://github.com/JesseZen/agent-harbor/releases/download/v0.1.0-dev.23/agent-harbor-v0.1.0-dev.23-linux-amd64.tar.gz"
      sha256 "e17cf612e3daeb1cf3de79b7774c9601842dcc4078defc1bbbb30844c7fcbf9b"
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
    message + "\nRelease notes: https://github.com/JesseZen/agent-harbor/releases/tag/v0.1.0-dev.23\n"
  end

  test do
    assert_match version.to_s, shell_output("#{bin}/ah version")
  end
end
