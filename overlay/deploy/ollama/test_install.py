"""Offline tests. Archive fixtures contain only headers, never runnable binaries."""

import hashlib
from contextlib import redirect_stdout
import io
import json
from pathlib import Path
import tarfile
import tempfile
import unittest
from unittest.mock import patch, Mock
import zipfile

import install


WIN = "windows-amd64"
ARM = "linux-arm64"


def digest(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


class TestInstall(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name).resolve()
        self.config = self.root / "Orbit 配置"
        self.dest = self.config / "tools" / "bin" / "ai"

    def windows(self, library=True, extra=None):
        path = self.root / "test.zip"
        with zipfile.ZipFile(path, "w") as z:
            z.writestr("ollama.exe", b"MZ" + bytes(58) + (64).to_bytes(4, "little") + b"PE\0\0\x64\x86")
            if library:
                z.writestr("lib/ollama/cpu/example.dll", b"fixture")
            if extra:
                z.writestr(extra, b"unsafe")
        return path

    def linux(self, machine=183):
        path = self.root / "test.tar"
        with tarfile.open(path, "w") as tar:
            header = b"\x7fELF\x02\x01" + bytes(12) + machine.to_bytes(2, "little") + bytes(44)
            for name, data in (("./bin/ollama", header), ("./lib/ollama/test.so", b"library")):
                entry = tarfile.TarInfo(name)
                entry.size = len(data)
                tar.addfile(entry, io.BytesIO(data))
        return path

    def test_windows_preserves_dependencies_and_existing_install(self):
        path = self.windows()
        with patch.object(install, "build_opener", side_effect=AssertionError("unexpected network")):
            self.assertEqual(install.install(self.config, WIN, path, digest(path)), self.dest)
            self.assertTrue((self.dest / "ollama.exe").is_file())
            lib = self.dest / "lib" / "ollama" / "cpu" / "example.dll"
            self.assertEqual(lib.read_bytes(), b"fixture")
            with self.assertRaises(FileExistsError):
                install.install(self.config, WIN)
            self.assertEqual(lib.read_bytes(), b"fixture")

    def test_arm64_layout(self):
        # Test tar handling independently of the system zstd decoder.
        path = self.linux()
        with patch.object(install, "zstd_reader", lambda path: path.open("rb")):
            install.install(self.config, ARM, path, digest(path))
        self.assertTrue((self.dest / "bin" / "ollama").is_file())
        self.assertEqual((self.dest / "lib" / "ollama" / "test.so").read_bytes(), b"library")

    def test_wrong_architecture(self):
        path = self.linux(62)
        with patch.object(install, "zstd_reader", lambda path: path.open("rb")):
            with self.assertRaises(ValueError):
                install.install(self.config, ARM, path, digest(path))
        self.assertFalse(self.dest.exists())

    def test_checksum_and_contents(self):
        path = self.windows()
        for checksum in (None, "1" * 64, "invalid"):
            with self.assertRaises(ValueError):
                install.install(self.config, WIN, path, checksum)
        path = self.windows(library=False)
        with self.assertRaises(ValueError):
            install.install(self.config, WIN, path, digest(path))
        for unsafe in ("../outside", r"C:\outside", r"lib\..\outside", "bad:stream"):
            path = self.windows(extra=unsafe)
            with self.assertRaises(ValueError):
                install.install(self.config, WIN, path, digest(path))
        self.assertFalse(self.dest.exists())
        self.assertEqual(list(self.dest.parent.iterdir()), [])

    def test_release_validation_without_network(self):
        path = self.windows()
        asset = install.ASSETS[WIN]
        url = install.DOWNLOAD + "v1.2.3/" + asset
        entry = {"name": asset, "browser_download_url": url, "digest": "sha256:" + digest(path)}
        data = {"tag_name": "v1.2.3", "assets": [entry]}
        opener = Mock()
        opener.open.side_effect = [io.BytesIO(json.dumps(data).encode()), io.BytesIO(path.read_bytes())]
        with patch.object(install, "build_opener", return_value=opener), redirect_stdout(io.StringIO()):
            install.install(self.config, WIN)
        self.assertEqual(opener.open.call_args_list[0].args[0], install.RELEASES + "latest")
        self.assertEqual(opener.open.call_args_list[1].args[0], url)
        self.assertTrue((self.dest / "ollama.exe").is_file())
        entry["browser_download_url"] = "https://wrong.example/file"
        opener.open.side_effect = [io.BytesIO(json.dumps(data).encode())]
        with self.assertRaises(ValueError):
            install.official_asset(opener, asset, None, None)
        with self.assertRaises(ValueError):
            install.official_asset(opener, asset, "../other", digest(path))


if __name__ == "__main__":
    unittest.main()
