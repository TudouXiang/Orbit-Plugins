"""Accept only the loopback URL or a single Orbit-guarded Tailscale origin."""

import os as _os
import re as _re
from urllib.parse import urlsplit as _urlsplit


_local = "http://127.0.0.1:18083"
_root = _os.environ["SITE_ROOT"]
_host_label = r"[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?"
ALLOWED_HOSTS = ["127.0.0.1"]

if _root != _local:
    if not _re.fullmatch(
        rf"https://{_host_label}\.{_host_label}\.ts\.net(?::[1-9][0-9]{{0,4}})?", _root
    ):
        raise ValueError("Expected a Tailscale HTTPS origin without a path.")
    _url = _urlsplit(_root)
    _port = _url.port  # Reject ports above 65535 before starting the server.
    ALLOWED_HOSTS.append(_url.hostname)
    # Orbit verifies the external Origin and owner before rewriting the
    # upstream Origin to loopback. It sets X-Forwarded-Host to the verified
    # Tailscale authority. Do not disable Django's CSRF token checks.
    USE_X_FORWARDED_HOST = True
    CSRF_TRUSTED_ORIGINS = [_local]
    CSRF_COOKIE_SECURE = True
    SESSION_COOKIE_SECURE = True
