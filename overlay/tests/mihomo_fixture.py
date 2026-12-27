"""Ephemeral loopback Mihomo API for Orbit UI tests. No outbound requests."""

from contextlib import contextmanager
from datetime import datetime, timedelta, timezone
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
from math import sin
from threading import Lock, Thread
import time
from urllib.parse import unquote, urlsplit


SECRET = "test-access"
HOST = "127.0.0.1"


def stamp(age=0):
    return (datetime.now(timezone.utc) - timedelta(seconds=age)).isoformat(timespec="milliseconds")


def sample_proxies():
    proxies = {}
    delays = {}
    for i, (name, kind, delay) in enumerate([
        ("香港 01", "Vless", 21),
        ("香港 02", "Trojan", 27),
        ("东京 01", "Hysteria2", 49),
        ("东京 02", "Vless", 54),
        ("新加坡 01", "Shadowsocks", 68),
        ("新加坡 02", "Trojan", 73),
        ("首尔 01", "Vmess", 45),
        ("San Jose 01", "Vless", 159),
        ("Los Angeles 01", "Trojan", 177),
        ("London 01", "Vless", 213),
        ("Frankfurt 01", "Shadowsocks", 228),
        ("Sydney 01", "Trojan", 0),
    ]):
        history = [max(0, delay + delta) if delay else 0 for delta in (2, -2, 1, 4, 0, 2, -1, 0)]
        proxies[name] = dict(name=name, type=kind, alive=bool(delay), udp=i % 5 != 4,
                             history=[dict(delay=v) for v in history])
        delays[name] = delay
    nodes = list(proxies)
    proxies["DIRECT"] = dict(name="DIRECT", type="Direct", alive=True, udp=True)
    proxies["REJECT"] = dict(name="REJECT", type="Reject")
    for name, kind, current, members in [
        ("GLOBAL", "Selector", "香港 01", nodes + ["自动选择", "DIRECT"]),
        ("AI 服务", "Selector", "东京 01", [nodes[2], nodes[4], nodes[7], nodes[8], nodes[9]]),
        ("开发工具", "Selector", "新加坡 01", [nodes[0], nodes[4], nodes[6], nodes[7], "DIRECT"]),
        ("流媒体", "Selector", "香港 02", [nodes[1], nodes[2], nodes[3], nodes[5], nodes[8]]),
        ("自动选择", "URLTest", "香港 01", nodes),
        ("故障转移", "Fallback", "新加坡 02", [nodes[5], nodes[0], nodes[2]]),
    ]:
        proxies[name] = dict(name=name, type=kind, now=current, all=members, alive=True,
                             history=[dict(delay=delays[current])])
    return proxies, delays


class Core:
    def __init__(self):
        self.writes = []
        self.reads = []
        self.config = {
            "mode": "rule", "log-level": "info", "tcp-concurrent": True, "ipv6": True,
            "sniffing": True, "allow-lan": False, "find-process-mode": "strict",
            "port": 0, "socks-port": 0, "mixed-port": 7890, "redir-port": 0, "tproxy-port": 0,
            "keep-alive-interval": 15, "keep-alive-idle": 15, "disable-keep-alive": False,
            "unified-delay": True,
            "tun": {"enable": False, "stack": "mixed", "mtu": 1500, "auto-route": True,
                    "auto-detect-interface": True, "strict-route": False},
            "authentication": ["do-not-forward"], "secret": "private-fixture-token",
        }
        self.proxies, self.delays = sample_proxies()
        self.providers = {
            "proxies": {
                "日常线路": dict(vehicleType="HTTP", updatedAt=stamp(600),
                             proxies=[self.proxies[k] for k in self.delays]),
                "Local": dict(vehicleType="File", updatedAt=stamp(172800), proxies=[self.proxies["DIRECT"]]),
            },
            "rules": {
                "GitHub": dict(vehicleType="HTTP", updatedAt=stamp(1800), ruleCount=156),
                "Streaming": dict(vehicleType="HTTP", updatedAt=stamp(3600), ruleCount=2416),
                "Private": dict(vehicleType="File", updatedAt=stamp(86400), ruleCount=68),
            },
        }
        self.rules = [
            dict(index=i, type=kind, payload=value, proxy=target, extra=dict(hitCount=hits, disabled=False))
            for i, (kind, value, target, hits) in enumerate([
                ("DomainSuffix", "github.com", "开发工具", 871),
                ("DomainSuffix", "githubusercontent.com", "开发工具", 287),
                ("Domain", "api.openai.com", "AI 服务", 72),
                ("DomainSuffix", "anthropic.com", "AI 服务", 53),
                ("DomainSuffix", "docker.com", "开发工具", 206),
                ("RuleSet", "Streaming", "流媒体", 1927),
                ("ProcessName", "syncthing.exe", "DIRECT", 83),
                ("IPCIDR", "192.168.0.0/16", "DIRECT", 1239),
                ("GeoIP", "CN", "DIRECT", 15916),
                ("Match", "", "GLOBAL", 218),
            ])
        ]
        self.connections = {}
        for i, (host, process, group, rule) in enumerate([
            ("github.com", "Code.exe", "开发工具", "DomainSuffix"),
            ("api.openai.com", "ChatGPT.exe", "AI 服务", "Domain"),
            ("registry-1.docker.io", "Docker Desktop.exe", "开发工具", "DomainSuffix"),
            ("music.example.org", "Music.exe", "流媒体", "RuleSet"),
            ("api.anthropic.com", "chrome.exe", "AI 服务", "DomainSuffix"),
            ("sync.example.net", "syncthing.exe", "DIRECT", "ProcessName"),
            ("images.example.com", "chrome.exe", "GLOBAL", "Match"),
            ("video.example.org", "msedge.exe", "流媒体", "RuleSet"),
            ("objects.githubusercontent.com", "Code.exe", "开发工具", "DomainSuffix"),
            ("docs.example.net", "chrome.exe", "GLOBAL", "Match"),
        ]):
            uid = f"00d06150-ef9e-4457-85aa-{i+1:012x}"
            chains = ["DIRECT"] if group == "DIRECT" else [self.proxies[group]["now"], group]
            self.connections[uid] = dict(
                id=uid, start=stamp(8 + i * 147), rule=rule, chains=chains,
                upload=24576 * (i + 1), download=825910 * (i + 1),
                metadata=dict(host=host, network="udp" if i in (3, 5) else "tcp",
                              destinationPort="443", process=process, sourceIP="192.0.2.1"),
            )
        self.start = self.previous = time.monotonic()
        self.up = 420_318_443
        self.down = 3_748_501_596

    def traffic(self):
        now = time.monotonic()
        delta, t = now - self.previous, now - self.start
        self.previous = now
        # Integrate nonnegative byte rates so back-to-back reads are consistent.
        down = int(delta * 1_048_576 * (3.5 + 1.9 * sin(.59 * t) + 1.2 * sin(1.41 * t)))
        up = int(delta * 1_048_576 * (0.72 + .36 * sin(.64 * t + .3) + .28 * sin(1.24 * t)))
        self.up += up
        self.down += down
        for row in self.connections.values():
            row["upload"] += up // len(self.connections)
            row["download"] += down // len(self.connections)
        return dict(uploadTotal=self.up, downloadTotal=self.down, memory=89_557_312,
                    connections=list(self.connections.values()) or None)

    def read(self, path):
        self.reads.append(path)
        if path == "/version":
            return dict(version="v1.19.15", meta=True)
        if path == "/proxies":
            return dict(proxies=self.proxies)
        if path == "/configs":
            return self.config
        if path == "/connections":
            return self.traffic()
        if path == "/rules":
            return dict(rules=self.rules)
        if path in ("/providers/proxies", "/providers/rules"):
            return dict(providers=self.providers[path.split("/")[-1]])
        if path.startswith("/proxies/") and path.endswith("/delay"):
            name = path[len("/proxies/"):-len("/delay")]
            if name in self.delays:
                return dict(delay=self.delays[name])

    def write(self, method, path, body):
        if method == "PATCH" and path == "/configs" and isinstance(body, dict):
            if set(body) - (self.config.keys() - {"authentication", "secret"}):
                return False
            for key, value in body.items():
                if key == "tun":
                    self.config[key].update(value)
                else:
                    self.config[key] = value
        elif method == "PUT" and path.startswith("/proxies/"):
            group = self.proxies.get(path[len("/proxies/"):], {})
            if group.get("type") != "Selector" or body.get("name") not in group["all"]:
                return False
            group["now"] = body["name"]
        elif method == "PUT" and path.startswith("/providers/"):
            _, _, kind, name = path.split("/", 3)
            provider = self.providers.get(kind, {}).get(name)
            if not provider or provider["vehicleType"] != "HTTP":
                return False
            provider["updatedAt"] = stamp()
        elif method == "DELETE" and path.startswith("/connections/"):
            if not self.connections.pop(path[len("/connections/"):], None):
                return False
        else:
            return False
        self.writes.append((method, path, body))
        return True


@contextmanager
def controller():
    core = Core()
    lock = Lock()

    class Handler(BaseHTTPRequestHandler):
        def log_message(self, *args):
            pass

        def serve(self):
            if self.headers.get("Authorization") != "Bearer " + SECRET:
                return self.send_error(401)
            path = unquote(urlsplit(self.path).path)
            if self.command == "GET":
                with lock:
                    value = core.read(path)
                    if value is None:
                        return self.send_error(404)
                    data = json.dumps(value, ensure_ascii=False).encode()
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(data)))
                self.end_headers()
                self.wfile.write(data)
            else:
                size = int(self.headers.get("Content-Length", 0))
                if size > 65536:
                    return self.send_error(413)
                body = json.loads(self.rfile.read(size)) if size else None
                with lock:
                    if not core.write(self.command, path, body):
                        return self.send_error(400)
                self.send_response(204)
                self.end_headers()

        do_GET = do_PATCH = do_DELETE = do_PUT = serve

    with ThreadingHTTPServer((HOST, 0), Handler) as server:
        thread = Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            yield server.server_port, core
        finally:
            server.shutdown()
            thread.join(timeout=3)
