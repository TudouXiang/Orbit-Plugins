"""Test the Tailscale desk in a fully intercepted Chrome session.

From a synced Orbit checkout: python -B tests/tailnet.py [--screenshots DIR].
From the plugin repository: python -B overlay/tests/tailnet.py --orbit ../Orbit.
No Orbit server, credentials, Tailscale binary or network access are needed.
"""
import argparse
from pathlib import Path
from urllib.parse import urlsplit

from playwright.sync_api import expect, sync_playwright


BASE = "http://orbit.test/"
OVERLAY = Path(__file__).resolve().parents[1]
TOKYO = "100.64.2.12"
OFFLINE = "100.64.2.60"


def peer(name, ip, os="linux", *, exit=False, online=True, path="", rx=0, tx=0):
    return dict(name=name, dns=name + ".studio.example", ip=ip, ipv6="", os=os,
                online=online, exitNodeOption=exit, active=bool(path), connection=path,
                relay="sin" if path == "relay" else "", rxBytes=rx, txBytes=tx)


def network():
    return dict(
        name="Studio", dns="studio.example", ip="100.64.0.8", ipv6="fd7a:115c:a1e0::8",
        os="windows", version="1.96.2", state="Running", online=True, remote=False,
        prefsKnown=True, exitNode="", exitUnknown=False, allowLAN=False, acceptDNS=True, acceptRoutes=True,
        shieldsUp=False, advertiseExit=False, warning="",
        peers=[
            peer("Tokyo", TOKYO, exit=True, path="direct", rx=1251389054, tx=80195904),
            peer("Singapore", "100.64.2.30", exit=True, path="relay", rx=36281210, tx=9520243),
            peer("Seattle", OFFLINE, exit=True, online=False),
            peer("LubanCat", "100.64.0.6", path="direct", rx=90762137, tx=31751425),
            peer("MacBook-Air", "100.64.0.12", "macOS"),
            peer("iPhone", "100.64.0.18", "iOS"),
        ],
    )


def exercise(browser, web, screenshots):
    data, writes, errors = network(), [], []
    authorized = True
    fail_read = False
    reads = 0
    switches = {"allow-lan": "allowLAN", "accept-dns": "acceptDNS", "accept-routes": "acceptRoutes",
                "advertise-exit": "advertiseExit", "shields-up": "shieldsUp"}
    context = browser.new_context(viewport=dict(width=1440, height=940), locale="zh-CN",
                                  reduced_motion="reduce", service_workers="block")
    context.set_default_timeout(5500)
    context.add_init_script("if (location.origin === 'http://orbit.test') localStorage.orbitInterval='0'")
    context.on("weberror", lambda e: errors.append(str(e.error)))

    def respond(route):
        nonlocal reads
        req = route.request
        path = urlsplit(req.url).path
        if req.url.startswith(BASE) and req.headers.get("x-orbit") == "1":
            if path == "/api/state" and req.method == "GET":
                return route.fulfill(headers={"X-Orbit-Owner": "1" if data["remote"] else "0"}, json={
                    "host": data["name"], "platform": data["os"], "pairedByLogin": authorized,
                    "metrics": dict(uptime=187201, disk=48, cpu=12, memory=37, os="Windows 11 Pro"),
                    "config": dict(services=[], mounts=[], events=[]), "ports": [], "states": {},
                    "tail": dict(online=data["online"], dns=data["dns"], ip=data["ip"], routes=[]),
                })
            if path == "/api/operator" and req.method == "GET":
                return route.fulfill(json=dict(allowed=authorized, available=True))
            if path == "/api/tailscale" and authorized:
                if req.method == "GET":
                    reads += 1
                    if fail_read:
                        return route.fulfill(status=503, body="模拟连接失败")
                    return route.fulfill(json=data)
                if req.method == "POST":
                    body = req.post_data_json
                    writes.append(body)
                    action = body["action"]
                    if action in ("exit-node", "disconnect", "advertise-exit", "shields-up"):
                        assert body["confirm"] is True
                    if action == "exit-node":
                        assert body["node"] in (TOKYO, "")
                        data.update(exitNode=body["node"], allowLAN=False, exitUnknown=False)
                    elif action in switches:
                        assert data["prefsKnown"] and isinstance(body["enabled"], bool)
                        assert action != "allow-lan" or data["exitNode"]
                        assert action != "advertise-exit" or not data["exitNode"]
                        data[switches[action]] = body["enabled"]
                    elif action in ("connect", "disconnect"):
                        assert not data["remote"]
                        online = action == "connect"
                        data.update(online=online, state="Running" if online else "Stopped")
                    else:
                        raise AssertionError(body)
                    return route.fulfill(json=data)
        if req.url.startswith(BASE) and req.method == "GET":
            name = path[1:] or "index.html"
            source = OVERLAY / "web" if name in ("tailnet.js", "tailnet.css") else web
            asset = source / name
            if asset.parent == source and asset.is_file():
                return route.fulfill(path=asset)
        errors.append(f"Unexpected request: {req.method} {path}")
        return route.abort()

    context.route("**/*", respond)
    page = context.new_page()
    panel = page.locator("#desk-tailnet")
    dialog = page.locator("dialog[open]")

    def button(action):
        return panel.locator(f'button[data-tn="{action}"]')

    def exit_node(ip):
        return panel.locator(f'button[data-tn="exit-node"][data-node="{ip}"]')

    def confirm(control):
        control.click()
        dialog.locator('button[type="submit"]').click()
        expect(dialog).to_have_count(0)

    def layout(width, height):
        page.set_viewport_size(dict(width=width, height=height))
        page.evaluate("window.scrollTo(0, 0)")
        expect(exit_node(TOKYO)).to_be_visible()
        assert page.evaluate("document.documentElement.scrollWidth <= innerWidth"), width
        assert panel.locator("button, input, a").evaluate_all("""nodes => nodes.every(el => {
            const {left, right} = el.getBoundingClientRect()
            return left >= 0 && right <= innerWidth
        })"""), width

    page.goto(BASE + "#tailscale")
    assert reads == 0
    page.locator('a[href="#tailnet"]:visible').first.click()
    expect(page.locator('#desk-bar [aria-current="page"]')).to_have_attribute("href", "#tailnet")
    expect(exit_node(OFFLINE)).to_be_disabled()
    expect(exit_node("")).to_have_attribute("aria-pressed", "true")
    expect(button("allow-lan")).to_be_disabled()
    expect(panel.locator("#tn-peers")).to_contain_text("LubanCat")

    exit_node(TOKYO).click()
    dialog.get_by_role("button", name="取消", exact=True).click()
    expect(dialog).to_have_count(0)
    assert not writes
    confirm(exit_node(TOKYO))
    expect(exit_node(TOKYO)).to_have_attribute("aria-pressed", "true")
    expect(button("advertise-exit")).to_be_disabled()
    button("allow-lan").click()
    expect(button("allow-lan")).to_have_attribute("aria-checked", "true")
    assert [w["action"] for w in writes] == ["exit-node", "allow-lan"]

    if screenshots:
        screenshots.mkdir(parents=True, exist_ok=True)
        # Reload to discard toast animations while retaining the simulated settings.
        page.reload()
        expect(button("allow-lan")).to_have_attribute("aria-checked", "true")
        page.mouse.move(1, 1)
        page.screenshot(path=screenshots / "tailnet.png", animations="disabled", full_page=True)
    layout(390, 844)
    if screenshots:
        page.screenshot(path=screenshots / "tailnet-mobile.png", animations="disabled", full_page=True)
    layout(320, 740)
    layout(824, 920)
    layout(1440, 940)

    search = panel.locator("#tn-search")
    search.fill("luban")
    expect(panel.locator("#tn-peers")).to_contain_text("LubanCat")
    expect(panel.locator("#tn-peers")).not_to_contain_text("iPhone")
    search.fill("")
    confirm(exit_node(""))
    expect(exit_node("")).to_have_attribute("aria-pressed", "true")
    expect(button("allow-lan")).to_be_disabled()
    expect(button("allow-lan")).to_have_attribute("aria-checked", "false")
    confirm(button("disconnect"))
    button("connect").click()
    expect(button("disconnect")).to_be_enabled()
    assert [w["action"] for w in writes[2:]] == ["exit-node", "disconnect", "connect"]

    for key in ("accept-dns", "accept-routes", "shields-up", "advertise-exit"):
        for _ in range(2):
            target = not data[switches[key]]
            if key in ("shields-up", "advertise-exit"):
                confirm(button(key))
            else:
                button(key).click()
            expect(button(key)).to_have_attribute("aria-checked", str(target).lower())
            if key == "advertise-exit" and target:
                expect(exit_node(TOKYO)).to_be_disabled()

    data["exitUnknown"] = True
    button("refresh").click()
    expect(exit_node("")).to_be_enabled()
    expect(button("allow-lan")).to_be_disabled()
    confirm(exit_node(""))
    expect(exit_node("")).to_have_attribute("aria-pressed", "true")
    data["prefsKnown"] = False
    button("refresh").click()
    expect(exit_node(TOKYO)).to_be_disabled()
    expect(button("accept-dns")).to_be_disabled()
    data["prefsKnown"] = True
    fail_read = True
    button("refresh").click()
    expect(panel.locator("#tn-error")).to_contain_text("模拟连接失败")
    expect(button("disconnect")).not_to_be_visible()
    fail_read = False
    button("refresh").click()
    expect(panel.locator("#tn-error")).to_be_hidden()
    expect(button("disconnect")).to_be_visible()
    prior_writes = len(writes)
    data["remote"] = True
    page.reload()
    expect(button("disconnect")).to_be_disabled()
    expect(button("shields-up")).to_be_disabled()
    data["remote"] = authorized = False
    prior = reads
    page.reload()
    expect(button("unlock")).to_be_visible()
    expect(exit_node(TOKYO)).to_have_count(0)
    assert prior == reads and len(writes) == prior_writes
    context.close()
    assert not errors, errors


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("--orbit", type=Path, default=OVERLAY)
    parser.add_argument("--screenshots", type=Path)
    args = parser.parse_args()
    web = args.orbit.resolve() / "web"
    if not (web / "index.html").is_file():
        parser.error("Pass --orbit with the path to an Orbit checkout")
    with sync_playwright() as pw:
        chrome = pw.chromium.launch(channel="chrome", headless=True)
        try:
            exercise(chrome, web, args.screenshots)
        finally:
            chrome.close()
    print("PASS: Tailscale exit nodes, LAN, connection, remote guards, recovery and mobile layout")
