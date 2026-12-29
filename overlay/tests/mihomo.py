"""Chrome end-to-end test against a throwaway Orbit and a loopback-only core."""
from argparse import ArgumentParser
from pathlib import Path
import re
import time
from urllib.parse import parse_qs, urlsplit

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
        check_fit('connections')
        source = p.evaluate("async () => (await api('mihomo')).source")
        assert source

        def is_connection(response):
            request = response.request
            return request.method == 'GET' and urlsplit(response.url).path == '/api/mihomo/connections'

        def assert_source_url(response, path):
            url = urlsplit(response.url)
            assert url.path == path, response.url
            assert response.url.count('?') == 1, response.url
            assert url.fragment == '', response.url
            query = parse_qs(url.query, keep_blank_values=True, strict_parsing=True)
            assert query.get('source') == [source], query
            return query

        def connection_page(response, *, search, order):
            assert response.status == 200, response.status
            assert response.request.method == 'GET'
            query = assert_source_url(response, '/api/mihomo/connections')
            assert set(query) == {'source', 'query', 'order', 'limit'}, query
            assert query['query'] == [search], query
            assert query['order'] == [order], query
            assert query['limit'] == ['50'], query
            data = response.json()
            assert data['limit'] == 50, data
            assert data['offset'] == 0, data
            assert len(data.get('connections', [])) <= 50, data
            return data

        # Enable remote data saving through the real settings dialog while the
        # panel is paused, then resume and verify the first server-side window.
        p.click('#mh-pause')
        expect(p.locator('#mh-pause')).to_have_text('已暂停')
        p.click('.tools [data-do=settings]')
        expect(p.locator('dialog [name=lowBandwidth]')).to_have_value('0')
        p.select_option('dialog [name=lowBandwidth]', '1')
        p.click('dialog [type=submit]')
        expect(p.locator('dialog[open]')).to_have_count(0)
        assert p.evaluate("localStorage.orbitLowBandwidth") == '1'
        with p.expect_response(is_connection) as first_info:
            p.click('#mh-pause')
        first = connection_page(first_info.value, search='', order='start')
        assert first['matched'] == 10, first
        assert first['connections'][0]['host'] == 'github.com', first['connections'][0]
        expect(p.locator('.mh-session').first).to_contain_text('github.com')

        # Sorting must be performed by the server for the requested window.
        with p.expect_response(is_connection) as download_info:
            p.select_option('#mh-connection-order', 'download')
        downloaded = connection_page(download_info.value, search='', order='download')
        assert downloaded['matched'] == 10, downloaded
        assert downloaded['connections'][0]['host'] == 'docs.example.net', downloaded['connections'][0]
        expect(p.locator('.mh-session').first).to_contain_text('docs.example.net')

        with p.expect_response(is_connection) as start_info:
            p.select_option('#mh-connection-order', 'start')
        started = connection_page(start_info.value, search='', order='start')
        assert started['matched'] == 10, started
        assert started['connections'][0]['host'] == 'github.com', started['connections'][0]
        expect(p.locator('.mh-session').first).to_contain_text('github.com')

        # Searching stays server-side and returns only the matching connection.
        with p.expect_response(is_connection) as search_info:
            p.fill('#mh-search', 'github.com')
        searched = connection_page(search_info.value, search='github.com', order='start')
        assert searched['matched'] == 1, searched
        assert [row['host'] for row in searched['connections']] == ['github.com'], searched
        expect(p.locator('.mh-session')).to_have_count(1)
        expect(p.locator('.mh-session')).to_contain_text('github.com')

        # Closing the visible row must delete it and trigger a fresh paged read.
        closed_id = p.locator('[data-mh=close]').get_attribute('data-id')
        assert closed_id in core.connections, closed_id
        with p.expect_response(is_connection) as refreshed_info:
            with p.expect_response(
                lambda response: response.request.method == 'POST'
                and urlsplit(response.url).path == '/api/mihomo/close'
            ) as closed_info:
                p.locator('[data-mh=close]').click()
                p.click('dialog [type=submit]')
        assert closed_info.value.status == 200, closed_info.value.status
        assert set(assert_source_url(closed_info.value, '/api/mihomo/close')) == {'source'}
        expect(p.locator('dialog[open]')).to_have_count(0)
        refreshed = connection_page(refreshed_info.value, search='github.com', order='start')
        assert refreshed['matched'] == 0 and not refreshed.get('connections'), refreshed
        assert closed_id not in core.connections, closed_id
        assert any(row[0] == 'DELETE' and row[1] == '/connections/' + closed_id for row in core.writes)
        expect(p.locator('.mh-session')).to_have_count(0)
        expect(p.locator('#mh-connections')).to_contain_text('没有匹配的连接')
        for width in (1280, 390, 320):
            p.set_viewport_size(dict(width=width, height=940))
            assert p.evaluate('document.documentElement.scrollWidth <= innerWidth'), ('low-bandwidth', width)
        p.set_viewport_size(dict(width=1280, height=940))

        # Restore normal refresh before checking pause and full-page reload.
        p.click('.tools [data-do=settings]')
        p.select_option('dialog [name=lowBandwidth]', '0')
        p.click('dialog [type=submit]')
        expect(p.locator('dialog[open]')).to_have_count(0)
        assert p.evaluate("localStorage.orbitLowBandwidth") == '0'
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
              'rules, provider update, low-bandwidth connections, search, sort, close, refresh, '
              'pause and reload, 10 widths')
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
