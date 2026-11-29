class AgentHarbor < Formula
  desc "AI CLI sessions with Profiles, conversation recovery and optional routing"
  homepage "https://github.com/JesseZen/agent-harbor"
  version "0.1.0-dev.16"
  license "MIT"

  on_macos do
    if Hardware::CPU.arm?
      url "https://github.com/JesseZen/agent-harbor/releases/download/v0.1.0-dev.16/agent-harbor-v0.1.0-dev.16-darwin-arm64.tar.gz"
      sha256 "38f7a14bb09de8b7690041081ad1bfa190012f80b083d521346ef99778a1eeab"
    else
      url "https://github.com/JesseZen/agent-harbor/releases/download/v0.1.0-dev.16/agent-harbor-v0.1.0-dev.16-darwin-amd64.tar.gz"
      sha256 "bd38ce9a7b788068b22189bebd12148f9cdb34ba0c6415881b500fb3076edabc"
    end
  end

  on_linux do
    if Hardware::CPU.arm?
      url "https://github.com/JesseZen/agent-harbor/releases/download/v0.1.0-dev.16/agent-harbor-v0.1.0-dev.16-linux-arm64.tar.gz"
      sha256 "800bb5b78c417e7199e1ffcadcd9ff978fa2722371bd304284dfbb697b51c3b0"
    else
      url "https://github.com/JesseZen/agent-harbor/releases/download/v0.1.0-dev.16/agent-harbor-v0.1.0-dev.16-linux-amd64.tar.gz"
      sha256 "15748a99d975fddf763a8bff1c67713850dd65b1be8fe1b7f54a6da4784f7f64"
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

      After upgrading:
      If Harbor-managed Magpie is running, updating does not restart it.
      Wait for active requests to finish, then run: ah magpie stop && ah magpie start

      Release notes: https://github.com/JesseZen/agent-harbor/releases/tag/v0.1.0-dev.16
    HARBOR_CAVEATS
  end

  test do
    assert_match version.to_s, shell_output("#{bin}/ah version")
  end
end
