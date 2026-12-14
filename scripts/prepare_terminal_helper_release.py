"""Assemble a separately signed terminal-helper set from exact CI inputs.

No publication, execution, installation or elevation occurs here.
"""
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import tempfile

from prepare_agent_release import (ED25519_SPKI_PREFIX, MAX_BINARY, MAX_MANIFEST,
                                   REVISION, descriptor, release_kind)
from verify_agent_set import require

PURPOSE = "allmy.remote.terminal-helper.v1"
BINARIES = {
    "linux": ("linux/amd64", "allmy-terminal-helper"),
    "windows": ("windows/amd64", "allmy-terminal-helper.exe"),
}


def prepare(root, output, version, revision, sequence, signing_key, public_key):
    require(release_kind(version) == "stable" and REVISION.fullmatch(revision),
            "Invalid stable helper identity")
    require(type(sequence) is int and 0 < sequence < 2**64, "Invalid helper sequence")
    require(not os.path.lexists(output) and output.parent.is_dir(), "Unsafe helper output")
    require(root.is_dir() and not root.is_symlink()
            and {p.name for p in root.iterdir()} == set(BINARIES),
            "Unexpected helper artifact set")
    public_der = subprocess.run(
        ["openssl", "pkey", "-pubin", "-in", str(public_key), "-outform", "DER"],
        check=True, stdout=subprocess.PIPE).stdout
    require(len(public_der) == len(ED25519_SPKI_PREFIX) + 32
            and public_der.startswith(ED25519_SPKI_PREFIX), "Expected Ed25519 public key")
    manifest = {"schema": 1, "purpose": PURPOSE, "version": version,
                "revision": revision, "server_sequence": sequence, "binaries": {}}
    temp = Path(tempfile.mkdtemp(prefix=".terminal-helper-release-", dir=output.parent))
    try:
        for directory, (platform, name) in BINARIES.items():
            source = root / directory
            require(source.is_dir() and not source.is_symlink()
                    and {p.name for p in source.iterdir()} == {name, "BUILD-INFO", "SHA256SUMS"},
                    "Incomplete helper artifact")
            require(all(p.is_file() and not p.is_symlink() for p in source.iterdir()),
                    "Unsafe helper artifact")
            require((source / "BUILD-INFO").read_text(encoding="ascii").splitlines() ==
                    [f"version={version}", f"revision={revision}", f"platform={platform}",
                     f"sequence={sequence}"], "Helper build identity mismatch")
            binary = source / name
            require(0 < binary.stat().st_size <= MAX_BINARY, "Invalid helper binary size")
            with binary.open("rb") as stream:
                data = stream.read(MAX_BINARY + 1)
            require(0 < len(data) <= MAX_BINARY, "Invalid helper binary size")
            digest = hashlib.sha256(data).hexdigest()
            require((source / "SHA256SUMS").read_text(encoding="ascii").splitlines() ==
                    [f"{digest}  {name}"], "Helper checksum mismatch")
            (temp / name).write_bytes(data)
            manifest["binaries"][platform] = {"name": name, **descriptor(temp / name)}
        metadata = temp / "terminal-helper-release.json"
        signature = temp / "terminal-helper-release.json.sig"
        raw = (json.dumps(manifest, sort_keys=True, separators=(",", ":")) + "\n").encode("ascii")
        require(len(raw) <= MAX_MANIFEST, "Helper manifest exceeds limit")
        metadata.write_bytes(raw)
        subprocess.run(["openssl", "pkeyutl", "-sign", "-rawin", "-inkey",
                        str(signing_key), "-in", str(metadata), "-out", str(signature)],
                       check=True, stdout=subprocess.DEVNULL)
        require(signature.stat().st_size == 64, "Invalid helper signature size")
        subprocess.run(["openssl", "pkeyutl", "-verify", "-pubin", "-rawin", "-inkey",
                        str(public_key), "-in", str(metadata), "-sigfile", str(signature)],
                       check=True, stdout=subprocess.DEVNULL)
        require(not os.path.lexists(output), "Helper output already exists")
        temp.rename(output)
    finally:
        if temp.exists():
            shutil.rmtree(temp)
    return manifest
