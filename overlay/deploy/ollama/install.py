"""Install only the standalone Ollama distribution into Orbit's private tools directory."""

import argparse
from contextlib import contextmanager
import hashlib
import json
import os
from pathlib import Path, PureWindowsPath
import platform
import re
import shutil
import stat
import subprocess
import sys
import tarfile
import tempfile
from urllib.parse import urlsplit
from urllib.request import build_opener, HTTPRedirectHandler, ProxyHandler
import zipfile


ASSETS = {"windows-amd64": "ollama-windows-amd64.zip", "linux-arm64": "ollama-linux-arm64.tar.zst"}
RELEASES = "https://api.github.com/repos/ollama/ollama/releases/"
DOWNLOAD = "https://github.com/ollama/ollama/releases/download/"
MAX_ARCHIVE = 12 * 1024**3
MAX_CONTENTS = 24 * 1024**3


def native_platform():
    machine = platform.machine().lower()
    if sys.platform == "win32" and machine in ("amd64", "x86_64"):
        return "windows-amd64"
    if sys.platform == "linux" and machine in ("arm64", "aarch64"):
        return "linux-arm64"
    raise ValueError("此安装器仅支持 Windows x64 和 Linux ARM64")


def default_orbit_dir():
    if sys.platform == "win32":
        return Path(os.environ["APPDATA"]) / "Orbit"
    return Path(os.environ.get("XDG_CONFIG_HOME") or Path.home() / ".config") / "Orbit"


class OfficialRedirect(HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        url = urlsplit(newurl)
        if url.scheme != "https" or url.netloc not in (
            "github.com", "api.github.com", "release-assets.githubusercontent.com",
            "objects.githubusercontent.com",
        ):
            raise ValueError("下载重定向不在官方来源范围内")
        return super().redirect_request(req, fp, code, msg, headers, newurl)


def official_asset(opener, asset, version, checksum):
    if version and not re.fullmatch(r"v[0-9]+\.[0-9]+\.[0-9]+", version):
        raise ValueError("仅支持正式发布的版本号，例如 v0.20.0")
    if version and checksum:
        return DOWNLOAD + version + "/" + asset, checksum
    endpoint = "tags/" + version if version else "latest"
    with opener.open(RELEASES + endpoint, timeout=30) as response:
        metadata = json.loads(response.read(2 * 1024**2))
    tag = metadata["tag_name"]
    if not re.fullmatch(r"v[0-9]+\.[0-9]+\.[0-9]+", tag) or (version and tag != version):
        raise ValueError("返回的版本不符合要求")
    url = DOWNLOAD + tag + "/" + asset
    for candidate in metadata["assets"]:
        if candidate["name"] == asset and candidate["browser_download_url"] == url:
            digest = candidate.get("digest") or ""
            if not re.fullmatch("sha256:[a-f0-9]{64}", digest):
                raise ValueError("官方元数据缺少 SHA-256，请指定版本和已独立核验的摘要")
            if checksum and checksum != digest[7:]:
                raise ValueError("指定的摘要与官方元数据不一致")
            return url, digest[7:]
    raise ValueError("本次官方发行没有适配此平台的独立服务包")


def verified_copy(source, path, expected):
    sha = hashlib.sha256()
    with path.open("xb") as dest:
        while chunk := source.read(1024**2):
            if dest.tell() + len(chunk) > MAX_ARCHIVE:
                raise ValueError("服务包超过大小限制")
            sha.update(chunk)
            dest.write(chunk)
    if sha.hexdigest() != expected:
        raise ValueError("SHA-256 校验失败，未安装")


def unpack_windows(archive, root):
    with zipfile.ZipFile(archive) as package:
        if sum(entry.file_size for entry in package.infolist()) > MAX_CONTENTS:
            raise ValueError("解包内容超过大小限制")
        for entry in package.infolist():
            name = PureWindowsPath(entry.filename)
            if (name.anchor or ".." in name.parts or ":" in entry.filename
                    or stat.S_ISLNK(entry.external_attr >> 16)
                    or any(part.endswith((".", " ")) or re.fullmatch(
                           r"(?i)(?:con|prn|aux|nul|com[1-9]|lpt[1-9])(?:\..*)?", part)
                           for part in name.parts)):
                raise ValueError("ZIP 内含不安全的路径")
            dest = root.joinpath(*name.parts)
            if entry.is_dir():
                dest.mkdir(parents=True, exist_ok=True)
            else:
                dest.parent.mkdir(parents=True, exist_ok=True)
                with package.open(entry) as source, dest.open("xb") as output:
                    shutil.copyfileobj(source, output, 1024**2)


@contextmanager
def zstd_reader(archive):
    if sys.version_info >= (3, 14):
        from compression import zstd
        with zstd.open(archive, "rb") as source:
            yield source
        return
    if not Path("/usr/bin/zstd").is_file():
        raise ValueError("请先安装系统 zstd 工具，或使用支持 zstd 的 Python 3.14+")
    with subprocess.Popen(["/usr/bin/zstd", "-dcq", "--", str(archive)],
                          stdout=subprocess.PIPE) as proc:
        try:
            yield proc.stdout
            while proc.stdout.read(1024**2):
                pass
            if proc.wait() != 0:
                raise ValueError("zstd 解压失败")
        finally:
            if proc.poll() is None:
                proc.kill()


def unpack_linux(archive, root):
    if not hasattr(tarfile, "data_filter"):
        raise ValueError("请安装带 tarfile.data_filter 的新版 Python")
    total = 0

    def safe_member(member, dest):
        nonlocal total
        total += member.size
        if total > MAX_CONTENTS or member.name.startswith("/") or ".." in Path(member.name).parts:
            raise ValueError("tar 包大小或路径不符合要求")
        return tarfile.data_filter(member, dest)

    with zstd_reader(archive) as source, tarfile.open(fileobj=source, mode="r|") as package:
        package.extractall(path=root, filter=safe_member)


def verify_layout(root, target):
    win = target == "windows-amd64"
    exe = root / ("ollama.exe" if win else "bin/ollama")
    libs = root / "lib" / "ollama"
    if exe.is_symlink() or not exe.is_file() or not libs.is_dir() or not any(libs.iterdir()):
        raise ValueError("发行包缺少主程序或配套的 lib/ollama 目录")
    with exe.open("rb") as stream:
        header = stream.read(64)
        if win and len(header) == 64 and header[:2] == b"MZ":
            stream.seek(int.from_bytes(header[60:64], "little"))
            if stream.read(6) == b"PE\0\0\x64\x86":
                return
        if not win and header.startswith(b"\x7fELF\x02\x01") and header[18:20] == b"\xb7\0":
            exe.chmod(0o755)
            return
    raise ValueError("主程序与目标平台或 CPU 架构不符")


def install(orbit_dir, target, archive=None, checksum=None, version=None):
    if checksum:
        checksum = checksum.lower()
        if not re.fullmatch("[a-f0-9]{64}", checksum):
            raise ValueError("SHA-256 应为 64 位十六进制字符串")
    if archive and (not checksum or version):
        raise ValueError("离线安装请同时提供 --archive 和 --sha256，省略 --version")
    asset = ASSETS[target]
    root = orbit_dir.resolve()
    parent = root / "tools" / "bin"
    dest = parent / "ai"
    if os.path.lexists(dest):
        raise FileExistsError("目标 tools/bin/ai 已存在，保留原有安装")
    if parent.resolve() != parent:
        raise ValueError("工具目录经过链接或重定向，已中止安装")
    parent.mkdir(mode=0o700, parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(prefix=".ollama-", dir=parent) as staging:
        package = Path(staging) / asset
        if archive:
            with archive.open("rb") as source:
                verified_copy(source, package, checksum)
        else:
            opener = build_opener(ProxyHandler({}), OfficialRedirect())
            url, expected = official_asset(opener, asset, version, checksum)
            print(f"下载 {url}\nSHA-256 {expected}", flush=True)
            with opener.open(url, timeout=120) as source:
                verified_copy(source, package, expected)
        unpacked = Path(staging) / "payload"
        unpacked.mkdir(mode=0o700)
        if target == "windows-amd64":
            unpack_windows(package, unpacked)
        else:
            unpack_linux(package, unpacked)
        verify_layout(unpacked, target)
        if os.path.lexists(dest):
            raise FileExistsError("另一个安装已创建目标，现有目录保持不变")
        unpacked.rename(dest)
    return dest


def main():
    parser = argparse.ArgumentParser(description="将 Ollama 独立服务包安装到 Orbit 工具目录，不启动程序或下载模型")
    parser.add_argument("--orbit-dir", type=Path, help="services.json 所在的本机目录")
    parser.add_argument("--version", help="指定稳定版本，例如 v0.20.0；省略时获取最新正式版")
    parser.add_argument("--archive", type=Path, help="本机官方发行包，可离线安装")
    parser.add_argument("--sha256", help="指定已核验的 SHA-256，离线模式必填")
    args = parser.parse_args()
    try:
        target = native_platform()
        if target == "linux-arm64":
            if not hasattr(tarfile, "data_filter"):
                raise ValueError("请先安装带 tarfile.data_filter 的新版 Python")
            if sys.version_info >= (3, 14):
                from compression import zstd  # verify decoder before downloading
            elif not os.access("/usr/bin/zstd", os.X_OK):
                raise ValueError("请先安装系统 zstd 工具，或使用支持 zstd 的 Python 3.14+")
        dest = install(args.orbit_dir or default_orbit_dir(), target,
                       args.archive, args.sha256, args.version)
    except (OSError, ValueError, KeyError, tarfile.TarError, zipfile.BadZipFile, ImportError) as exc:
        parser.exit(1, f"安装失败，{exc}\n")
    print(f"已安装至 {dest}。在 Orbit 工作台重新检测 AI 分析接口。")


if __name__ == "__main__":
    main()
