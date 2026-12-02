#!/usr/bin/env python3
"""Generate the version-pinned Homebrew formula from the release checksum file."""
import pathlib,re,sys
version=sys.argv[1]
assert re.fullmatch(r'[a-zA-Z0-9._-]+',version)
sums=dict(line.split()[::-1] for line in pathlib.Path(sys.argv[2]).read_text().splitlines())

def archive_name(platform, arch):
    return f'agent-harbor-{version}-{platform}-{arch}.tar.gz'

def print_source(platform, arch, indent):
    asset=archive_name(platform, arch)
    print(f'{indent}url "https://github.com/JesseZen/agent-harbor/releases/download/{version}/{asset}"')
    print(f'{indent}sha256 "{sums[asset]}"')

for platform, arch in [('darwin', 'arm64'), ('linux', 'arm64'), ('linux', 'amd64')]:
    asset=archive_name(platform, arch)
    if asset not in sums:
        sys.exit(f'Missing required release asset: {asset}')

notes=pathlib.Path(__file__).with_name('upgrade-notes.txt').read_text().strip()
delimiter='HARBOR_CAVEATS'
while delimiter in {line.strip() for line in notes.splitlines()}:
    delimiter+='_'
print('''class AgentHarbor < Formula
  desc "AI CLI sessions with Profiles, conversation recovery and optional routing"
  homepage "https://github.com/JesseZen/agent-harbor"
  version "%s"
  license "MIT"
''' % version.removeprefix('v'))
for platform,condition in [('darwin','on_macos'),('linux','on_linux')]:
    print(f'  {condition} do')
    if platform == 'darwin' and archive_name('darwin', 'amd64') not in sums:
        print('    depends_on arch: :arm64')
        print_source(platform, 'arm64', '    ')
    else:
        print('    if Hardware::CPU.arm?')
        print_source(platform, 'arm64', '      ')
        print('    else')
        print_source(platform, 'amd64', '      ')
        print('    end')
    print('  end\n')
print('''  def install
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
    CAVEATS''')
if notes:
    print(r'    message += "\n#{Tty.bold}#{Tty.yellow}After upgrading#{Tty.reset}\n"')
    print(f"    message += <<~'{delimiter}'")
    for line in notes.splitlines():
        print(f'      {line}')
    print(f'    {delimiter}')
print(f'    message + "\\nRelease notes: https://github.com/JesseZen/agent-harbor/releases/tag/{version}\\n"')
print('''  end

  test do
    assert_match version.to_s, shell_output("#{bin}/ah version")
  end
end''')
