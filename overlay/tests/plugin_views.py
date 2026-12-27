"""Check all seven bundled Windows web apps through disposable Orbit origins.

From orbit/: python tests/plugin_views.py --exe path/to/Orbit.exe
Only use a verified Orbit executable and trusted tools/bin installation.
No existing configuration, user data, service or sharing rule is modified.
"""
import argparse
import base64
from contextlib import contextmanager
from http.client import HTTPConnection
import json
import os
from pathlib import Path
import re
import secrets
import shutil
import socket
import subprocess
import tempfile
import time
from urllib.parse import urlencode, urlsplit

from playwright.sync_api import sync_playwright


TOOLS = ("ntfy", "gatus", "olivetin", "backrest", "syncthing", "beszel", "filebrowser")
DEFAULT = "10111b191b25f6f6fc999eb4a793ff-dark-glass-12-sans"
CUSTOM = "f4f5f9ffffff2325376872824061d6-light-classic-17-serif"


def free_port():
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        return sock.getsockname()[1]


class Panel:
    def __init__(self, root):
        self.root = root
        self.port = free_port()
        self.origin = f"http://127.0.0.1:{self.port}"
        self.password = secrets.token_urlsafe(24)
        self.auth = "Basic " + base64.b64encode(("orbit:" + self.password).encode()).decode()

    def call(self, path, data=None):
        client = HTTPConnection("127.0.0.1", self.port, timeout=20)
        try:
            client.request("GET" if data is None else "POST", path,
                           body=None if data is None else json.dumps(data).encode(),
                           headers={"X-Orbit": "1", "Authorization": self.auth, "Origin": self.origin,
                                    "Content-Type": "application/json"})
            response = client.getresponse()
            if path.startswith("/open-tool?"):
                assert response.status == 302, f"panel redirect HTTP {response.status}"
                return response.getheader("Location")
            assert response.status == 200, f"{urlsplit(path).path} HTTP {response.status}"
            return json.load(response)
        finally:
            client.close()

    def action(self, svc, name):
        assert name in ("start", "stop", "remove") and svc["managed"] and not svc["unit"]
        self.call("/api/action", dict(action=name, port=svc["port"], service=svc))
        if name == "remove":
            return
        deadline = time.monotonic() + 25
        while time.monotonic() < deadline:
            state = self.call(f"/api/ready?port={svc['port']}")
            if state["ready"] == (name == "start"):
                return
            time.sleep(.15)
        raise AssertionError(f"{name} timeout")


@contextmanager
def isolated(exe, source, names):
    with tempfile.TemporaryDirectory(prefix="orbit-plugin-views-") as tmp:
        root = Path(tmp).resolve()
        panel = Panel(root)
        config = root / "services.json"
        config.write_text('{"services":[]}', encoding="utf-8")
        for name in names:
            shutil.copytree(source / name, root / "tools" / "bin" / name)
        if "backrest" in names:
            assert (root / "tools/bin/backrest/restic.exe").is_file(), "missing bundled restic"
        env = {**os.environ, "ORBIT_PASSWORD": panel.password}
        for key in ("HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "PROGRAMDATA", "TMP", "TEMP"):
            env[key] = tmp
        proc = subprocess.Popen([str(exe.resolve()), "-no-desktop", "-port", str(panel.port),
                                 "-config", str(config)], cwd=root, env=env,
                                stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        try:
            deadline = time.monotonic() + 20
            while time.monotonic() < deadline:
                if proc.poll() is not None:
                    raise RuntimeError("temporary panel exited")
                try:
                    specs = panel.call("/api/tool-services?fresh=1")["runtimes"]
                    break
                except OSError:
                    time.sleep(.1)
            else:
                raise RuntimeError("panel startup timeout")
            panel.programs = {v["id"]: v.get("executable") for v in specs}
            yield panel
        finally:
            if proc.poll() is None:
                proc.terminate()
            proc.wait(timeout=10)


@contextmanager
def instance(panel, name):
    exe = panel.programs.get(name)
    assert exe and Path(exe).resolve().parent == panel.root / "tools/bin" / name, "untrusted executable"
    port = free_port()
    svc = panel.call("/api/tool-services", dict(id=name, port=port, executable=exe, confirm=True))
    assert svc["port"] == port and svc["managed"] and svc["protocol"] == "http"
    if name == "olivetin":
        # Avoid OliveTin's fixed backend ports, even when real instances run.
        config = panel.root / "tools/data/olivetin" / str(port) / "config.yaml"
        text = config.read_text(encoding="utf-8")
        used = {port, panel.port}
        for old in (1338, 1340, 1341):
            new = free_port()
            while new in used:
                new = free_port()
            used.add(new)
            text = text.replace(f"127.0.0.1:{old}\"", f"127.0.0.1:{new}\"")
        config.write_text(text, encoding="utf-8")
    credentials = None
    running = False
    try:
        panel.action(svc, "start")
        running = True
        if name == "filebrowser":
            panel.action(svc, "stop")
            running = False
            credentials = ("viewtester", secrets.token_urlsafe(22))
            panel.call("/api/plugin-accounts", dict(port=port, managed=svc["managed"],
                       action="save", username=credentials[0], password=credentials[1],
                       admin=False, permissions={"download": True}, confirm=True))
            panel.action(svc, "start")
            running = True
        yield port, credentials
    finally:
        if running:
            panel.action(svc, "stop")
        panel.action(svc, "remove")


def exercise(page, name, credentials):
    if name == "filebrowser":
        page.locator('input[type="text"]').first.fill(credentials[0])
        password = page.locator('input[type="password"]').first
        password.fill(credentials[1])
        with page.expect_response(lambda r: urlsplit(r.url).path == "/api/login") as login:
            password.press("Enter")
        assert login.value.ok, f"file login HTTP {login.value.status}"
        page.wait_for_url(lambda u: urlsplit(u).path.startswith("/files/"))
        password.wait_for(state="hidden")
    elif name == "beszel":
        # Exercise the initial administrator form without creating a real account.
        page.locator('[name=email]').fill("orbit-test@example.invalid")
        sample = secrets.token_urlsafe(20)
        for field in ("password", "passwordConfirm"):
            page.locator(f'input[name="{field}"]').fill(sample)
        submit = page.locator('form button:not([type]),form button[type=submit]').first
        assert submit.is_enabled(), "registration not interactive"
    elif name == "gatus":
        search = page.locator('input[type=text]:visible').first
        search.fill("Orbit")
        assert search.input_value() == "Orbit", "endpoint search disabled"
        search.clear()
    elif name == "ntfy":
        page.get_by_role("button", name=re.compile("^(Settings|设置|設定)$")).click()
        page.wait_for_url(lambda u: "/settings" in urlsplit(u).path)
    elif name == "olivetin":
        page.locator('button[aria-label="Open sidebar navigation"],button[title="Open sidebar navigation"]').first.click()
    elif name == "backrest":
        page.get_by_role("button", name=re.compile("^(仪表板|儀表板|Dashboard)$")).first.click()
    elif name == "syncthing":
        # Open the language dropdown without changing the selected language.
        page.locator("a.dropdown-toggle:visible").first.click()
        page.locator(".dropdown-menu:visible").first.wait_for()


def view(browser, panel, name, port, credentials, origins, debug):
    def launch_url(theme):
        params = dict(port=port, id=name, next="/")
        if theme:
            params["theme"] = theme
        return "/open-tool?" + urlencode(params)

    address = urlsplit(panel.call(launch_url(None)))
    assert address.scheme == "http" and address.hostname == "127.0.0.1"
    assert address.port not in (panel.port, port) and address.port not in origins
    assert address.path == "/.orbit/open"
    origins.add(address.port)
    context = browser.new_context(http_credentials=dict(origin=panel.origin, username="orbit",
                                                        password=panel.password),
                                  viewport=dict(width=1240, height=850),
                                  reduced_motion="reduce", service_workers="block")
    try:
        def guard(route):
            addr = urlsplit(route.request.url)
            if addr.netloc == address.netloc or (
                    addr.netloc == urlsplit(panel.origin).netloc and addr.path == "/open-tool"):
                return route.continue_()
            return route.abort()

        context.route("**/*", guard)
        page = context.new_page()
        page.set_default_timeout(12000)
        errors = []
        assets = {}

        def response(r):
            u = urlsplit(r.url)
            if u.netloc == address.netloc:
                if u.path.startswith("/.orbit/"):
                    assets[u.path] = r.status
                if r.status >= 400 and r.request.resource_type in ("script", "stylesheet", "document"):
                    errors.append(f"{r.request.resource_type} HTTP {r.status}")

        page.on("response", response)
        page.on("pageerror", lambda e: errors.append(e.name))
        for mode in (None, CUSTOM, "off"):
            assets.clear()
            res = page.goto(panel.origin + launch_url(mode), wait_until="domcontentloaded", timeout=25000)
            assert res and res.status == 200, "could not load tool HTML"
            assert urlsplit(page.url).netloc == address.netloc, "escaped tool origin"
            if mode == "off":
                assert not page.locator("html[data-orbit-tool]").count(), "native appearance still themed"
                assert "/.orbit/skin.css" not in assets
                break
            theme = mode or DEFAULT
            palette, appearance, surface, radius, _ = theme.split("-")
            # Some tools prohibit eval via CSP. Read rendered text without
            # Playwright's eval-based wait_for_function or relaxing that policy.
            deadline = time.monotonic() + 12
            while len(page.locator("body").inner_text().strip()) < 5:
                assert time.monotonic() < deadline, "blank tool body"
                page.wait_for_timeout(100)
            if debug:
                print(name, "assets", assets, "DOM", page.evaluate("""() => ({
                    html: document.documentElement.dataset.orbitTool || null,
                    inputs: [...document.querySelectorAll('input')].slice(0,5).map(x=>x.type),
                    controls: document.querySelectorAll('a[href], button, input').length,
                    length:document.body.innerText.length})"""), "errors", errors, flush=True)
            assert assets.get("/.orbit/skin.css") == 200 and assets.get("/.orbit/skin.js") == 200, "missing skin assets"
            assert page.locator("html").get_attribute("data-orbit-tool") == name, "missing tool identity"
            assert page.locator("html").get_attribute("data-orbit-mode") == appearance
            assert page.locator("html").get_attribute("data-orbit-surface") == surface
            page.wait_for_selector("html[data-orbit-ink]", state="attached")
            tokens = page.evaluate("""() => ['bg','surface','fg','muted','accent','radius'].map(
                k=>getComputedStyle(document.documentElement).getPropertyValue('--orbit-'+k).trim())""")
            assert tokens == ["#" + palette[i:i+6] for i in range(0,30,6)] + [radius+"px"], "palette mismatch"
            actual = page.evaluate("""() => {
                const body = getComputedStyle(document.body)
                return [body.backgroundColor, body.color]
            }""")
            expected = ["rgb(" + ", ".join(str(int(palette[j:j+2], 16))
                        for j in range(start, start+6, 2)) + ")" for start in (0, 12)]
            assert actual == expected, "body colors differ from the selected Orbit theme"
            if mode is None:
                exercise(page, name, credentials)
            else:
                page.reload(wait_until="domcontentloaded")
                page.wait_for_selector("html[data-orbit-mode=light]", state="attached")
        assert not errors, "browser failures " + ", ".join(errors[:5])
    finally:
        context.close()


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--exe", type=Path, default=Path("Orbit.exe"))
    parser.add_argument("--bin", type=Path, default=Path(os.environ["APPDATA"]) / "Orbit/tools/bin")
    parser.add_argument("--tools", nargs="+", choices=TOOLS, default=TOOLS)
    parser.add_argument("--report", type=Path)
    parser.add_argument("--debug", action="store_true")
    args = parser.parse_args()
    results, origins = [], set()
    with isolated(args.exe, args.bin, args.tools) as panel, sync_playwright() as pw:
        browser = pw.chromium.launch(channel="chrome", headless=True, args=["--no-proxy-server"])
        try:
            for name in args.tools:
                result = dict(name=name, status="passed")
                try:
                    with instance(panel, name) as (port, creds):
                        view(browser, panel, name, port, creds, origins, args.debug)
                except Exception as err:
                    # Browser exceptions may contain form values. Never print raw traces.
                    result["status"] = "failed"
                    trace = err.__traceback__
                    while trace.tb_next and trace.tb_next.tb_frame.f_code.co_filename == __file__:
                        trace = trace.tb_next
                    reason = str(err) if isinstance(err, AssertionError) else type(err).__name__
                    result["message"] = f"{reason} (line {trace.tb_lineno})"
                results.append(result)
                print(name, result["status"], result.get("message", ""), flush=True)
        finally:
            browser.close()
    if args.report:
        args.report.write_text(json.dumps(results, ensure_ascii=False), encoding="utf-8")
    if any(r["status"] != "passed" for r in results):
        raise SystemExit(1)


if __name__ == "__main__":
    main()
