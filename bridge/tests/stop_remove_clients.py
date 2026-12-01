"""Exercise the real _pane runner with native Codex and an account-free AGY fixture."""

import argparse
import json
from pathlib import Path
import shutil
import socket
import subprocess
import tempfile
import time

from antigravity_smoke import (
    compile_native_agy_fixture, find_owned_herdr_socket, make_fixture_env,
    stop_owned_workspace, verify_native_executable,
)
from pane_read_probe import until


def exercise(root, tools, client):
    binary = tools / 'agent-harbor'
    herdr = tools / 'herdr'
    home, project, state, env = make_fixture_env(root, binary, herdr)
    codex_home = home / '.codex'
    codex_home.mkdir(mode=0o700)
    env['CODEX_HOME'] = str(codex_home)
    env['CODEX_SQLITE_HOME'] = str(codex_home)
    (codex_home / 'config.toml').write_text(
        'cli_auth_credentials_store="file"\ncheck_for_update_on_startup=false\n'
        'model="fixture"\nmodel_provider="fixture"\n[model_providers.fixture]\n'
        'name="fixture"\nbase_url="http://127.0.0.1:1/v1"\nrequires_openai_auth=false\nwire_api="responses"\n'
    )

    def run(*args, check=True):
        return subprocess.run(args, env=env, cwd=project, text=True, capture_output=True, timeout=30, check=check)

    def tm(*args, check=True):
        return run(shutil.which('tmux'), '-f', '/dev/null', '-S', root / 'tmux', *args, check=check).stdout

    def keys(*args):
        tm('send-keys', '-t', 'fixture:0.0', *args)

    def capture():
        return tm('capture-pane', '-p', '-t', 'fixture:0.0')

    def records():
        return json.loads((state / 'sessions.json').read_text())

    recorded = (None, None)

    def rpc(method, **params):
        with socket.socket(socket.AF_UNIX) as conn:
            conn.settimeout(3)
            conn.connect(str(recorded[0]))
            conn.sendall(json.dumps(dict(id='fixture', method=method, params=params)).encode() + b'\n')
            return json.loads(conn.makefile('rb').readline())['result']

    def panes():
        return {pane['pane_id'] for pane in rpc('pane.list')['panes']}

    try:
        tm('new-session', '-d', '-s', 'fixture', '-x', '160', '-y', '45', str(binary))
        until(lambda: find_owned_herdr_socket(root)[0], 'isolated Herdr socket')
        recorded = find_owned_herdr_socket(root)
        until(lambda: 'agents' in capture(), 'Herdr attached')
        survivor, = panes()
        env.update(HERDR_SOCKET_PATH=str(recorded[0]), HERDR_BIN_PATH=str(herdr))
        for from_target, remove in ((True, True), (False, True), (False, False)):
            result = run(binary, 'new', '--dir', project, '--client', client, '--name', 'Stop fixture',
                         '--pane', '--recovery-setup', 'skip', '--json')
            target = json.loads(result.stdout)['pane_id']
            if client == 'agy':
                def agy_ready():
                    text = rpc('pane.read', pane_id=target, source='visible')['read']['text']
                    if 'Type yes to prepare' in text:
                        rpc('pane.send_input', pane_id=target, text='skip', keys=['Enter'])
                    return 'AGY_FIXTURE_READY' in text
                until(agy_ready, 'AGY fixture running')
                rpc('pane.report_agent', pane_id=target, source='fixture', agent='agy', state='idle')
            until(lambda: any(item.get('process_group') for item in records()), 'runner recorded')
            until(lambda: any(view.get('runtime', {}).get('run_verified') for view in
                              json.loads(run(binary, 'sessions', '--json', '--full', '--all').stdout)), 'verified live target')
            until(lambda: 'Observation: missing' in records()[0].get('identity_warning', '') or
                  records()[0].get('conversation'), 'first periodic identity sample')
            host = target if from_target else survivor
            rpc('pane.focus', pane_id=host)
            until(lambda: rpc('pane.get', pane_id=host)['pane']['focused'], 'source pane focused')
            if client == 'codex':
                until(lambda: 'Ask Codex' in rpc('pane.read', pane_id=target, source='visible')['read']['text'],
                      'Codex composer ready')
            keys('C-b', 'a')
            until(lambda: 'Search sessions' in capture(), 'Sessions popup')
            keys('r')
            until(lambda: 'Stop fixture' in capture(), 'record selected')
            action = 'Stop and remove' if remove else 'Stop process'
            keys('x' if remove else 's')
            until(lambda: f'Harbor › {action}' in capture(), 'stop review')
            time.sleep(.35)
            assert find_owned_herdr_socket(root) == recorded
            keys('Enter')

            def completed():
                frame = capture()
                if 'record was kept' in frame:
                    raise AssertionError(next((line for line in frame.splitlines() if '⚠' in line), 'record kept'))
                if panes() != {survivor}:
                    return False
                saved = records()
                if remove and from_target:
                    return not saved and '┌popup' not in frame
                if remove:
                    return not saved and 'Search sessions' in frame and 'Stopped and removed Stop fixture.' in frame
                return len(saved) == 1 and saved[0].get('last_exit_at') and 'Search sessions' in frame

            until(completed, f'{client}: {action} completed')
            if not (remove and from_target):
                keys('q')
                until(lambda: '┌popup' not in capture(), 'close popup after return to Sessions')
            marker = f'survivor-{action.replace(" ", "-")}-{from_target}'
            rpc('pane.send_input', pane_id=survivor, text=f"printf 'survivor-%s\\n' '{marker[9:]}'", keys=['Enter'])
            until(lambda: marker in capture(), 'surviving pane usable')
            print(f'PASS {client}, {action}, popup in {"target" if from_target else "other pane"}', flush=True)
    finally:
        stop_owned_workspace(run, binary, root, recorded)
        tm('kill-server', check=False)


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    for arg in ('binary', 'herdr', 'codex'):
        parser.add_argument('--' + arg, required=True, type=Path)
    args = parser.parse_args()
    with tempfile.TemporaryDirectory(prefix='hs-bins-', dir='/tmp') as scratch:
        tools = Path(scratch).resolve()
        for name, path in [('agent-harbor', args.binary), ('herdr', args.herdr), ('codex', args.codex)]:
            (tools / name).symlink_to(verify_native_executable(path, name))
        compile_native_agy_fixture(tools / 'agy', tools)
        for client in ('agy', 'codex'):
            with tempfile.TemporaryDirectory(prefix='hs-', dir='/tmp') as scratch:
                exercise(Path(scratch).resolve(), tools, client)
