"""Plugin UI regression. Runs in a disposable config, no system control or external requests."""
from pathlib import Path
import argparse
import re
import json
import os
import shutil
import socket
from urllib.parse import urlsplit
from playwright.sync_api import sync_playwright, expect
from workflow import isolated_server


def test(browser, base, auth, config, tools):
    if tools:
        path = config.parent / 'tools/bin/ntfy'
        path.mkdir(parents=True)
        shutil.copy2(tools / 'ntfy/ntfy.exe', path)
    context = browser.new_context(viewport=dict(width=1350,height=960), reduced_motion="reduce")
    errors=[]
    def guard(route):
        r=route.request
        u=urlsplit(r.url)
        if u.netloc!=urlsplit(base).netloc:
            return route.abort()
        if r.method!='GET' and not u.path.startswith('/api/plugins/') and u.path not in ('/api/tool-services','/api/tool-services/startup','/api/action'):
            errors.append(u.path)
            return route.abort()
        if u.path=='/api/action':
            obj=r.post_data_json
            if not tools or obj.get('port')!=port or obj.get('action') not in ('start','stop','remove') or not obj['service']['managed']:
                errors.append("unexpected action")
                return route.abort()
        return route.continue_(headers={**r.headers,'Authorization':auth})
    context.route('**/*',guard)
    p=context.new_page()
    p.set_default_timeout(8000)
    p.on('pageerror',lambda e:errors.append(str(e)))
    p.goto(base)
    p.wait_for_selector('.hostname')
    assert not p.evaluate("performance.getEntriesByType('resource').some(x=>x.name.includes('/plugins.js'))")
    p.click('nav [href="#integrations"]')
    with p.expect_response(lambda r: urlsplit(r.url).path == '/api/plugins') as response:
        p.click('#desk-bar [href="#plugins"]')
    inventory = response.value.json()['plugins']

    def check_inventory(plugins):
        ids = [plugin['id'] for plugin in plugins]
        rows = p.locator('.pl-row')
        expect(rows).to_have_count(len(ids))
        assert sorted(rows.evaluate_all('items => items.map(item => item.dataset.plugin)')) == sorted(ids)

    recommended = [item for item in inventory if item['recommended']]
    assert {'tailnet', 'mihomo', 'smartclash', 'ntfy'} <= {item['id'] for item in recommended}
    check_inventory(recommended)
    expect(p.locator('[data-plugin=tailnet] [data-pl=network]')).to_be_visible()
    for width in (1350,990,781,640,420,360,320):
        p.set_viewport_size(dict(width=width,height=900))
        assert p.evaluate('document.documentElement.scrollWidth<=innerWidth'),width
        if width in (1350,360) and os.getenv('BB_THREAD_STORAGE'):
            p.screenshot(path=Path(os.environ['BB_THREAD_STORAGE'])/f'plugins-{width}.png')
    p.click('[data-scope=all]')
    check_inventory(inventory)
    p.click('[data-plugin=ntfy] [role=switch]')
    p.click('dialog [type=submit]')
    p.click('[data-scope=off]')
    expect(p.locator('.pl-row')).to_have_count(1)
    p.reload()
    p.wait_for_selector('[data-plugin=ntfy] [aria-checked=false]')
    p.click('[data-plugin=ntfy] [role=switch]')
    p.click('dialog [type=submit]')
    p.wait_for_selector('[data-plugin=ntfy] [aria-checked=true]')
    p.click('[data-pl=add]')
    p.fill('dialog [name=name]','Demo')
    p.fill('dialog [name=help]','Test service')
    p.click('dialog [type=submit]')
    p.wait_for_selector('[data-plugin^=web-]')
    p.click('[data-plugin^=web-] .pl-name')
    p.click('dialog [data-pl=edit]')
    p.fill('dialog [name=name]','Updated')
    p.click('dialog [type=submit]')
    expect(p.locator('.pl-name strong')).to_have_text('Updated')
    p.click('.pl-name')
    p.click('dialog [data-pl=delete]')
    p.click('dialog [type=submit]')
    expect(p.locator('.pl-row')).to_have_count(0)
    example = Path(__file__).resolve().parents[1] / 'examples/ollama.json'
    p.click('[data-pl=import]')
    p.click('dialog [data-pl=sample]')
    expect(p.locator('dialog textarea')).to_have_value(re.compile(r'com\.ollama\.models'))
    p.fill('dialog textarea','')
    p.set_input_files('dialog input[type=file]', example)
    p.click('dialog [type=submit]')
    expect(p.locator('dialog .pl-rule')).to_contain_text('/api/tags')
    p.click('dialog [type=submit]')
    expect(p.locator('.pl-version')).to_have_text('v1.0.0')
    p.click('.pl-name')
    with p.expect_download() as download:
        p.click('dialog [data-pl=export]')
    data = json.loads(download.value.path().read_text('utf-8'))
    assert data == json.loads(example.read_text('utf-8'))
    data['version']='1.1.0'
    data['probe']={'adapter':'http','path':'/health'}
    p.click('dialog [data-pl=upgrade]')
    p.fill('dialog textarea',json.dumps(data))
    p.click('dialog [type=submit]')
    expect(p.locator('dialog .pl-rule')).to_have_count(2)
    p.click('dialog [type=submit]')
    expect(p.locator('.pl-version')).to_have_text('v1.1.0')
    p.click('.pl-name')
    p.click('dialog [data-pl=rollback]')
    p.click('dialog [type=submit]')
    expect(p.locator('.pl-version')).to_have_text('v1.0.0')
    p.click('.pl-name')
    p.click('dialog [data-pl=delete]')
    p.click('dialog [type=submit]')
    expect(p.locator('.pl-row')).to_have_count(0)
    p.click('[data-pl=history]')
    expect(p.locator('.pl-history')).to_contain_text('回退')
    p.keyboard.press('Escape')
    if tools:
        with socket.socket() as sock:
            sock.bind(('127.0.0.1',0))
            port=sock.getsockname()[1]
        p.click('[data-scope=recommended]')
        p.click('[data-plugin=ntfy] [data-pl=register]')
        p.fill('dialog [name=port]',str(port))
        p.click('dialog [type=submit]')
        p.wait_for_selector('[data-plugin=ntfy] [data-do=start]')
        p.set_viewport_size(dict(width=1350,height=900))
        p.click('nav [href="#home"]')
        row=p.locator(f'.service-list [data-port="{port}"]')
        row.locator('[data-do=more]').click()
        p.click('#menu [data-do=edit]')
        expect(p.locator('dialog [name=port]')).to_have_attribute('readonly', '')
        expect(p.locator('dialog #hint')).to_contain_text('固定端口')
        p.keyboard.press('Escape')
        row.locator('[data-do=more]').click()
        p.click('#menu [data-do=program]')
        expect(p.locator('dialog [name=executable]')).to_have_attribute('readonly', '')
        p.click('dialog [type=submit]')
        p.wait_for_selector('[data-plugin=ntfy] [data-do=start]')
        for actionLabel in ('随 Orbit 启动', '取消随 Orbit 启动'):
            p.click('[data-plugin=ntfy] .pl-name')
            expect(p.locator('dialog [data-startup]')).to_have_text(actionLabel)
            p.click('dialog [data-startup]')
            p.click('dialog [type=submit]')
            p.wait_for_selector('dialog',state='hidden')
            p.wait_for_selector('[data-plugin=ntfy] [data-do=start]')
        for action in ('start','stop'):
            p.click('[data-plugin=ntfy] [data-do='+action+']')
            with p.expect_response(lambda r:r.url.endswith('/api/action')) as res:
                p.click('dialog [type=submit]')
            assert res.value.ok,res.value.text()
            p.wait_for_selector('body:not(.waiting)')
            if action=='start':
                p.wait_for_function('p=>api("ready?port="+p).then(x=>x.ready)',arg=port)
        p.click('[data-plugin=ntfy] .pl-name')
        p.click('dialog [data-do=remove]')
        p.click('dialog [type=submit]')
        p.wait_for_selector('body:not(.waiting)')
        p.reload()
        p.wait_for_selector('[data-plugin=ntfy] [data-pl=register]')
    assert not errors,errors
    context.close()


if __name__=='__main__':
    parser=argparse.ArgumentParser()
    parser.add_argument('--exe',type=Path,default=Path('Orbit.exe'))
    parser.add_argument('--bin',type=Path)
    args=parser.parse_args()
    with isolated_server(args.exe) as server, sync_playwright() as pw:
        b=pw.chromium.launch(channel='chrome',headless=True)
        try:test(b,*server,args.bin)
        finally:b.close()
    print('PASS: plugin inventory, mobile layout, toggle persistence, manifest CRUD'+(', isolated ntfy registration, start, readiness, stop and removal' if args.bin else ''))
