"""Verify the complete same-revision preview client set, without executing artifacts."""
import hashlib
import json
import os
from pathlib import Path
import sys

PLATFORMS = {
    "windows": ("windows/amd64", ("allmy-agent.exe", "allmy-remote.exe")),
    "linux": ("linux/amd64", ("allmy-agent", "allmy-remote", "allmy-credential-broker")),
}


def require(condition, message):
    if not condition:
        raise RuntimeError(message)


def verify(root, version, revision):
    result = {"version": version, "revision": revision, "platforms": {}}
    for directory, (platform, binaries) in PLATFORMS.items():
        path = root / directory
        require({p.name for p in path.iterdir()} == set(binaries) | {"BUILD-INFO", "SHA256SUMS"},
                f"{platform}: incomplete or unexpected artifact contents")
        require(all(p.is_file() and not p.is_symlink() for p in path.iterdir()),
                f"{platform}: invalid artifact file")
        expected = [f"version={version}", f"revision={revision}", f"platform={platform}"]
        require((path / "BUILD-INFO").read_text(encoding="ascii").splitlines() == expected,
                f"{platform}: build identity mismatch")
        checksums = (path / "SHA256SUMS").read_text(encoding="ascii").splitlines()
        entries = {}
        for name in binaries:
            binary = path / name
            require(binary.stat().st_size > 0, f"{platform}: empty binary")
            with binary.open("rb") as stream:
                digest = hashlib.file_digest(stream, "sha256").hexdigest()
            require(f"{digest}  {name}" in checksums, f"{platform}: checksum mismatch: {name}")
            entries[name] = {"sha256": digest, "bytes": binary.stat().st_size}
        require(len(checksums) == len(binaries), f"{platform}: unexpected checksum entry")
        result["platforms"][platform] = entries
    return result


if __name__ == "__main__":
    version = "v0.2.0-preview." + os.environ["GITHUB_RUN_NUMBER"] + "." + os.environ["GITHUB_RUN_ATTEMPT"]
    print(json.dumps(verify(Path(sys.argv[1]), version, os.environ["GITHUB_SHA"]),
                     indent=2, sort_keys=True))
