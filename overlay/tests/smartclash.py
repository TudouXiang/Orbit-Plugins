"""Exercise the shared SmartClash UI using fresh Orbit and Web host profiles.

python -B tests/smartclash.py --exe ./Orbit.exe --desktop path/to/SmartClash-Web.exe

Either executable may be omitted to test one host. --desktop supplies the web
backend started by the desktop shell, not the graphical desktop executable.
Only explicitly allowed, offline API actions can reach either server.
"""
import argparse
from contextlib import contextmanager
from http.client import HTTPConnection
import json
import os
from pathlib import Path
import socket
import subprocess
from tempfile import TemporaryDirectory
import time
from urllib.parse import urlsplit

from playwright.sync_api import expect, sync_playwright

from wardrobe import snapshot
from workflow import isolated_server

API = '/api/smartclash'
WIDTHS = (1440, 1024, 820, 781, 768, 640, 560, 390, 360, 320)
TOKEN = 'test-only-not-for-display'
FAR = f"""proxies:
  - {{name: '东京 01', type: ss, server: tokyo.fixture.invalid, port: 443, cipher: aes-256-gcm, password: {TOKEN}, udp: true}}
  - {{name: 'Phoenix 01', type: trojan, server: phx.fixture.invalid, port: 443, password: {TOKEN}}}
  - {{name: '香港 01', type: ss, server: hk.fixture.invalid, port: 443, cipher: aes-256-gcm, password: {TOKEN}, udp: true}}
"""
NEAR = f"""proxies:
  - {{name: '大阪 02', type: ss, server: osaka.fixture.invalid, port: 8443, cipher: aes-256-gcm, password: {TOKEN}, udp: true}}
  - {{name: '洛杉矶 02', type: trojan, server: lax.fixture.invalid, port: 8443, password: {TOKEN}}}
  - {{name: '新加坡 02', type: ss, server: sg.fixture.invalid, port: 8443, cipher: aes-256-gcm, password: {TOKEN}, udp: true}}
"""


@contextmanager
def standalone(exe):
    """Run the Go desktop backend in a throwaway home, off the usual port."""
    with TemporaryDirectory(prefix='smartclash-web-') as folder:
        with socket.socket() as reservation:
            reservation.bind(('127.0.0.1', 0))
            port = reservation.getsockname()[1]
        env = dict(os.environ, SMARTCLASH_HOME=folder, SMARTCLASH_PORT=str(port),
                   SMARTCLASH_MIHOMO=str(Path(folder) / 'absent-core.exe'))
        proc = subprocess.Popen([str(exe.resolve()), '--desktop'], env=env, cwd=folder,
                                stdin=subprocess.PIPE, stdout=subprocess.DEVNULL,
                                stderr=subprocess.DEVNULL,
                                creationflags=getattr(subprocess, 'CREATE_NO_WINDOW', 0))
        try:
            deadline = time.monotonic() + 18
            while time.monotonic() < deadline:
                if proc.poll() is not None:
                    raise RuntimeError(f'SmartClash Web exited with code {proc.returncode}')
                conn = HTTPConnection('127.0.0.1', port, timeout=1)
                try:
                    conn.request('GET', '/ready')
                    res = conn.getresponse()
                    if res.status == 200 and res.read().strip() == b'smartclash-v1':
                        break
                except OSError:
                    time.sleep(.07)
                finally:
                    conn.close()
            else:
                raise RuntimeError('SmartClash Web did not start')
            yield f'http://127.0.0.1:{port}', None
        finally:
            proc.stdin.close()
            try:
                proc.wait(timeout=12)
            except subprocess.TimeoutExpired:
                proc.terminate()
                proc.wait(timeout=5)
                raise AssertionError('Web host failed to stop on desktop EOF')


@contextmanager
def orbit(exe):
    with isolated_server(exe) as (base, auth, _):
        yield base, auth


def exercise(browser, base, auth, host, out, functional):
    errors, writes = [], []
    ctx = browser.new_context(viewport=dict(width=1440, height=1000),
                              reduced_motion='reduce', locale='zh-CN', service_workers='block')
    ctx.set_default_timeout(16000)
    ctx.set_default_navigation_timeout(45000)
    page = ctx.new_page()
    page.on('pageerror', lambda e: errors.append(str(e)))

    def guard(route):
        req = route.request
        url = urlsplit(req.url)
        if url.scheme != 'http' or url.netloc != urlsplit(base).netloc:
            # Disallow every external request, including browser environment
            # injected scripts. The latter do not originate in the app.
            if not (req.resource_type == 'script' and url.hostname == 'gc.kis.v2.scr.kaspersky-labs.com'):
                errors.append('unexpected off-origin request blocked')
            return route.abort()
        if req.method != 'GET':
            if req.method != 'POST' or url.path != API:
                errors.append('unapproved operation blocked')
                return route.abort()
            data = req.post_data_json
            op = data.get('op')
            if op not in {'preview', 'apply', 'groups', 'rules'}:
                errors.append('blocked SmartClash operation ' + str(op))
                return route.abort()
            if op == 'preview' and (data.get('id') or data.get('data', '').strip() not in
                                    (FAR.strip(), NEAR.strip())):
                errors.append('only synthetic pasted subscriptions are permitted')
                return route.abort()
            writes.append(op)
        if auth and url.path == '/api/state':
            fake = snapshot()
            fake['pairedByLogin'] = True
            return route.fulfill(json=fake)
        if url.path.startswith('/api/') and url.path != API:
            errors.append('unexpected endpoint ' + url.path)
            return route.abort()
        headers = {**req.headers, 'authorization': auth} if auth else req.headers
        return route.continue_(headers=headers)

    def inspect():
        st = page.evaluate("""async () => {
          const res = await fetch('/api/smartclash', {headers: {'X-Orbit': '1'}})
          if (!res.ok) throw Error('Unexpected SmartClash API status ' + res.status)
          return res.json()
        }""")
        serialized = json.dumps(st)
        assert not any(secret in serialized for secret in
                       (TOKEN, 'fixture.invalid', '"password":', '"proxy":', '"url":'))
        assert not st['running'] and not st['enabled'] and not st['testing']
        return st

    def fitting(label, widths=WIDTHS, save=True):
        if functional:
            return
        for width in widths:
            page.set_viewport_size(dict(width=width, height=1000))
            page.evaluate('() => new Promise(resolve => requestAnimationFrame(() => resolve(true)))')
            assert page.evaluate('document.documentElement.scrollWidth <= innerWidth + 1'), (host, label, width)
            assert page.evaluate("""[...document.querySelectorAll('dialog[open]')].every(
                d => d.scrollWidth <= d.clientWidth + 2 && d.getBoundingClientRect().right <= innerWidth+1)"""), (host, label, width)
            if out and save and width in (1440, 390):
                page.screenshot(path=out / f'{host}-{label}-{width}.png')
        page.set_viewport_size(dict(width=1440, height=1000))

    def tab(key):
        page.locator(f'[data-sc=tab][data-id="{key}"]').first.click()

    def submit(op):
        def wanted(res):
            req = res.request
            return (req.method == 'POST' and urlsplit(res.url).path == API and
                    req.post_data_json.get('op') == op)
        with page.expect_response(wanted) as response:
            page.locator('dialog[open] [type=submit]').last.click()
        assert response.value.ok, (host, op, response.value.status)
        payload = response.value.text()
        assert TOKEN not in payload and 'fixture.invalid' not in payload, 'unredacted API response'

    def add_source(name, data, count):
        page.locator('[data-sc=import]:visible').first.click()
        page.locator('dialog[open] textarea[name=data]').fill(data)
        page.locator('dialog[open] input[name=name]').fill(name)
        submit('preview')
        assert len(inspect()['sources']) == count - 1
        expect(page.locator('dialog[open]')).to_contain_text(name)
        expect(page.locator('dialog[open] textarea[name=data]')).to_have_count(0)
        submit('apply')
        expect(page.locator('dialog[open]')).to_have_count(0)
        assert len(inspect()['sources']) == count

    ctx.route('**/*', guard)
    try:
        page.goto(base + ('/#smartclash' if auth else '/'), wait_until='domcontentloaded')
        page.wait_for_selector('.sc-app')
        assert not inspect()['sources']
        assert not writes
        fitting('empty', (1440, 390, 320), save=False)
        page.locator('[data-sc=demo]').first.click()
        expect(page.locator('#sc-out')).to_contain_text('东京')
        checks = page.locator('.sc-sim input[type=checkbox]')
        checks.nth(0).uncheck()
        expect(page.locator('#sc-out')).to_contain_text('凤凰城')
        checks.nth(1).uncheck()
        expect(page.locator('#sc-out')).to_contain_text('新加坡')
        checks.nth(2).uncheck()
        expect(page.locator('#sc-out')).to_contain_text('没有达标')
        page.locator('dialog[open] [type=submit]').click()
        expect(page.locator('dialog[open]')).to_have_count(0)
        assert not writes
        add_source('远山', FAR, 1)
        tab('sources')
        add_source('潮汐', NEAR, 2)
        tab('groups')
        page.locator('[data-sc=new]').first.click()
        dialog = page.locator('dialog[open]')
        dialog.locator('input[name=name]').fill('日美混合')
        for region in ('日本', '美国'):
            dialog.locator('[data-sc=chip][data-key=regions]').filter(has_text=region).first.click()
        expect(dialog.locator('#sc-match')).to_contain_text('4 个节点')
        # Explicit exclusions and inclusions are independent of automatic
        # region filters. Clear both overrides before persisting this group.
        dialog.locator('.sc-pick').filter(has_text='东京').click()
        expect(dialog.locator('#sc-match')).to_contain_text('3 个节点')
        dialog.locator('.sc-pick').filter(has_text='香港').click()
        expect(dialog.locator('#sc-match')).to_contain_text('4 个节点')
        expect(dialog.locator('.sc-pick').filter(has_text='香港')).to_contain_text('手动加入')
        dialog.locator('[data-sc=reset]').click()
        expect(dialog.locator('.sc-pick').filter(has_text='东京').locator('input')).to_be_checked()
        expect(dialog.locator('.sc-pick').filter(has_text='香港').locator('input')).not_to_be_checked()
        fitting('editor', (1440, 390, 320))
        submit('groups')
        expect(dialog).to_have_count(0)
        saved = inspect()
        group = next(g for g in saved['groups'] if g['name'] == '日美混合')
        assert set(group['regions']) == {'日本', '美国'}
        expected = {n['id'] for source in saved['sources'] for n in source['nodes']
                    if n['region'] in ('日本', '美国')}
        assert len(expected) == 4 and expected == set(saved['members'][group['id']])
        expect(page.locator('.sc-node')).to_have_count(4)
        page.locator('#sc-search').fill('潮汐')
        expect(page.locator('.sc-node')).to_have_count(2)
        page.locator('#sc-search').fill('')
        tab('rules')
        page.locator('[data-sc=rule]').first.click()
        dialog.locator('[name=site]').fill('product.example')
        submit('rules')
        expect(dialog).to_have_count(0)
        saved = inspect()
        assert saved['rules'] == [{'site': 'product.example', 'groups': [group['id']]}]
        assert writes == ['preview', 'apply', 'preview', 'apply', 'groups', 'rules']
        page.reload(wait_until='domcontentloaded')
        page.wait_for_selector('.sc-app')
        tab('groups')
        expect(page.locator('.sc-group').filter(has_text='日美混合').first).to_be_visible()
        assert inspect()['revision'] == saved['revision']
        for key in ('groups', 'sources', 'rules', 'trace', 'settings'):
            tab(key)
            if key == 'trace':
                trace = page.locator('#sc-trace')
                trace.locator('[name=host]').fill('device.ts.net')
                trace.locator('[type=submit]').click()
                expect(page.locator('#sc-answer')).to_contain_text('仅直连')
                trace.locator('[name=host]').fill('api.product.example')
                trace.locator('[type=submit]').click()
                expect(page.locator('#sc-answer')).to_contain_text('product.example')
                expect(page.locator('#sc-answer')).to_contain_text('日美混合')
            assert TOKEN not in page.locator('body').inner_text()
            fitting(key)
        assert not errors, errors
        assert not inspect()['enabled']
        widths = '' if functional else f'{len(WIDTHS)} widths, '
        print(f'PASS {host} import preview, redaction, mixed group, persistence, rules, '
              f'fallback simulation, trace, five tabs, {widths}offline-only API')
    except Exception:
        if out:
            page.screenshot(path=out / f'{host}-error.png')
        print(host, 'page errors', errors)
        raise
    finally:
        ctx.close()


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--exe', type=Path, help='Orbit executable')
    parser.add_argument('--desktop', type=Path, help='SmartClash-Web executable')
    parser.add_argument('--shots', type=Path)
    parser.add_argument('--functional', action='store_true', help='Skip viewport checks')
    args = parser.parse_args()
    if not args.exe and not args.desktop:
        parser.error('specify at least one --exe or --desktop host')
    if args.shots:
        args.shots.mkdir(parents=True, exist_ok=True)
    with sync_playwright() as pw:
        browser = pw.chromium.launch(channel='chrome', headless=True,
                                     args=['--no-proxy-server', '--disable-background-networking'])
        try:
            for host, exe, start in [('orbit', args.exe, orbit), ('app', args.desktop, standalone)]:
                if exe:
                    with start(exe) as (base, auth):
                        exercise(browser, base, auth, host, args.shots, args.functional)
        finally:
            browser.close()


if __name__ == '__main__':
    main()
