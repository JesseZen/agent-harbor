"""Exercise stopped-session last-screen previews in an isolated Herdr workspace."""

import argparse
import fcntl
import json
import os
from pathlib import Path
import re
import shlex
import shutil
import socket
import subprocess
import sys
import tempfile
import time

from pane_read_probe import until


def verify_native_binary(path: Path, label: str) -> Path:
    resolved = path.resolve()
    if not resolved.is_file():
        raise RuntimeError(f'{label} not found: {resolved}')
    with resolved.open('rb') as stream:
        magic = stream.read(4)
    native_magics = (
        b'\x7fELF',                # Linux ELF
        b'\xcf\xfa\xed\xfe',       # Mach-O 64-bit little-endian
        b'\xfe\xed\xfa\xcf',       # Mach-O 64-bit big-endian
        b'\xce\xfa\xed\xfe',       # Mach-O 32-bit little-endian
        b'\xfe\xed\xfa\xce',       # Mach-O 32-bit big-endian
        b'\xca\xfe\xba\xbe',       # Mach-O fat binary
    )
    if magic not in native_magics:
        raise RuntimeError(f'{label} must be a native executable, got magic {magic!r} at {resolved}')
    return resolved


def exercise(args, root: Path):
    herdr_bin = verify_native_binary(args.herdr, 'herdr')
    harbor_bin = verify_native_binary(args.binary, 'agent-harbor')
    tmux_path = shutil.which('tmux') or '/usr/bin/tmux'
    python_path = Path(sys.executable).resolve()

    env = {
        'PATH': os.pathsep.join(dict.fromkeys([
            str(Path(tmux_path).parent),
            str(python_path.parent),
            '/usr/bin', '/bin', '/usr/sbin', '/sbin',
        ])),
        'SHELL': '/bin/sh',
        'TERM': 'xterm-256color',
        'COLORTERM': 'truecolor',
        'LANG': 'en_US.UTF-8',
        'PS1': 'fixture$ ',
        'GIT_ALLOW_PROTOCOL': 'file',
        'GIT_TERMINAL_PROMPT': '0',
        'AGENT_HARBOR_HERDR_BIN': str(herdr_bin),
    }
    for key in ('HOME', 'XDG_CONFIG_HOME', 'XDG_DATA_HOME', 'XDG_STATE_HOME',
                'XDG_CACHE_HOME', 'XDG_RUNTIME_DIR', 'TMPDIR', 'CODEX_HOME', 'CODEX_SQLITE_HOME'):
        directory = root / key.lower()
        directory.mkdir(mode=0o700)
        env[key] = str(directory)

    harbor = root / 'h'
    harbor.mkdir(mode=0o700)
    ownership = harbor / '.agent-harbor-bridge'
    ownership.write_text('agent-harbor-bridge-state-v1\n')
    ownership.chmod(0o600)
    herdr_dir = harbor / 'herdr'
    herdr_dir.mkdir(mode=0o700)
    for sub in ('config', 'state', 'data', 'cache', 'runtime'):
        (herdr_dir / sub).mkdir(mode=0o700)

    env['AGENT_HARBOR_BRIDGE_HOME'] = str(harbor)

    project = root / 'stopped-preview-fixture'
    project.mkdir()
    subprocess.run(['git', 'init', '-q', '-b', 'fixture-stopped'], cwd=project, env=env, check=True)

    binary = root / 'agent-harbor'
    shutil.copy2(harbor_bin, binary)
    binary.chmod(0o755)

    # Managed Herdr environment matching Harbor's stopHerdr()/managedEnvironment().
    herdr_cfg = herdr_dir / 'config'
    herdr_toml = herdr_cfg / 'herdr.toml'
    herdr_sock = herdr_cfg / 'herdr' / 'sessions' / 'agent-harbor' / 'herdr.sock'
    popup_cmd = shlex.join([str(binary), '_app'])
    herdr_toml.write_text(
        'onboarding = false\n'
        '[update]\nversion_check = false\nmanifest_check = false\n'
        '[session]\nresume_agents_on_restore = false\n'
        '[[keys.command]]\nkey = "prefix+a"\ntype = "popup"\n'
        f'command = {json.dumps(popup_cmd)}\n'
        'description = "Agent Harbor sessions"\nwidth = "80%"\nheight = "80%"\n'
    )

    herdr_env = dict(env)
    herdr_env.update(
        XDG_CONFIG_HOME=str(herdr_cfg),
        XDG_STATE_HOME=str(herdr_dir / 'state'),
        XDG_DATA_HOME=str(herdr_dir / 'data'),
        XDG_CACHE_HOME=str(herdr_dir / 'cache'),
        XDG_RUNTIME_DIR=str(herdr_dir / 'runtime'),
        HERDR_CONFIG_PATH=str(herdr_toml),
    )

    # Synthetic runner mimicking Harbor's `_pane` exit write + agent exit hook on SIGTERM.
    runner_py = root / 'synthetic_runner.py'
    runner_py.write_text(
        'import json, os, signal, socket, sys, time\n'
        'from datetime import datetime, timezone\n'
        'sessions_path, sid, marker, rgb, sock_path, pane_id, stop_delay = sys.argv[1:8]\n'
        'sys.stdout.write("\\033[2J\\033[H\\n")\n'
        'sys.stdout.write(f"\\033[{rgb}m  {marker}\\033[0m\\n\\n")\n'
        'sys.stdout.write("\\033[38;5;215m  中文 · e\\u0301 · 👩‍💻\\033[0m\\n")\n'
        'sys.stdout.write("\\033[38;2;153;199;147m  Step 3/3 ready for review\\033[0m\\n")\n'
        'sys.stdout.flush()\n'
        'def on_term(_sig, _frame):\n'
        '    if stop_delay == "ignore":\n'
        '        return\n'
        '    time.sleep(float(stop_delay))\n'
        '    try:\n'
        '        with socket.socket(socket.AF_UNIX) as c:\n'
        '            c.settimeout(2)\n'
        '            c.connect(sock_path)\n'
        '            c.sendall(json.dumps({"id":"exit","method":"pane.release_agent","params":{"pane_id":pane_id,"source":"stopped-fixture","agent":"codex"}}).encode()+b"\\n")\n'
        '            c.recv(4096)\n'
        '    except Exception:\n'
        '        pass\n'
        '    try:\n'
        '        data = json.loads(open(sessions_path).read())\n'
        '        now = datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")\n'
        '        for rec in data:\n'
        '            if rec.get("id") == sid:\n'
        '                rec["process_group"] = 0\n'
        '                rec["last_exit_at"] = now\n'
        '        tmp = sessions_path + ".tmp"\n'
        '        with open(tmp, "w") as f:\n'
        '            json.dump(data, f)\n'
        '        os.chmod(tmp, 0o600)\n'
        '        os.replace(tmp, sessions_path)\n'
        '    finally:\n'
        '        sys.exit(0)\n'
        'signal.signal(signal.SIGTERM, on_term)\n'
        'while True:\n'
        '    time.sleep(0.2)\n'
    )

    def run(*argv, run_env=None, check=True, timeout=15):
        result = subprocess.run(
            argv, env=run_env or env, cwd=project,
            capture_output=True, text=True, timeout=timeout,
        )
        if check and result.returncode:
            raise RuntimeError(f'{argv} failed ({result.returncode}): {result.stderr or result.stdout}')
        return result.stdout

    def tm(*values, check=True):
        return run(tmux_path, '-f', '/dev/null', '-S', str(root / 'tmux.sock'), *values, check=check)

    def capture(color=False):
        return tm('capture-pane', '-pe' if color else '-p', '-t', 'stopped:0.0')

    def key(*keys):
        tm('send-keys', '-t', 'stopped:0.0', *keys)

    def rpc(method, **params):
        with socket.socket(socket.AF_UNIX) as client:
            client.settimeout(3)
            client.connect(str(herdr_sock))
            client.sendall(json.dumps(dict(id='fixture', method=method, params=params)).encode() + b'\n')
            with client.makefile('rb') as stream:
                data = json.loads(stream.readline(2**22))
        assert 'error' not in data, (method, data)
        return data['result']

    def pane_info(pane):
        return rpc('pane.get', pane_id=pane)['pane']

    def new_tab():
        prior = {item['pane_id'] for item in rpc('pane.list')['panes']}
        rpc('tab.create', cwd=str(project), focus=False)
        return next(item['pane_id'] for item in rpc('pane.list')['panes'] if item['pane_id'] not in prior)

    def send(pane, text):
        rpc('pane.send_input', pane_id=pane, text=text, keys=['Enter'])

    def visible(pane):
        return rpc('pane.read', pane_id=pane, source='visible', format='ansi', strip_ansi=False)['read']['text']

    def report(pane, activity):
        rpc('pane.report_agent', pane_id=pane, source='stopped-fixture', agent='codex', state=activity)

    def popup_size():
        for line in run('/bin/ps', '-Ao', 'tty=,command=').splitlines():
            tty, _, cmd = line.strip().partition(' ')
            if cmd.lstrip() == str(binary) + ' _app':
                with open('/dev/' + tty.removeprefix('/dev/'), 'rb', buffering=0) as terminal:
                    return os.get_terminal_size(terminal.fileno())
        return None

    def save_ansi(label, columns):
        public = capture(True)
        public = public.replace(str(root), '/fixture/isolated'.ljust(len(str(root)), 'x'))
        for private in (socket.gethostname().split('.')[0], os.environ.get('USER', '')):
            if private:
                public = public.replace(private, 'x' * len(private))
        (args.output / f'{label}-{columns}.ansi').write_text(public)

    sessions_file = harbor / 'sessions.json'
    id_alpha = 'a' * 32
    id_beta = 'b' * 32
    id_nosnap = 'c' * 32

    server_proc = None
    server_socket_identity = None

    def owned_server_socket():
        if server_proc is None or server_proc.poll() is not None or not herdr_sock.is_socket():
            return False
        st = herdr_sock.stat()
        return (st.st_dev, st.st_ino) == server_socket_identity

    def start_herdr_server():
        nonlocal server_proc, server_socket_identity
        server_proc = subprocess.Popen(
            [str(herdr_bin), '--session', 'agent-harbor', 'server'],
            env=herdr_env, cwd=project,
            stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
        )
        until(herdr_sock.exists, 'isolated managed Herdr socket')
        st = herdr_sock.stat()
        server_socket_identity = (st.st_dev, st.st_ino)
        # Verify server responds on our fixture socket.
        until(lambda: rpc('pane.list') is not None, 'Herdr RPC ready')
        return server_proc

    def launch_synthetic(sid, name, mode, marker, rgb, run_token, created_at, stop_delay='0'):
        pane = new_tab()
        shell_pgid = until(
            lambda: rpc('pane.process_info', pane_id=pane)['process_info'].get('foreground_process_group_id'),
            name + ' shell pgid',
        )
        send(pane, "set -m; PS1='fixture$ '")
        cmd = (
            f'/usr/bin/env AH_SESSION_RUN_TOKEN={shlex.quote(run_token)} '
            f'{shlex.quote(str(python_path))} {shlex.quote(str(runner_py))} '
            f'{shlex.quote(str(sessions_file))} {shlex.quote(sid)} '
            f'{shlex.quote(marker)} {shlex.quote(rgb)} '
            f'{shlex.quote(str(herdr_sock))} {shlex.quote(pane)} {shlex.quote(stop_delay)}'
        )
        send(pane, cmd)
        until(lambda: marker in visible(pane), marker + ' visible')
        pgid = until(
            lambda: (
                g if (g := rpc('pane.process_info', pane_id=pane)['process_info'].get('foreground_process_group_id'))
                and g != shell_pgid else None
            ),
            name + ' child pgid',
        )
        tab_id = pane_info(pane)['tab_id']
        rpc('tab.rename', tab_id=tab_id, label=name)
        rpc('pane.rename', pane_id=pane, label=name)
        report(pane, 'idle')
        st = herdr_sock.stat()
        rec = dict(
            version=3, id=sid, name=name, working_directory=str(project),
            cli='codex', mode=mode, recovery='ready', started=True,
            created_at=created_at, last_started_at='2026-11-26T00:00:00Z',
            herdr_pane=pane, herdr_tab=tab_id,
            herdr_socket=str(herdr_sock),
            herdr_socket_identity=f'{st.st_dev}:{st.st_ino}',
            run_token=run_token, process_group=pgid,
        )
        if mode == 'magpie':
            rec.update(instance_id='lab', magpie_model='relay/model-b')
        return pane, rec

    try:
        # ---- PHASE 1: Single-session Stop process via real TUI ----
        start_herdr_server()
        tm('new-session', '-d', '-s', 'stopped', '-x', '160', '-y', '45',
           'env', f'XDG_CONFIG_HOME={herdr_cfg}', f'XDG_STATE_HOME={herdr_dir / "state"}',
           f'XDG_DATA_HOME={herdr_dir / "data"}', f'XDG_CACHE_HOME={herdr_dir / "cache"}',
           f'XDG_RUNTIME_DIR={herdr_dir / "runtime"}', f'HERDR_CONFIG_PATH={herdr_toml}',
           f'AGENT_HARBOR_BRIDGE_HOME={harbor}', f'AGENT_HARBOR_HERDR_BIN={herdr_bin}',
           str(herdr_bin), '--session', 'agent-harbor')
        prior = until(lambda: rpc('pane.list')['panes'], 'initial pane')[0]['pane_id']
        send(prior, "printf '\\033[2J\\033[H'; exec /bin/sleep 300")

        _, rec_alpha = launch_synthetic(
            id_alpha, 'Alpha build', 'local', 'ALPHA-STOPPED-FRAME', '38;2;110;225;201',
            'run-alpha-1', '2026-11-26T00:02:00Z',
        )
        _, rec_beta = launch_synthetic(
            id_beta, 'Beta review', 'magpie', 'BETA-STOPPED-FRAME', '38;5;214',
            'run-beta-1', '2026-11-26T00:01:00Z',
        )
        rec_nosnap = dict(
            version=3, id=id_nosnap, name='NoSnap fixture', working_directory=str(project),
            cli='codex', mode='local', recovery='ready', started=True,
            created_at='2026-11-25T00:00:00Z', last_exit_at='2026-11-25T12:00:00Z',
            run_token='run-nosnap-1', herdr_pane='pane-old', herdr_tab='tab-old',
            herdr_socket=str(herdr_sock), herdr_socket_identity='999:999',
        )
        sessions_file.write_text(json.dumps([rec_alpha, rec_beta, rec_nosnap]))
        sessions_file.chmod(0o600)

        # Also add an External agent pane that must NEVER be persisted.
        ext_pane = new_tab()
        send(ext_pane, "printf '\\033[2J\\033[H\\n  EXTERNAL-UNMANAGED\\n'; exec /bin/sleep 300")
        until(lambda: 'EXTERNAL-UNMANAGED' in visible(ext_pane), 'external visible')
        report(ext_pane, 'idle')

        # Verify Harbor sees both managed runs verified.
        def both_verified():
            views = json.loads(run(str(binary), 'sessions', '--json', '--full', '--all', run_env=env).strip())
            return all(
                any(v['id'] == sid and v['runtime'].get('run_verified') for v in views)
                for sid in (id_alpha, id_beta)
            )
        until(both_verified, 'both managed runs verified')

        # Open Harbor popup and stop Alpha via Stop process (s -> Enter).
        key('C-b', 'a')
        until(lambda: 'ALPHA-STOPPED-FRAME' in capture(), 'Alpha live preview')
        wide_inner = until(popup_size, 'wide popup size')

        key('s')
        until(lambda: 'Harbor › Stop process' in capture(), 'stop confirmation')
        time.sleep(0.3)
        key('Enter')

        # After stop completes, Alpha moves to Stopped and displays its captured colored screen!
        snap_alpha = harbor / 'stopped-previews' / f'{id_alpha}.json'
        until(snap_alpha.exists, 'Alpha stopped snapshot file')
        assert (snap_alpha.stat().st_mode & 0o777) == 0o600, oct(snap_alpha.stat().st_mode)
        until(
            lambda: 'ALPHA-STOPPED-FRAME' in capture() and 'Last screen · ' in capture(),
            'Alpha stopped preview rendered after Stop process',
        )
        ansi_single = capture(True)
        assert '38;2;110;225;201' in ansi_single or '110;225;201' in ansi_single, 'TrueColor lost in stopped preview'
        save_ansi('stopped-single', 160)

        # Close popup before workspace stop.
        key('q')
        until(lambda: popup_size() is None, 'popup closed')

        # ---- PHASE 2: Whole-workspace `ah stop` and reopen ----
        # Start a new run for Alpha so BOTH Alpha and Beta are running before `ah stop`.
        _, rec_alpha2 = launch_synthetic(
            id_alpha, 'Alpha build', 'local', 'ALPHA-WORKSPACE-FRAME', '38;2;128;216;207',
            'run-alpha-2', '2026-11-26T00:02:00Z',
        )
        cur = json.loads(sessions_file.read_text())
        cur = [rec_alpha2 if r['id'] == id_alpha else r for r in cur]
        sessions_file.write_text(json.dumps(cur))
        sessions_file.chmod(0o600)
        until(both_verified, 'both managed runs verified before ah stop')

        # Record fixture server PID before running `ah stop`.
        old_pid = server_proc.pid
        assert server_proc.poll() is None

        # Run real `agent-harbor stop`!
        assert owned_server_socket(), 'fixture Herdr socket changed before workspace stop'
        run(str(binary), 'stop', run_env=env, timeout=20)
        server_proc.wait(timeout=10)
        server_proc = None

        # Verify snapshots exist for Alpha and Beta, NOT for External or NoSnap.
        snap_dir = harbor / 'stopped-previews'
        saved_files = sorted(p.name for p in snap_dir.iterdir())
        assert saved_files == sorted([f'{id_alpha}.json', f'{id_beta}.json']), saved_files
        assert 'ALPHA-WORKSPACE-FRAME' in (snap_dir / f'{id_alpha}.json').read_text()
        assert 'BETA-STOPPED-FRAME' in (snap_dir / f'{id_beta}.json').read_text()

        # Verify `sessions --json` (both compact and full) never leaks preview content.
        exported = run(str(binary), 'sessions', '--json', run_env=env) + run(str(binary), 'sessions', '--json', '--full', '--all', run_env=env)
        assert 'ALPHA-WORKSPACE-FRAME' not in exported and 'BETA-STOPPED-FRAME' not in exported

        # Reopen fresh Herdr workspace on the same Harbor state dir!
        tm('kill-server', check=False)
        start_herdr_server()
        assert server_proc.pid != old_pid and server_proc.poll() is None, (old_pid, server_proc.pid)
        assert rpc('agent.list').get('agents') == [], 'expected no live agents on freshly restarted Herdr server'
        tm('new-session', '-d', '-s', 'stopped', '-x', '160', '-y', '45',
           'env', f'XDG_CONFIG_HOME={herdr_cfg}', f'XDG_STATE_HOME={herdr_dir / "state"}',
           f'XDG_DATA_HOME={herdr_dir / "data"}', f'XDG_CACHE_HOME={herdr_dir / "cache"}',
           f'XDG_RUNTIME_DIR={herdr_dir / "runtime"}', f'HERDR_CONFIG_PATH={herdr_toml}',
           f'AGENT_HARBOR_BRIDGE_HOME={harbor}', f'AGENT_HARBOR_HERDR_BIN={herdr_bin}',
           str(herdr_bin), '--session', 'agent-harbor')
        prior2 = until(lambda: rpc('pane.list')['panes'], 'reopened initial pane')[0]['pane_id']
        until(lambda: 'agents' in capture(), 'reopened Herdr client attached')
        time.sleep(0.3)
        send(prior2, "printf '\\033[2J\\033[H'; exec /bin/sleep 300")

        key('C-b', 'a')
        until(lambda: popup_size() is not None, 'reopened Harbor popup')
        until(
            lambda: 'ALPHA-WORKSPACE-FRAME' in capture() and 'Last screen · ' in capture(),
            'Alpha workspace-stop snapshot after reopen',
        )
        save_ansi('stopped-reopen-alpha', 160)

        # Move to Beta -> displays Beta's distinct colored snapshot!
        key('j')
        until(
            lambda: 'BETA-STOPPED-FRAME' in capture() and 'Last screen · ' in capture(),
            'Beta workspace-stop snapshot after reopen',
        )
        assert 'ALPHA-WORKSPACE-FRAME' not in capture()
        save_ansi('stopped-reopen-beta', 160)

        # Move to NoSnap -> displays existing "Terminal stopped", zero leakage!
        key('j')
        until(lambda: 'Terminal stopped' in capture(), 'NoSnap Terminal stopped')
        assert 'Last screen' not in capture() and 'BETA-STOPPED-FRAME' not in capture()

        # Fast switch Up/Down/Up -> ends cleanly on Beta with zero cross-bleed.
        key('Up', 'Up', 'Down', 'Up')
        until(lambda: 'ALPHA-WORKSPACE-FRAME' in capture(), 'fast switch lands on Alpha')
        assert 'BETA-STOPPED-FRAME' not in capture()

        # ---- PHASE 3: New run without capture & pane reuse must NOT show old screen ----
        cur = json.loads(sessions_file.read_text())
        for r in cur:
            if r['id'] == id_alpha:
                r['run_token'] = 'run-alpha-3-crashed'
                r['process_group'] = 0
                r['last_exit_at'] = '2026-11-26T00:05:00Z'
            if r['id'] == id_nosnap:
                # Point NoSnap at Beta's old pane/socket to simulate pane reuse.
                r['herdr_pane'] = rec_beta['herdr_pane']
                r['herdr_tab'] = rec_beta['herdr_tab']
                r['herdr_socket_identity'] = rec_beta['herdr_socket_identity']
        sessions_file.write_text(json.dumps(cur))
        sessions_file.chmod(0o600)

        key('r')
        until(
            lambda: 'Terminal stopped' in capture() and 'ALPHA-WORKSPACE-FRAME' not in capture(),
            'new run must not reuse old snapshot',
        )

        # Check NoSnap with reused pane coordinates still shows Terminal stopped.
        key('j')
        until(lambda: '> ◇ Beta review' in capture() or '> ■ Beta review' in capture(), 'moved to Beta')
        key('j')
        until(lambda: '> ■ NoSnap fixture' in capture() and 'Terminal stopped' in capture(), 'pane reuse rejected')
        assert 'BETA-STOPPED-FRAME' not in capture()

        # ---- PHASE 4: Delete Beta via TUI (x -> Enter) removes its snapshot file ----
        key('k')
        until(lambda: 'BETA-STOPPED-FRAME' in capture(), 'back on Beta before remove')
        key('x')
        until(lambda: 'Harbor › Remove record' in capture(), 'remove confirmation')
        time.sleep(0.3)
        key('Enter')
        until(lambda: not (snap_dir / f'{id_beta}.json').exists(), 'Beta snapshot removed on delete')

        # ---- PHASE 5: Resize to narrow sizes and record actual popup dimensions ----
        dimensions = [(160, 45, *wide_inner)]
        for columns, rows in ((100, 30), (80, 24), (60, 24)):
            prev = popup_size()
            tm('resize-window', '-t', 'stopped:0', '-x', str(columns), '-y', str(rows))
            inner = until(lambda: (c if (c := popup_size()) and c != prev else None), f'resize {columns}x{rows}')
            time.sleep(0.25)
            frame = capture()
            assert 'Last screen' not in frame and 'BETA-STOPPED-FRAME' not in frame, (columns, rows)
            save_ansi('stopped-narrow', columns)
            dimensions.append((columns, rows, *inner))

        (args.output / 'dimensions.json').write_text(json.dumps(dimensions))

        # ---- PHASE 6: Stop and remove managed live records across popup widths ----
        history = Path(env['CODEX_HOME']) / 'sessions' / 'fixture.jsonl'
        history.parent.mkdir()
        history.write_text('{"fixture":"saved conversation"}\n')
        original_history = history.read_bytes()
        remove_id = 'd' * 32
        name = 'Remove fixture'

        def live_remove_row(activity):
            prefix = name[:10]
            return any((name in line or prefix in line) and activity.title() in line for line in capture().splitlines())

        def filter_remove_fixture():
            key('/')
            tm('send-keys', '-t', 'stopped:0.0', '-l', name)
            key('Enter')

        def open_remove_fixture(token, stop_delay, activity, from_target=False):
            pane, record = launch_synthetic(
                remove_id, name, 'local', 'STOP-REMOVE-FRAME', '38;5;76',
                token, '2026-11-26T00:03:00Z', stop_delay=stop_delay,
            )
            current = json.loads(sessions_file.read_text())
            sessions_file.write_text(json.dumps([*current, record]))
            report(pane, activity)
            if from_target:
                key('q')
                until(lambda: popup_size() is None, 'close popup before focusing target')
                rpc('pane.focus', pane_id=pane)
                until(lambda: pane_info(pane)['focused'], 'stop target focused')
                key('C-b', 'a')
                until(lambda: popup_size() is not None, 'popup opened from target pane')
                filter_remove_fixture()
            key('r')
            until(lambda: live_remove_row(activity), 'live remove target in Sessions')
            key('x')
            until(lambda: 'Harbor › Stop and remove' in capture(), 'stop and remove confirmation')
            return record

        filter_remove_fixture()
        for columns, rows, inner_width, inner_height in dimensions:
            inner = (inner_width, inner_height)
            if popup_size() != inner:
                tm('resize-window', '-t', 'stopped:0', '-x', str(columns), '-y', str(rows))
                until(lambda: popup_size() == inner, f'resize {columns}x{rows}')

            from_target = columns == 160
            record = open_remove_fixture(f'run-remove-{columns}', '1.0', 'working', from_target=from_target)
            frame = capture()
            popup_lines = []
            popup_left = -1
            for line in frame.splitlines():
                if '┌popup' in line:
                    popup_left = line.index('┌popup')
                    continue
                if popup_left >= 0:
                    if '└' in line[popup_left:] and '┘' in line[popup_left:]:
                        break
                    right_bar = line.rfind('│')
                    if right_bar > popup_left:
                        popup_lines.append(line[popup_left + 1:right_bar])
            popup_text = ' '.join(' '.join(popup_lines).split())
            for value in ('Working', 'interrupt the current task', 'conversation history is kept', 'Cancel'):
                assert value in popup_text, (columns, value, frame)
            assert 'this popup' not in popup_text, (columns, frame)
            save_ansi('stop-remove-confirm', columns)

            key('Escape')
            until(lambda: live_remove_row('working'), 'cancel returns to live row')
            os.killpg(record['process_group'], 0)
            assert any(r['id'] == remove_id for r in json.loads(sessions_file.read_text()))

            key('x')
            until(lambda: 'Harbor › Stop and remove' in capture(), 'reopen confirmation')
            time.sleep(0.25)
            # Real runners can hold their launch lock after writing the exit record.
            with (harbor / f'running-{remove_id}.lock').open('a') as lock:
                fcntl.flock(lock, fcntl.LOCK_EX)
                key('Enter')
                until(lambda: 'Stopping…' in capture(), 'stop progress')
                assert any(r['id'] == remove_id for r in json.loads(sessions_file.read_text()))
                save_ansi('stop-remove-progress', columns)
                until(
                    lambda: any(r['id'] == remove_id and not r.get('process_group')
                                for r in json.loads(sessions_file.read_text())),
                    'runner recorded exit',
                )
                time.sleep(0.35)
                assert 'Stopping…' in capture(), 'removal must wait for the runner lock'
            until(lambda: all(r['id'] != remove_id for r in json.loads(sessions_file.read_text())), 'record removed')
            if from_target:
                until(lambda: popup_size() is None, 'target pane close also closed its host popup')
            else:
                until(
                    lambda: popup_size() is not None and f'Stopped and removed {name}.' in capture(),
                    'popup stayed open on Sessions with removal notice',
                )
            assert all(p['pane_id'] != record['herdr_pane'] for p in rpc('pane.list')['panes'])
            assert not (snap_dir / f'{remove_id}.json').exists()
            assert history.read_bytes() == original_history
            try:
                os.killpg(record['process_group'], 0)
            except ProcessLookupError:
                pass
            else:
                raise AssertionError('removed fixture process is still running')
            save_ansi('stop-remove-success', columns)
            if from_target:
                rpc('pane.focus', pane_id=prior2)
                key('C-b', 'a')
                until(lambda: popup_size() is not None, 'reopen Sessions on surviving pane')
                filter_remove_fixture()

        record = open_remove_fixture('run-remove-timeout', 'ignore', 'idle')
        assert 'Idle' in capture() and 'interrupt the current task' not in capture()
        time.sleep(0.25)
        key('Enter')
        until(lambda: 'The Harbor record was kept.' in capture(), 'failed stop retains record')
        assert 'still closing' in ' '.join(capture().split())
        assert any(r['id'] == remove_id for r in json.loads(sessions_file.read_text()))
        os.killpg(record['process_group'], 0)
        assert history.read_bytes() == original_history
        save_ansi('stop-remove-error', 60)
        key('Escape')
        until(lambda: live_remove_row('idle'), 'return to retained row')

        key('q')
        until(lambda: popup_size() is None, 'close timeout result')
        remove_id = 'e' * 32
        name = 'Busy pane fixture'
        key('C-b', 'a')
        until(lambda: popup_size() is not None, 'reopen on surviving pane')
        filter_remove_fixture()
        record = open_remove_fixture('run-remove-busy', '0.15', 'idle')
        time.sleep(0.25)
        pane = record['herdr_pane']
        with (harbor / f'running-{remove_id}.lock').open('a') as lock:
            fcntl.flock(lock, fcntl.LOCK_EX)
            key('Enter')
            until(lambda: any(r['id'] == remove_id and not r.get('process_group')
                              for r in json.loads(sessions_file.read_text())), 'target exited')
            send(pane, "printf 'other-%s\\n' ready; /bin/sleep 60")
            until(lambda: 'other-ready' in visible(pane), 'new foreground work')
        until(lambda: 'The Harbor record was kept.' in capture(), 'busy pane protected')
        assert pane in {p['pane_id'] for p in rpc('pane.list')['panes']}
        assert any(r['id'] == remove_id for r in json.loads(sessions_file.read_text()))

        print(
            'PASS stopped-preview and stop-and-remove real Herdr gate; outer->inner dimensions:',
            dimensions,
            flush=True,
        )
    except Exception:
        try:
            save_ansi('failure', 160)
        except Exception:
            pass
        raise
    finally:
        tm('kill-server', check=False)
        if server_proc is not None:
            if owned_server_socket():
                subprocess.run(
                    [str(herdr_bin), '--session', 'agent-harbor', 'session', 'stop', 'agent-harbor'],
                    env=herdr_env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=10,
                )
            if server_proc.poll() is None:
                server_proc.terminate()
            try:
                server_proc.wait(timeout=10)
            except subprocess.TimeoutExpired:
                server_proc.kill()


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    for option in ('binary', 'herdr', 'output'):
        parser.add_argument('--' + option, type=lambda v: Path(v).resolve(), required=True)
    args = parser.parse_args()
    args.output.mkdir(parents=True, exist_ok=True)
    tmp_root = Path('/tmp').resolve()
    with tempfile.TemporaryDirectory(prefix='ah-sp-real-', dir=str(tmp_root)) as tmp:
        exercise(args, Path(tmp).resolve())
