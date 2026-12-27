"""Offline checks. No container, image pull, account, or network operation."""

import json
import os
from pathlib import Path
import runpy
import subprocess
import tempfile
import unittest
from unittest.mock import patch

from bootstrap import prepare


ROOT = Path(__file__).resolve().parent
LOCAL = "http://127.0.0.1:18083"
TAIL = "https://board.example.ts.net:18083"


def settings(site):
    with patch.dict(os.environ, SITE_ROOT=site):
        return runpy.run_path(str(ROOT / "local_settings.py"))


class TestDeployment(unittest.TestCase):
    def test_persistent_key(self):
        with tempfile.TemporaryDirectory() as d:
            data = Path(d)
            prepare(data)
            key = data / "secret-key"
            before = key.read_bytes()
            self.assertEqual(len(before), 86)
            if os.name == "posix":
                self.assertEqual(key.stat().st_mode & 0o077, 0)
            (data / "hc.sqlite").touch()
            prepare(data)
            self.assertTrue(key.read_bytes() == before)
            key.write_bytes(b"truncated")
            with self.assertRaises(RuntimeError):
                prepare(data)
            key.unlink()
            with self.assertRaises(RuntimeError):
                prepare(data)
            self.assertFalse(key.exists())

    def test_proxy(self):
        self.assertEqual(settings(LOCAL)["ALLOWED_HOSTS"], ["127.0.0.1"])
        config = settings(TAIL)
        self.assertEqual(config["ALLOWED_HOSTS"], ["127.0.0.1", "board.example.ts.net"])
        self.assertEqual(config["CSRF_TRUSTED_ORIGINS"], [LOCAL])
        for key in ["CSRF_COOKIE_SECURE", "SESSION_COOKIE_SECURE", "USE_X_FORWARDED_HOST"]:
            self.assertTrue(config[key])
        for bad in ["", "*", "https://example.com", TAIL + "/path", TAIL + "?key=1",
                    TAIL.replace("https:", "http:"), TAIL.replace("18083", "65536"),
                    TAIL.replace("board", "a@board")]:
            with self.assertRaises(ValueError):
                settings(bad)

    def test_compose(self):
        # Ignore the host's .env and never expand a secret into test output.
        for root in ["", TAIL]:
            run = subprocess.run(
                ["docker", "compose", "-f", "compose.yaml", "config", "--format", "json"],
                cwd=ROOT, env=dict(os.environ, HC_SITE_ROOT=root, COMPOSE_DISABLE_ENV_FILE="1"),
                check=True, capture_output=True,
            )
            services = json.loads(run.stdout)["services"]
            self.assertEqual(list(services), ["web"])
            web = services["web"]
            self.assertRegex(web["image"], r"^healthchecks/healthchecks:v5\.1@sha256:[a-f0-9]{64}$")
            port, = web["ports"]
            self.assertEqual((port["host_ip"], str(port["published"]), port["target"]),
                             ("127.0.0.1", "18083", 8000))
            env = web["environment"]
            self.assertEqual(env["SITE_ROOT"], root or LOCAL)
            self.assertNotIn("SECRET_KEY", env)
            self.assertEqual(env["SECRET_KEY_FILE"], "/data/secret-key")
            self.assertEqual(env["DB_NAME"], "/data/hc.sqlite")
            for k in ["DEBUG", "REGISTRATION_OPEN", "SHELL_ENABLED"]:
                self.assertEqual(env[k], "False")
            self.assertTrue(any(v["type"] == "volume" and v["target"] == "/data" for v in web["volumes"]))
            for mount in web["volumes"]:
                if mount["type"] == "bind":
                    self.assertTrue(mount["read_only"])
                    self.assertTrue(Path(mount["source"]).is_file())
