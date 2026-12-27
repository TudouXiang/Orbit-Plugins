"""Offline two-process SmartClash handover checks with disposable data.

python -B tests/smartclash_shared.py --exe ./Orbit.exe --web path/to/SmartClash-Web.exe

Only direct mode can be switched on. A random loopback HTTP server verifies
that the actual listener recovers even while nobody is polling the dashboards.
"""
import argparse
import base64
from concurrent.futures import ThreadPoolExecutor
from contextlib import ExitStack
from http.client import HTTPConnection, HTTPException
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
import os
from pathlib import Path
import secrets
import socket
import subprocess
from tempfile import TemporaryDirectory
from threading import Barrier, Thread
import time

LOOP = '127.0.0.1'
API = '/api/smartclash'
TOKEN = secrets.token_hex(20)
FEED = f"""proxies:
  - {{name: '东京 01', type: ss, server: tokyo.local-fixture.invalid, port: 443, cipher: aes-256-gcm, password: {TOKEN}, udp: true}}
  - {{name: 'Phoenix 02', type: trojan, server: phx.local-fixture.invalid, port: 443, password: {TOKEN}}}
"""
PRIVATE = (TOKEN.encode(), b'local-fixture.invalid', b'"password":', b'"proxy":', b'"url":')


def free_port():
    with socket.socket() as sock:
        sock.bind((LOOP, 0))
        return sock.getsockname()[1]


def request(port, path, body=None, headers=None, timeout=4):
    conn = HTTPConnection(LOOP, port, timeout=timeout)
    try:
        conn.request('POST' if body else 'GET', path, body, headers or {})
        response = conn.getresponse()
        return response.status, response.read()
    finally:
        conn.close()


def eventually(test, operation, timeout=7):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        try:
            if test():
                return
        except (OSError, HTTPException):
            pass
        time.sleep(.08)
    raise AssertionError(f'Timed out waiting for {operation}')


class Host:
    def __init__(self, name, exe, root):
        self.name, self.exe, self.root = name, exe.resolve(), root
        self.proc = None
        self.headers = {'X-Orbit': '1', 'Content-Type': 'application/json'}

    def start(self):
        assert self.proc is None
        self.port = free_port()
        home = str(self.root / 'shared')
        env = dict(os.environ, SMARTCLASH_HOME=home, SMARTCLASH_PORT=str(self.port),
                   SMARTCLASH_MIHOMO=str(self.root / 'absent-core.exe'),
                   XDG_CONFIG_HOME=str(self.root), APPDATA=str(self.root), LOCALAPPDATA=str(self.root))
        self.headers['Origin'] = f'http://{LOOP}:{self.port}'
        if self.name == 'Orbit':
            cfg = self.root / 'services.json'
            if not cfg.exists():
                cfg.write_text('{"services":[]}', encoding='utf-8')
            password = secrets.token_urlsafe(24)
            env.update(ORBIT_PASSWORD=password, ORBIT_SMARTCLASH_HOME=home)
            auth = base64.b64encode(f'orbit:{password}'.encode()).decode()
            self.headers['Authorization'] = 'Basic ' + auth
            flags = ['-port', str(self.port), '-config', str(cfg), '-no-desktop']
        else:
            flags = ['--desktop', '-data', home]
        self.proc = subprocess.Popen(
            [str(self.exe), *flags], env=env, cwd=self.root, stdin=subprocess.PIPE,
            stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
            creationflags=getattr(subprocess, 'CREATE_NO_WINDOW', 0))

        def ready():
            if self.proc.poll() is not None:
                raise RuntimeError(f'{self.name} exited with code {self.proc.returncode}')
            if self.name == 'Web' and request(self.port, '/ready') != (200, b'smartclash-v1'):
                return False
            return request(self.port, API, headers=self.headers)[0] == 200

        eventually(ready, self.name, 20)
        if self.name == 'Orbit':
            assert request(self.port, API, headers={'X-Orbit': '1'})[0] == 401
        else:
            assert request(self.port, API)[0] == 403

    def stop(self):
        proc, self.proc = self.proc, None
        if not proc:
            return
        assert proc.poll() is None, f'{self.name} exited prematurely'
        proc.stdin.close()
        if self.name == 'Orbit':
            proc.terminate()
        try:
            code = proc.wait(timeout=12)
        except subprocess.TimeoutExpired:
            proc.kill()
            proc.wait(timeout=5)
            raise
        if self.name == 'Web':
            assert code == 0, f'Web did not shut down cleanly ({code})'

    def call(self, path=API, expect=200, **payload):
        assert self.proc.poll() is None
        body = json.dumps(payload).encode() if payload else None
        status, data = request(self.port, path, body, self.headers)
        assert not any(v in data for v in PRIVATE), f'{self.name} exposed raw node settings'
        assert status in (expect if isinstance(expect, tuple) else (expect,)), (
            self.name, payload.get('op', path), status)
        return json.loads(data) if status == 200 else None

    def edit(self, state, op, **fields):
        if op == 'switch' and fields['enable']:
            assert state['preferences']['mode'] == 'direct'
        return self.call(op=op, revision=state['revision'], **fields)


def same_config(host, saved):
    actual = host.call()
    for key in ('revision', 'preferences', 'enabled', 'running', 'sources', 'groups', 'members', 'rules'):
        assert actual[key] == saved[key], (host.name, key)
    assert not actual['warning'] and not actual['testing']
    if host.name == 'Web':
        status = host.call('/desktop-status')
        assert status['port'] == saved['preferences']['port'] and status['running'] == saved['running']


def import_feed(a, b, state, name):
    preview = a.edit(state, 'preview', data=FEED, name=name)
    assert preview['sources'][0]['added'] == 2
    same_config(b, state)
    saved = b.edit(state, 'apply', ticket=preview['ticket'])
    assert len(saved['sources']) == 1 + len(state['sources'])
    assert saved['sources'][-1]['name'] == name
    a.edit(state, 'apply', ticket=preview['ticket'], expect=409)
    same_config(a, saved)
    return saved


def concurrent_edit(a, b, state):
    barrier = Barrier(2)

    def rename(host):
        barrier.wait(timeout=4)
        return host.edit(state, 'rename', id=state['sources'][0]['id'],
                         name=host.name, expect=(200, 409))

    with ThreadPoolExecutor(max_workers=2) as pool:
        edits = list(pool.map(rename, (a, b)))
    saved, = [r for r in edits if r]
    assert saved['revision'] != state['revision']
    for host in (a, b):
        same_config(host, saved)
    return saved


class Target(BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_response(200)
        self.end_headers()
        self.wfile.write(self.path.encode())

    def log_message(self, *args):
        pass


def exercise(args, web_first, results):
    with ExitStack() as stack:
        root = Path(stack.enter_context(TemporaryDirectory(prefix='smartclash-shared-')))
        origin = stack.enter_context(ThreadingHTTPServer((LOOP, 0), Target))
        Thread(target=origin.serve_forever, args=(.1,), daemon=True).start()
        stack.callback(origin.shutdown)
        orbit, web = Host('Orbit', args.exe, root), Host('Web', args.web, root)
        a, b = (web, orbit) if web_first else (orbit, web)
        stack.callback(a.stop)
        stack.callback(b.stop)

        def passed(label):
            results.append({'name': f'{a.name} first · {label}', 'status': 'passed'})

        a.start()
        saved = a.call()
        assert not saved['enabled'] and not saved['running'] and not saved['sources']
        assert saved['preferences']['port'] == 17890
        b.start()
        same_config(b, saved)
        passed('shared defaults and access controls')
        saved = import_feed(a, b, saved, '远山')
        saved = import_feed(b, a, saved, '潮汐')
        passed('bidirectional previews, commits, stale writes and redaction')
        saved = concurrent_edit(a, b, saved)
        passed('exactly one writer commits a racing revision')
        group = dict(name='日美混合', style='speed', auto=True, regions=['日本', '美国'], limit=180)
        saved = b.edit(saved, 'groups', groups=[group])
        gid = saved['groups'][0]['id']
        assert len(set(saved['members'][gid])) == 4
        saved = a.edit(saved, 'rules', rules=[dict(site='product.example', groups=[gid])])
        same_config(b, saved)
        trace = b.call(API + '?host=api.product.example')['choice']
        assert trace['group'] == gid and trace['rule'] == 'product.example'
        passed('cross-source group and domain trace')

        port = free_port()

        def probe():
            path = '/' + secrets.token_hex(12)
            url = f'http://{LOOP}:{origin.server_port}{path}'
            return request(port, url, timeout=.5) == (200, path.encode())

        def port_closed():
            with socket.socket() as sock:
                sock.settimeout(.4)
                return sock.connect_ex((LOOP, port)) != 0

        prefs = dict(saved['preferences'], mode='direct', port=port, refresh=False)
        saved = a.edit(saved, 'settings', preferences=prefs)
        saved = b.edit(saved, 'switch', enable=True)
        assert saved['running'] and saved['enabled'] and probe()
        same_config(a, saved)
        same_config(b, saved)
        eventually(lambda: web.call(API + '?live=1')['direct'] > 0, 'live counters')
        live = orbit.call(API + '?live=1')
        assert live['direct'] == web.call(API + '?live=1')['direct'] > 0
        assert not live['failed'] and not live['proxied']
        passed('one direct listener, live counters and desktop status')

        for old, remaining in [(a, b), (b, a)]:
            old.stop()
            # No API requests until real proxied traffic has resumed.
            eventually(probe, remaining.name + ' automatic takeover')
            same_config(remaining, saved)
            old.start()
            same_config(old, saved)
            assert probe()
            passed(remaining.name + ' automatic takeover and peer rejoin')

        b.stop()
        a.stop()
        eventually(port_closed, 'last process exit')
        b.start()
        eventually(probe, 'enabled profile recovery')
        a.start()
        same_config(a, saved)
        same_config(b, saved)
        passed('enabled gateway survives full restart')

        saved = a.edit(saved, 'switch', enable=False)
        assert not saved['enabled'] and not saved['running']
        eventually(port_closed, 'listener shutdown')
        same_config(b, saved)
        b.stop()
        a.stop()
        a.start()
        b.start()
        same_config(a, saved)
        same_config(b, saved)
        assert port_closed()
        passed('disabled gateway stays off after full restart')


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--exe', type=Path, required=True, help='Orbit executable')
    parser.add_argument('--web', type=Path, required=True, help='SmartClash-Web executable')
    parser.add_argument('--report', type=Path, help='JSON test report')
    args = parser.parse_args()
    results = []
    try:
        for web_first in (False, True):
            exercise(args, web_first, results)
    except Exception as error:
        first = 'Web' if web_first else 'Orbit'
        results.append(dict(name=first + ' first · integration', status='failed', message=str(error)))
        raise
    finally:
        if args.report:
            args.report.write_text(json.dumps(results, ensure_ascii=False, indent=2), encoding='utf-8')
    print(f'PASS: {len(results)} offline cross-process checks')


if __name__ == '__main__':
    main()
