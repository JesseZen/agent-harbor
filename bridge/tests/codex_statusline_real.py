"""Exercise Harbor's status line with native Codex and a loopback Responses model."""

import argparse
from contextlib import contextmanager
import http.server
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile
import threading
import time

sys.dont_write_bytecode = True
from e2e_local import ANSWER, FIRST, SECOND, MockResponses

META_KEY = 'com.openai/codex-statusline-state'
SERVER = 'agent_harbor_statusline'
TITLE = '调研会话状态栏实现' * 8
SIZES = ((160, 45), (100, 30), (80, 24), (60, 24), (120, 24))


def relay(binary, root):
    # The relay records only timing, public protocol values and synthetic counts.
    root = Path(root)
    with subprocess.Popen(
        [binary, '_codex-statusline', '--session', 'fixture', '--run-token', 'run',
         '--mode', 'local', '--codex-home', root / 'bound', '--state-dir', root / 'state'],
        stdin=subprocess.PIPE, stdout=subprocess.PIPE,
    ) as provider:
        for line in sys.stdin.buffer:
            request = json.loads(line)
            started = time.monotonic()
            provider.stdin.write(line)
            provider.stdin.flush()
            if 'id' not in request:
                continue
            reply = provider.stdout.readline()
            elapsed = (time.monotonic() - started) * 1000
            if not reply:
                raise RuntimeError('Harbor provider closed stdout')
            sys.stdout.buffer.write(reply)
            sys.stdout.buffer.flush()
            if request['method'] != 'resources/read':
                continue
            state = request['params']['_meta'][META_KEY]
            response = json.loads(reply)
            resource = response['result']['contents'][0] if 'result' in response else {}
            usage = (state['thread'].get('usage') or {}).get('total') or {}
            row = {
                'ms': round(elapsed, 2),
                'version': state['app']['cli_version'],
                'state': state['thread'].get('agent', {}).get('state'),
                'output': usage.get('output_tokens'),
                'error': response.get('error'),
                'tree': json.loads(resource['text']) if resource else None,
            }
            with (root / 'reads.jsonl').open('a') as output:
                print(json.dumps(row), file=output)
        provider.stdin.close()


def inherited_provider():
    uri = 'ui://fixture/footer'
    for line in sys.stdin:
        request = json.loads(line)
        if 'id' not in request:
            continue
        method = request['method']
        if method == 'initialize':
            result = {'protocolVersion': '2025-06-18', 'serverInfo': {'name': 'fixture', 'version': '1'},
                      'capabilities': {'tools': {}, 'resources': {}}}
        elif method == 'tools/list':
            result = {'tools': [{'name': 'statusline', 'inputSchema': {'type': 'object'},
                                 '_meta': {'openai/ui': {'entrypoints': [{'type': 'statusline',
                                                                         'resourceUri': uri}]}}}]}
        elif method == 'tools/call':
            result = {'content': [{'type': 'text', 'text': 'Read ' + uri}]}
        elif method == 'resources/list':
            result = {'resources': [{'name': 'footer', 'uri': uri, 'mimeType': 'application/json'}]}
        elif method == 'resources/read':
            assert request['params']['uri'] == uri
            result = {'contents': [{'uri': uri, 'mimeType': 'application/json',
                                    'text': json.dumps('INHERITED_FIXTURE_STATUS')}]}
        else:
            result = {'tools': [], 'resources': [], 'resourceTemplates': []}
        print(json.dumps({'jsonrpc': '2.0', 'id': request['id'], 'result': result}), flush=True)


def require_socket_path(path):
    limit = 103 if sys.platform == 'darwin' else 107
    if len(os.fsencode(path)) > limit:
        raise ValueError(f'Unix socket path exceeds {limit} bytes; choose a shorter --work-root: {path}')


def tree_nodes(tree):
    if isinstance(tree, dict):
        yield tree
        for child in tree['children']:
            yield from tree_nodes(child)


def until(check, description, diagnostics=lambda: ''):
    deadline = time.monotonic() + 20
    while time.monotonic() < deadline:
        if check():
            return
        time.sleep(.12)
    raise AssertionError(f'{description}\n{diagnostics()}')


@contextmanager
def mock_responses():
    server = http.server.ThreadingHTTPServer(('127.0.0.1', 0), MockResponses)
    server.observed = []
    server.automatic_title = TITLE
    worker = threading.Thread(target=server.serve_forever, daemon=True)
    worker.start()
    try:
        yield server
    finally:
        server.shutdown()
        server.server_close()
        worker.join()


class Fixture:
    def __init__(self, root, codex, tmux):
        self.root = root
        for path in (root / 'tmux.sock', root / 'rpc.sock'):
            require_socket_path(path)
        self.pids = set()
        self.project = root / 'project'
        self.project.mkdir()
        (root / 'bound').mkdir()
        (root / 'bin').mkdir()
        (root / 'bin' / 'codex').symlink_to(codex)
        self.codex = codex
        self.tmux = [tmux, '-f', '/dev/null', '-S', root / 'tmux.sock']
        self.env = {
            'PATH': os.pathsep.join((str(root / 'bin'), os.defpath)),
            'TERM': 'xterm-256color', 'SHELL': '/bin/sh', 'LANG': 'en_US.UTF-8',
            'PYTHONDONTWRITEBYTECODE': '1', 'NO_COLOR': '1',
        }
        for key in ('HOME', 'TMPDIR', 'CODEX_HOME', 'CODEX_SQLITE_HOME', 'XDG_CONFIG_HOME',
                    'XDG_DATA_HOME', 'XDG_STATE_HOME', 'XDG_RUNTIME_DIR', 'XDG_CACHE_HOME',
                    'AGENT_HARBOR_BRIDGE_HOME'):
            path = root / ('harbor' if key == 'AGENT_HARBOR_BRIDGE_HOME' else key.lower())
            path.mkdir(mode=0o700)
            self.env[key] = str(path)

    def run(self, command, check=True):
        return subprocess.run(
            command, cwd=self.project, env=self.env, check=check,
            capture_output=True, text=True, timeout=20,
        )

    def tm(self, *args):
        return self.run(self.tmux + list(args)).stdout

    def capture(self):
        screen = self.tm('capture-pane', '-p', '-t', 'fixture')
        if 'Status line timed out' in screen:
            raise AssertionError(screen)
        return screen

    def wait_screen(self, text):
        until(lambda: text in self.capture(), f'{text!r} missing from fixture screen', self.capture)

    def start_tui(self, command):
        pids = self.tm('new-session', '-d', '-P', '-F', '#{pid} #{pane_pid}',
                       '-s', 'fixture', '-x', '160', '-y', '45', *command)
        self.pids.update(map(int, pids.split()))

    def send(self, text):
        self.tm('send-keys', '-t', 'fixture', '-l', text)
        self.wait_screen(text)
        time.sleep(.3)  # Let Codex finish processing the pasted text before Enter.
        self.tm('send-keys', '-t', 'fixture', 'Enter')

    def reads(self):
        path = self.root / 'reads.jsonl'
        if not path.exists():
            return []
        return [json.loads(line) for line in path.read_text().splitlines(keepends=True)
                if line.endswith('\n')]

    def version(self):
        return self.run([self.codex, '--version']).stdout.strip()

    def config(self, server, inherit_provider=False):
        feature = 'tui_extensions_statusline = true\n' if inherit_provider else ''
        return f'''check_for_update_on_startup = false
cli_auth_credentials_store = "file"
model = "test-model"
model_provider = "fixture"
[model_providers.fixture]
name = "fixture"
base_url = "http://127.0.0.1:{server.server_port}/v1"
wire_api = "responses"
[projects.{json.dumps(str(self.project))}]
trust_level = "trusted"
[features]
plugins = false
{feature}[tui]
status_line = ["model", "current-dir", "thread-title"]
'''

    def processes(self):
        rows = {}
        for line in self.run(['/bin/ps', '-axo', 'pid=,ppid=,stat=,command=']).stdout.splitlines():
            pid, parent, state, *argv = line.strip().split(maxsplit=3)
            if not state.startswith('Z'):
                rows[int(pid)] = (int(parent), argv[0] if argv else '')
        owned = self.pids | {pid for pid, (_, cmd) in rows.items() if str(self.root) + '/' in cmd}
        while True:
            children = {pid for pid, (parent, _) in rows.items() if parent in owned}
            if children <= owned:
                return {pid: rows[pid][1] for pid in owned if pid in rows}
            owned |= children

    def close(self):
        self.pids.update(self.processes())
        self.run(self.tmux + ['kill-server'], check=False)
        until(lambda: not self.processes(), 'fixture processes did not exit',
              lambda: str(self.processes()))
        self.pids.clear()


def start_options(binary, root):
    selector = ['-c', 'features.tui_extensions_statusline=true',
                '-c', f'tui.status_line_provider={{server="{SERVER}",tool="statusline"}}']
    full = selector + ['-c', f'mcp_servers.{SERVER}.enabled=true',
                       '-c', f'mcp_servers.{SERVER}.command={json.dumps(sys.executable)}',
                       '-c', f'mcp_servers.{SERVER}.args=' + json.dumps(
                           ['-B', str(Path(__file__).resolve()), 'relay', str(binary), str(root)]),
                       '-c', f'mcp_servers.{SERVER}.env_vars=["NO_COLOR"]']
    return selector, full


@contextmanager
def private_server(fixture, config_args):
    socket = fixture.root / 'rpc.sock'
    log_path = fixture.root / 'app-server.log'
    with log_path.open('w') as log:
        server = subprocess.Popen(
            [fixture.codex, 'app-server', '--listen', f'unix://{socket}', *config_args],
            cwd=fixture.project, env=fixture.env, stdout=log, stderr=log,
        )
        try:
            until(socket.exists, 'private Codex App Server socket missing', log_path.read_text)
            yield ['--remote', f'unix://{socket}']
        finally:
            if server.poll() is None:
                server.terminate()
                try:
                    server.wait(timeout=5)
                except subprocess.TimeoutExpired:
                    server.kill()
                    server.wait()


def render_smoke(fixture, server, binary, remote):
    selector, full = start_options(binary, fixture.root)
    config = Path(fixture.env['CODEX_HOME']) / 'config.toml'
    config.write_text(fixture.config(server) + f'''
[mcp_servers.{SERVER}]
command = {json.dumps(str(binary))}
enabled = false
''')

    def check_render(command):
        def tps_segments(row):
            return [value for node in tree_nodes(row['tree']) for value in node['children']
                    if isinstance(value, str) and value.endswith(' TPS')]

        def completed_reads():
            return [row for row in fixture.reads()
                    if row['state'] == 'ready' and row['output'] == 10]

        fixture.start_tui(command)
        fixture.wait_screen('Codex 5h')
        assert ' TPS' not in fixture.capture()
        # Leave the FIFO without a writer, then replace it with a regular auth file.
        fifo = fixture.root / 'bound' / 'auth.json'
        before = len(fixture.reads())
        os.mkfifo(fifo)
        try:
            until(lambda: len(fixture.reads()) >= before + 3, 'status line stopped polling', fixture.capture)
            fixture.wait_screen('Codex 5h')
        finally:
            fifo.unlink()
        fifo.write_text('{}')
        before = len(fixture.reads())
        until(lambda: len(fixture.reads()) >= before + 2, 'polling did not recover after replacing FIFO',
              fixture.capture)

        for count, prompt in enumerate((FIRST, SECOND), 1):
            fixture.send(prompt)
            until(lambda: any(prompt in markers for _, markers in server.observed),
                  f'loopback did not receive {prompt}', fixture.capture)
            until(lambda: fixture.capture().count(ANSWER) >= count,
                  f'loopback answer {count} missing', fixture.capture)
            until(lambda: any((row['output'] or 0) >= count * 5 for row in fixture.reads()),
                  f'output count for turn {count} missing', fixture.capture)
        until(lambda: len(completed_reads()) >= 3, 'missing idle reads after the second turn', fixture.capture)
        completed = completed_reads()
        segments = tps_segments(completed[0])
        assert len(segments) == 1 and re.fullmatch(r'[1-5] TPS', segments[0]), completed[0]
        tps = segments[0]
        assert all(tps_segments(row) == [tps] for row in completed), completed
        fixture.wait_screen(tps)
        fixture.wait_screen(TITLE[:12])
        assert getattr(server, 'title_calls', 0) > 0, 'Codex did not generate a title'

        for width, height in SIZES:
            fixture.tm('resize-window', '-t', 'fixture', '-x', str(width), '-y', str(height))
            time.sleep(.2)
            screen = fixture.capture()
            assert all(text in screen for text in ('Ctx ', 'Cache ', tps, 'Codex 5h', '/ 7d', 'left')), screen
            assert sum(TITLE[:12] in line for line in screen.splitlines()) == 1, screen
        rows = fixture.reads()
        assert all(row['version'] == '0.174.0' and row['error'] is None for row in rows), rows
        assert max(row['ms'] for row in rows) < 600, rows
        for row in rows:
            assert row['tree']['props'] == {'gap': 1, 'wrap': 'wrap', 'justify': 'start'}, row
            assert all('color' not in node['props'] for node in tree_nodes(row['tree'])), row
        assert any(node['props'].get('maxLines') == 1 for row in rows for node in tree_nodes(row['tree'])), rows
        label = 'private App Server + --remote' if remote else '--no-daemon'
        print(f'PASS Codex 0.174.0 {label} | {len(rows)} reads | max '
              f"{max(row['ms'] for row in rows):.2f} ms | auth FIFO replaced | "
              f'{tps} retained while idle | CJK title | five terminal sizes',
              flush=True)

    if remote:
        with private_server(fixture, full) as remote_args:
            check_render([fixture.codex, *remote_args, *selector])
    else:
        check_render([fixture.codex, '--no-daemon', *full])


def harbor_launch_smoke(fixture, server, binary):
    profile = json.loads(fixture.run([binary, 'profiles', 'new', 'Status line fixture']).stdout)
    client = next(client for client in profile['clients'] if client['client'] == 'codex')
    config = Path(client['home']) / 'config.toml'
    config.write_text(fixture.config(server))
    args = [binary, 'new', '--dir', fixture.project, '--profile', profile['id'],
            '--recovery-setup', 'skip', '--status-line', 'harbor']
    fixture.start_tui(args)
    fixture.wait_screen('Codex 5h')
    fixture.send(FIRST)
    fixture.wait_screen(ANSWER)
    fixture.wait_screen(TITLE[:12])
    assert getattr(server, 'title_calls', 0) > 0, 'Codex did not generate a title'
    state = fixture.root / 'harbor'
    session, = json.loads((state / 'sessions.json').read_text())
    assert session['codex_server_pid'] > 0 and session['cli_version'] == 'codex-cli 0.174.0'
    # Codex can expose the App Server through a short-path rendezvous symlink.
    require_socket_path(Path(session['codex_server_socket']).resolve(strict=True))
    snapshot_path = state / 'runtime' / 'codex-statusline' / profile['workspace_id'] / session['id'] / (session['run_token'] + '.json')
    until(snapshot_path.is_file, 'Harbor did not write the current run footer snapshot')
    snapshot = json.loads(snapshot_path.read_text())
    assert snapshot['schema_version'] == 1 and snapshot['run_token'] == session['run_token']
    assert (snapshot_path.stat().st_mode & 0o777) == 0o600 and 'thread_name' not in snapshot
    stub = config.read_text().split(f'[mcp_servers.{SERVER}]', 1)[1]
    assert f'command = {json.dumps(str(binary))}' in stub and 'enabled = false' in stub, stub
    fixture.send('/exit')
    until(lambda: fixture.run(fixture.tmux + ['has-session', '-t', 'fixture'], check=False).returncode != 0,
          'Harbor session did not exit')
    print('PASS Codex 0.174.0 | ah new | isolated Profile stub | automatic title | snapshot | clean exit', flush=True)


def old_client_smoke(fixture, server, binary):
    config = Path(fixture.env['CODEX_HOME']) / 'config.toml'
    config.write_text(fixture.config(server))
    args = [binary, 'new', '--dir', fixture.project, '--recovery-setup', 'skip', '--status-line']
    rejected = fixture.run(args + ['harbor'], check=False)
    expected = 'Harbor status line requires Codex CLI 0.174.0 or later (found 0.172.0)'
    assert rejected.returncode == 1 and not rejected.stdout and expected in rejected.stderr, rejected
    assert not (Path(fixture.env['AGENT_HARBOR_BRIDGE_HOME']) / 'sessions.json').exists()
    config.write_text(fixture.config(server, inherit_provider=True) + f'''status_line_provider = {{server="inherit_fixture",tool="statusline"}}
[mcp_servers.inherit_fixture]
command = {json.dumps(sys.executable)}
args = {json.dumps(['-B', str(Path(__file__).resolve()), 'inherit-provider'])}
''')
    fixture.start_tui(args + ['inherit'])
    fixture.wait_screen('INHERITED_FIXTURE_STATUS')
    assert SERVER not in config.read_text()
    fixture.send('/exit')
    fixture.close()
    config.write_text(fixture.config(server))

    # Bypass Harbor's launch preflight solely to have the real old renderer call the provider.
    _, full = start_options(binary, fixture.root)
    fixture.start_tui([fixture.codex, '--no-daemon', *full])
    until(fixture.reads, 'old renderer did not call resources/read', fixture.capture)
    row = fixture.reads()[0]
    assert row['version'] == '0.172.0' and row['tree'] is None and row['error']['code'] == -32602, row
    assert 'requires rendering client 0.174.0 or later (found 0.172.0)' in row['error']['message'], row
    fixture.wait_screen('/statusline')
    time.sleep(2)
    assert len(fixture.reads()) == 1, 'old renderer continued polling after the MCP error'
    print('PASS Codex 0.172.0 | Harbor launch exit 1 | Inherit renders custom provider | renderer RPC -32602 and polling stops', flush=True)


def executable(path):
    path = Path(path).resolve()
    if not path.is_file() or not os.access(path, os.X_OK):
        raise argparse.ArgumentTypeError(f'expected an executable file: {path}')
    return path


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--binary', required=True, type=executable, help='built Harbor executable')
    parser.add_argument('--codex', required=True, type=executable, help='native Codex 0.174.0 executable')
    parser.add_argument('--old-codex', required=True, type=executable, help='native Codex 0.172.0 executable')
    parser.add_argument('--work-root', type=Path, default=Path('/tmp'),
                        help='existing parent directory for isolated fixture state')
    args = parser.parse_args()
    work_root = args.work_root.resolve()
    if not work_root.is_dir():
        parser.error(f'--work-root must be an existing directory: {work_root}')
    tmux = shutil.which('tmux')
    if not tmux:
        parser.error('tmux is required')
    for codex, expected, test in (
        (args.codex, '0.174.0', lambda f, s: render_smoke(f, s, args.binary, remote=False)),
        (args.codex, '0.174.0', lambda f, s: render_smoke(f, s, args.binary, remote=True)),
        (args.codex, '0.174.0', lambda f, s: harbor_launch_smoke(f, s, args.binary)),
        (args.old_codex, '0.172.0', lambda f, s: old_client_smoke(f, s, args.binary)),
    ):
        with tempfile.TemporaryDirectory(prefix='ah-sl-', dir=work_root) as directory, mock_responses() as server:
            fixture = Fixture(Path(directory).resolve(), codex, tmux)
            try:
                assert fixture.version() == 'codex-cli ' + expected, fixture.version()
                test(fixture, server)
            finally:
                fixture.close()
    print('PASS all fixture processes exited and temporary directories were removed', flush=True)


if __name__ == '__main__':
    if sys.argv[1:2] == ['relay']:
        relay(*sys.argv[2:])
    elif sys.argv[1:] == ['inherit-provider']:
        inherited_provider()
    else:
        main()
