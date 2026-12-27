"""Initialize the private volume as the image's unprivileged hc user."""

import os
from pathlib import Path
import re
import secrets
import stat
import tempfile


def prepare(directory: Path) -> None:
    key = directory / "secret-key"
    if not key.exists():
        if (directory / "hc.sqlite").exists() or key.is_symlink():
            raise RuntimeError("Missing signing key. Restore the original data volume.")
        # Publish only a completely written file. Linking without replacement
        # keeps a concurrent startup from overwriting a key already in use.
        fd, candidate = tempfile.mkstemp(dir=directory)
        try:
            with os.fdopen(fd, "wb") as tmp:
                tmp.write(secrets.token_urlsafe(64).encode("ascii"))
                tmp.flush()
                os.fsync(tmp.fileno())
            try:
                os.link(candidate, key)
            except FileExistsError:
                pass
        finally:
            Path(candidate).unlink(missing_ok=True)
    mode = key.lstat().st_mode
    if not stat.S_ISREG(mode) or (os.name == "posix" and mode & 0o077):
        raise RuntimeError("Expected a private regular signing key file.")
    if not re.fullmatch(rb"[A-Za-z0-9_-]{86}", key.read_bytes()):
        raise RuntimeError("Unexpected signing key format. Restore the original file.")


if __name__ == "__main__":
    os.umask(0o077)
    prepare(Path("/data"))
    entrypoint = "/opt/healthchecks/run.sh"
    os.execv(entrypoint, [entrypoint])
