#!/usr/bin/env python3
"""Check formula generation for routine and Intel-enabled releases."""

from pathlib import Path
import shutil
import subprocess
import sys
import tempfile


def main():
    distribution = Path(__file__).resolve().parents[2] / 'distribution'
    tag = 'v0.1.0-dev.test'
    required = ('darwin-arm64', 'linux-amd64', 'linux-arm64')
    intel = 'darwin-amd64'
    with tempfile.TemporaryDirectory(prefix='harbor-formula-') as scratch:
        scratch = Path(scratch)
        shutil.copyfile(distribution / 'homebrew.py', scratch / 'homebrew.py')
        (scratch / 'upgrade-notes.txt').write_text('Restart the fixture. #{literal}\nHARBOR_CAVEATS\n')
        manifest = scratch / 'SHA256SUMS'

        def generate(targets):
            manifest.write_text(''.join(
                f'{index:064x}  agent-harbor-{tag}-{target}.tar.gz\n'
                for index, target in enumerate(targets, 1)
            ))
            return subprocess.run([sys.executable, scratch / 'homebrew.py', tag, manifest],
                                  text=True, capture_output=True)

        routine = generate(required)
        assert routine.returncode == 0, routine.stderr
        assert 'on_macos do\n    depends_on arch: :arm64' in routine.stdout
        assert f'{tag}-{intel}.tar.gz' not in routine.stdout
        assert all(f'{tag}-{target}.tar.gz' in routine.stdout for target in required)
        assert '#{Tty.bold}#{Tty.green}Agent Harbor is ready#{Tty.reset}' in routine.stdout
        assert '#{Tty.bold}#{Tty.yellow}After upgrading#{Tty.reset}' in routine.stdout
        assert "<<~'HARBOR_CAVEATS_'" in routine.stdout
        assert 'Restart the fixture. #{literal}' in routine.stdout

        inclusive = generate((*required, intel))
        assert inclusive.returncode == 0, inclusive.stderr
        assert f'{tag}-{intel}.tar.gz' in inclusive.stdout
        assert 'depends_on arch: :arm64' not in inclusive.stdout

        incomplete = generate(required[:-1])
        assert incomplete.returncode != 0
        assert f'Missing required release asset: agent-harbor-{tag}-{required[-1]}.tar.gz' in incomplete.stderr
        print('PASS default and Intel-enabled Homebrew formulae, release notes and missing required asset')


if __name__ == '__main__':
    main()
