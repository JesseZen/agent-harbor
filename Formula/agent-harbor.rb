class AgentHarbor < Formula
  desc "AI CLI sessions with Profiles, conversation recovery and optional routing"
  homepage "https://github.com/JesseZen/agent-harbor"
  version "0.1.0-dev.29"
  license "MIT"

  on_macos do
    depends_on arch: :arm64
    url "https://github.com/JesseZen/agent-harbor/releases/download/v0.1.0-dev.29/agent-harbor-v0.1.0-dev.29-darwin-arm64.tar.gz"
    sha256 "e4543a23db43dd74c0084b9427fa9fee57d8d77b6bf80a35bca6be30c7318e62"
  end

  on_linux do
    if Hardware::CPU.arm?
      url "https://github.com/JesseZen/agent-harbor/releases/download/v0.1.0-dev.29/agent-harbor-v0.1.0-dev.29-linux-arm64.tar.gz"
      sha256 "99188ce903887c327a1bc5adbb42c3f1f98a56e927607de5cda221b110a8ff3d"
    else
      url "https://github.com/JesseZen/agent-harbor/releases/download/v0.1.0-dev.29/agent-harbor-v0.1.0-dev.29-linux-amd64.tar.gz"
      sha256 "a24e5a7970fb9f6ba7c527e80f769eb84ab91a689e6801bcf7cbe199b0b8b647"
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
    message + "\nRelease notes: https://github.com/JesseZen/agent-harbor/releases/tag/v0.1.0-dev.29\n"
  end

  test do
    assert_match version.to_s, shell_output("#{bin}/ah version")
  end
end
