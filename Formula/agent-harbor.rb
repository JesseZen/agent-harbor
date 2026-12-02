class AgentHarbor < Formula
  desc "AI CLI sessions with Profiles, conversation recovery and optional routing"
  homepage "https://github.com/JesseZen/agent-harbor"
  version "0.1.0-dev.18"
  license "MIT"

  on_macos do
    if Hardware::CPU.arm?
      url "https://github.com/JesseZen/agent-harbor/releases/download/v0.1.0-dev.18/agent-harbor-v0.1.0-dev.18-darwin-arm64.tar.gz"
      sha256 "17bfaedc94ce27fffcaad14eb4831f02c58f1b9ff8bdf7295f47722af305d884"
    else
      url "https://github.com/JesseZen/agent-harbor/releases/download/v0.1.0-dev.18/agent-harbor-v0.1.0-dev.18-darwin-amd64.tar.gz"
      sha256 "b8d39c5fe9371b7e40df5a5414f4f4576c537ae8e0ccdd8dac32be4f345b0565"
    end
  end

  on_linux do
    if Hardware::CPU.arm?
      url "https://github.com/JesseZen/agent-harbor/releases/download/v0.1.0-dev.18/agent-harbor-v0.1.0-dev.18-linux-arm64.tar.gz"
      sha256 "4c70b766857c6ca82f6b56f86dcedb99e169ac46a3501a674a4010da1c3c4a61"
    else
      url "https://github.com/JesseZen/agent-harbor/releases/download/v0.1.0-dev.18/agent-harbor-v0.1.0-dev.18-linux-amd64.tar.gz"
      sha256 "dcdf8e7ebf53d40c3ce03844147ae15a52807200e1558b1cd68efb9b6a304aad"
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

      Release notes: https://github.com/JesseZen/agent-harbor/releases/tag/v0.1.0-dev.18
    HARBOR_CAVEATS
  end

  test do
    assert_match version.to_s, shell_output("#{bin}/ah version")
  end
end
