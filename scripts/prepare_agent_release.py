"""Build and sign immutable agent release assets from the tested CI binary set.

No download, execution, publication or device installation happens here.
"""
import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import tempfile
import zipfile

from verify_agent_set import PLATFORMS, require, verify

MAX_BINARY = 64 * 1024 * 1024
MAX_PACKAGE = 192 * 1024 * 1024
MAX_MANIFEST = 64 * 1024
VERSION = re.compile(r"v0[.]2[.](?:0-preview[.]([1-9][0-9]{0,19})[.]([1-9][0-9]{0,19})|([1-9][0-9]{0,19}))")
REVISION = re.compile(r"[0-9a-f]{40}")
ASSETS = {
    "windows": "allmy-agent-windows-amd64.zip",
    "linux": "allmy-agent-linux-amd64.zip",
}
ED25519_SPKI_PREFIX = bytes.fromhex("302a300506032b6570032100")


def descriptor(path):
    with path.open("rb") as stream:
        digest = hashlib.file_digest(stream, "sha256").hexdigest()
    return {"bytes": path.stat().st_size, "sha256": digest}


def release_kind(version):
    match = VERSION.fullmatch(version)
    require(match is not None, "invalid release version")
    if match[3] is not None:
        require(int(match[3]) < 2**64, "invalid release version")
        return "stable"
    require(all(int(value) < 2**64 for value in match.groups()[:2]),
            "invalid release version")
    return "preview"


def prepare(root, output, version, revision, min_server, max_server,
            signing_key, public_key):
    match = VERSION.fullmatch(version)
    require(match is not None and REVISION.fullmatch(revision) is not None,
            "invalid release identity")
    kind = release_kind(version)
    require(type(min_server) is int and type(max_server) is int
            and 0 < min_server <= max_server < 2**64
            and (kind == "stable" or max_server == int(match[1])),
            "invalid compatibility range")
    require(not os.path.lexists(output), "release output already exists")
    require(output.parent.is_dir(), "release output parent missing")
    verified = verify(root, version, revision)
    manifest = {
        "schema": 1, "version": version, "revision": revision,
        "min_server_sequence": min_server, "max_server_sequence": max_server,
        "platforms": {},
    }
    # An explicit public key is supplied independently from the signing key.
    # Reject other algorithms before signing and never print private material.
    public_der = subprocess.run(
        ["openssl", "pkey", "-pubin", "-in", str(public_key), "-outform", "DER"],
        check=True, stdout=subprocess.PIPE).stdout
    require(len(public_der) == len(ED25519_SPKI_PREFIX) + 32
            and public_der.startswith(ED25519_SPKI_PREFIX), "expected Ed25519 public key")
    temp = Path(tempfile.mkdtemp(prefix=".agent-release-", dir=output.parent))
    try:
        for directory, (platform, binaries) in PLATFORMS.items():
            asset = ASSETS[directory]
            target = temp / asset
            entries = verified["platforms"][platform]
            with zipfile.ZipFile(target, "x", compression=zipfile.ZIP_DEFLATED,
                                 compresslevel=6, allowZip64=False) as archive:
                for name in binaries:
                    expected = entries[name]
                    require(0 < expected["bytes"] <= MAX_BINARY,
                            "binary exceeds release size limit")
                    with (root / directory / name).open("rb") as stream:
                        data = stream.read(MAX_BINARY + 1)
                    require(len(data) == expected["bytes"] and
                            hashlib.sha256(data).hexdigest() == expected["sha256"],
                            "binary changed after artifact verification")
                    member = zipfile.ZipInfo(name)
                    member.create_system = 3
                    member.external_attr = 0o100644 << 16
                    member.compress_type = zipfile.ZIP_DEFLATED
                    archive.writestr(member, data, compresslevel=6)
            info = descriptor(target)
            require(0 < info["bytes"] <= MAX_PACKAGE, "package exceeds size limit")
            manifest["platforms"][platform] = {
                **info, "asset": asset, "binaries": entries,
            }
        metadata = temp / "agent-release.json"
        signature = temp / "agent-release.json.sig"
        raw = (json.dumps(manifest, sort_keys=True, separators=(",", ":")) + "\n").encode("ascii")
        require(len(raw) <= MAX_MANIFEST, "manifest exceeds size limit")
        metadata.write_bytes(raw)
        subprocess.run(["openssl", "pkeyutl", "-sign", "-rawin", "-inkey",
                        str(signing_key), "-in", str(metadata), "-out", str(signature)],
                       check=True, stdout=subprocess.DEVNULL)
        require(signature.stat().st_size == 64, "invalid Ed25519 signature size")
        subprocess.run(["openssl", "pkeyutl", "-verify", "-pubin", "-rawin", "-inkey",
                        str(public_key), "-in", str(metadata), "-sigfile", str(signature)],
                       check=True, stdout=subprocess.DEVNULL)
        require(not os.path.lexists(output), "release output already exists")
        temp.rename(output)
    finally:
        if temp.exists():
            shutil.rmtree(temp)
    return manifest


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--root", required=True, type=Path)
    parser.add_argument("--output", required=True, type=Path)
    parser.add_argument("--version", required=True)
    parser.add_argument("--revision", required=True)
    parser.add_argument("--min-server", required=True, type=int)
    parser.add_argument("--max-server", required=True, type=int)
    parser.add_argument("--signing-key", required=True, type=Path)
    parser.add_argument("--public-key", required=True, type=Path)
    args = parser.parse_args()
    prepare(args.root, args.output, args.version, args.revision,
            args.min_server, args.max_server, args.signing_key, args.public_key)
    print("Signed release assets prepared and verified.")


if __name__ == "__main__":
    main()
