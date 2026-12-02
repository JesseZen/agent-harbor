class AgentHarbor < Formula
  desc "AI CLI sessions with Profiles, conversation recovery and optional routing"
  homepage "https://github.com/JesseZen/agent-harbor"
  version "0.1.0-dev.17"
  license "MIT"

  on_macos do
    if Hardware::CPU.arm?
      url "https://github.com/JesseZen/agent-harbor/releases/download/v0.1.0-dev.17/agent-harbor-v0.1.0-dev.17-darwin-arm64.tar.gz"
      sha256 "c5243e7cdd86d0e5034c56b01d136f496a1ba971b626ac878c50cea2c42b0ee3"
    else
      url "https://github.com/JesseZen/agent-harbor/releases/download/v0.1.0-dev.17/agent-harbor-v0.1.0-dev.17-darwin-amd64.tar.gz"
      sha256 "cd75729960eebb6d32eb17e6e39bdc8968b9cf2cdb986419102077eea9c38876"
    end
  end

  on_linux do
    if Hardware::CPU.arm?
      url "https://github.com/JesseZen/agent-harbor/releases/download/v0.1.0-dev.17/agent-harbor-v0.1.0-dev.17-linux-arm64.tar.gz"
      sha256 "19a9913f4a6ec45b10bd8e4f78f79951919ce74ccc79b28ec09204800dbd6ff8"
    else
      url "https://github.com/JesseZen/agent-harbor/releases/download/v0.1.0-dev.17/agent-harbor-v0.1.0-dev.17-linux-amd64.tar.gz"
      sha256 "8cb8322af9d6001866feeadd89f5705b64544f7edfe4cf60d902ea99e33efeec"
    end
  end

  def install
    libexec.install "agent-harbor", "herdr", "magpie", "codex-auth"
    bin.install_symlink libexec/"agent-harbor"
    bin.install_symlink libexec/"agent-harbor" => "ah"
    (pkgshare/"licenses").install Dir["licenses/*"]
  end

  def caveats
    <<~'HARBOR_CAVEATS'
      Run ah or agent-harbor. Install the native Codex CLI separately.
      Update: brew upgrade agent-harbor. Uninstall: brew uninstall agent-harbor.
      Accounts, configuration and conversations are retained on uninstall.
      This is a development candidate with local Herdr and Magpie patches.

      Release notes: https://github.com/JesseZen/agent-harbor/releases/tag/v0.1.0-dev.17
    HARBOR_CAVEATS
  end

  test do
    assert_match version.to_s, shell_output("#{bin}/ah version")
  end
end
