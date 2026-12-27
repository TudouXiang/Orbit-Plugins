"""Chrome end-to-end test against a throwaway Orbit and a loopback-only core."""
from argparse import ArgumentParser
from pathlib import Path
import re
import time
from urllib.parse import urlsplit

from playwright.sync_api import expect, sync_playwright

from workflow import isolated_server
from mihomo_fixture import controller, SECRET
from wardrobe import snapshot


def exercise(browser, base, auth, core, port, out=None):
    if out:
        out.mkdir(parents=True, exist_ok=True)
    errors = []
    ctx = browser.new_context(reduced_motion='reduce', locale='zh-CN',
                              viewport=dict(width=1440, height=980))
    p = ctx.new_page()
    p.set_default_timeout(8500)
    p.on('pageerror', lambda error: errors.append(str(error)))

    def guard(route):
        r = route.request
        url = urlsplit(r.url)
        if url.netloc != urlsplit(base).netloc:
            return route.abort()
        if r.method != 'GET' and not (url.path.startswith('/api/mihomo/') or url.path == '/api/network/connect'):
            errors.append('unexpected write ' + url.path)
            return route.abort()
        if url.path == '/api/state':
            d = snapshot()
            d['pairedByLogin'] = True
            return route.fulfill(json=d)
        return route.continue_(headers={**r.headers, 'Authorization':auth})

    def check_fit(view):
        for width in (1440, 990, 820, 781, 760, 640, 560, 390, 360, 320):
            p.set_viewport_size(dict(width=width, height=980))
            if out and width in (1440, 390):
                p.screenshot(path=out / f'{view}-{width}.png')
            assert p.evaluate("document.documentElement.scrollWidth <= innerWidth"), (view,width)
        p.set_viewport_size(dict(width=1280,height=940))

    def pane(key):
        p.click(f'[data-mh=tab][data-value={key}]')
        expect(p.locator(f'[data-mh=tab][data-value={key}]')).to_have_attribute('aria-pressed','true')

    ctx.route('**/*', guard)
    try:
        p.goto(base + '/#plugins')
        p.wait_for_selector('.pl-row')
        assert not p.evaluate("performance.getEntriesByType('resource').some(x=>x.name.includes('mihomo.js'))")
        p.click('[data-plugin=mihomo] [data-pl=network]')
        p.wait_for_selector('.mh-welcome')
        p.click('[data-mh=setup]')
        if p.locator('dialog [name=transport]').count():
            p.select_option('dialog [name=transport]','http')
        p.fill('dialog [name=port]', str(port))
        p.fill('dialog [name=secret]', SECRET)
        p.click('dialog [type=submit]')
        p.wait_for_selector('.mh-node')
        expect(p.locator('#mh-title')).to_contain_text('v1.19')
        p.locator('[data-mh=group]').filter(has_text='GLOBAL').click()
        expect(p.locator('#mh-down')).to_contain_text('/s', timeout=10000)
        assert not core.writes
        if out:
            # Wait for actual samples to span the chart, not decorative values.
            expect(p.locator('.mh-caption')).to_have_text(re.compile(r'最近 (?:[2-5]\d|60) 秒'), timeout=40000)
        check_fit('nodes')
        p.fill('#mh-search', '东京')
        expect(p.locator('.mh-node')).to_have_count(2)
        p.select_option('#mh-sort','delay')
        p.click('[data-mh=one][data-name="东京 01"]')
        expect(p.locator('[data-mh=test]')).to_have_text('测速')
        p.click('[data-mh=test]')
        expect(p.locator('[data-mh=test]')).to_have_text('测速')
        assert any('/delay' in x for x in core.reads), core.reads
        p.click('[data-mh=select][data-name="东京 01"]')
        p.click('dialog [type=submit]')
        expect(p.locator('[data-mh=select][data-name="东京 01"]')).to_have_attribute('aria-pressed','true')
        assert core.proxies['GLOBAL']['now'] == '东京 01'
        p.click('[data-mh=mode][data-value=global]')
        p.click('dialog [type=submit]')
        expect(p.locator('[data-mh=mode][data-value=global]')).to_have_attribute('aria-pressed','true')
        assert core.config['mode']=='global'
        pane('config')
        p.locator('[data-field=ipv6]').uncheck()
        p.select_option('[data-field=log-level]', 'warning')
        pane('groups')
        pane('config')
        expect(p.locator('#mh-dirty')).to_contain_text('2')
        if out:
            p.locator('.mh-nav').scroll_into_view_if_needed()
        check_fit('params')
        p.click('[data-mh=submit]')
        expect(p.locator('dialog .mh-diff')).to_have_count(2)
        p.click('dialog [type=submit]')
        expect(p.locator('.mh-save')).to_be_hidden()
        assert core.config['ipv6'] is False and core.config['log-level']=='warning'
        p.locator('summary').filter(has_text='监听端口').click()
        p.fill('[data-field=mixed-port]', '70000')
        p.click('[data-mh=submit]')
        expect(p.locator('dialog[open]')).to_have_count(0)
        p.fill('[data-field=mixed-port]', '7891')
        p.click('[data-mh=submit]')
        p.click('dialog [type=submit]')
        expect(p.locator('.mh-save')).to_be_hidden()
        assert core.config['mixed-port']==7891
        p.click('[data-mh=undo]')
        p.click('dialog [type=submit]')
        expect(p.locator('dialog[open]')).to_have_count(0)
        assert core.config['mixed-port']==7890
        pane('rules')
        p.wait_for_selector('.mh-rule')
        check_fit('rules')
        p.fill('#mh-search','github.com')
        expect(p.locator('#mh-rules')).to_contain_text('github.com')
        pane('providers')
        p.wait_for_selector('.mh-provider')
        check_fit('providers')
        p.locator('.mh-provider').filter(has_text='日常线路').locator('button').click()
        p.click('dialog [type=submit]')
        p.wait_for_selector('.mh-provider')
        expect(p.locator('dialog[open]')).to_have_count(0)
        assert any('日常线路' in row[1] for row in core.writes)
        pane('connections')
        p.wait_for_selector('.mh-session')
        p.select_option('#mh-connection-order','download')
        check_fit('connections')
        p.fill('#mh-search','github.com')
        p.locator('[data-mh=close]').first.click()
        p.click('dialog [type=submit]')
        expect(p.locator('dialog[open]')).to_have_count(0)
        assert any(row[0]=='DELETE' for row in core.writes)
        p.click('#mh-pause')
        time.sleep(0.3)
        first=core.reads.count('/connections')
        time.sleep(2.3)
        assert first==core.reads.count('/connections')
        p.reload()
        p.wait_for_selector('.mh-node')
        expect(p.locator('[data-mh=mode][data-value=global]')).to_have_attribute('aria-pressed','true')
        expect(p.locator('[data-mh=group][aria-pressed=true]')).to_contain_text('GLOBAL')
        assert SECRET not in p.locator('body').inner_text()
        assert not errors,errors
        print('PASS: plugin routing, controller setup, samples, node switch, delay, mode, parameter diff, '
              'rules, provider update, connection close, pause and reload, 10 widths')
    except Exception:
        if out:
            p.screenshot(path=out/'error.png')
        print('page errors',errors)
        raise
    finally:
        ctx.close()


if __name__=='__main__':
    parser=ArgumentParser()
    parser.add_argument('--exe',type=Path,default=Path('Orbit.exe'))
    parser.add_argument('--shots',type=Path)
    args=parser.parse_args()
    with controller() as (port,core), isolated_server(args.exe) as (base,auth,_), sync_playwright() as pw:
        b=pw.chromium.launch(channel='chrome',headless=True)
        try:
            exercise(b,base,auth,core,port,args.shots)
        finally:
            b.close()
