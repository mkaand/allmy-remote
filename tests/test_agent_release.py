"""Release assembly tests use ephemeral keys and synthetic CI artifacts."""
import hashlib
import json
import pathlib
import subprocess
import sys
import tempfile
import unittest
import zipfile

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parents[1] / "scripts"))
from prepare_agent_release import ASSETS, prepare
from verify_agent_set import PLATFORMS

VERSION = "v0.2.0-preview.156.1"
REVISION = "a" * 40


class ReleaseTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = pathlib.Path(temp.name)
        self.artifacts = self.root / "artifacts"
        self.artifacts.mkdir()
        self.output = self.root / "release"
        self.private = self.root / "test-private.pem"
        self.public = self.root / "test-public.pem"
        subprocess.run(["openssl", "genpkey", "-algorithm", "ED25519",
                        "-out", str(self.private)], check=True)
        subprocess.run(["openssl", "pkey", "-in", str(self.private), "-pubout",
                        "-out", str(self.public)], check=True)
        for directory, (platform, binaries) in PLATFORMS.items():
            path = self.artifacts / directory
            path.mkdir()
            (path / "BUILD-INFO").write_text(
                f"version={VERSION}\nrevision={REVISION}\nplatform={platform}\n", encoding="ascii")
            lines = []
            for binary in binaries:
                data = binary.encode("ascii")
                (path / binary).write_bytes(data)
                lines.append(f"{hashlib.sha256(data).hexdigest()}  {binary}")
            (path / "SHA256SUMS").write_text("\n".join(lines) + "\n", encoding="ascii")

    def assemble(self, min_server=155, max_server=156):
        return prepare(self.artifacts, self.output, VERSION, REVISION,
                       min_server, max_server, self.private, self.public)

    def test_signed_complete_set(self):
        manifest = self.assemble()
        expected = set(ASSETS.values()) | {"agent-release.json", "agent-release.json.sig"}
        self.assertEqual({p.name for p in self.output.iterdir()}, expected)
        self.assertEqual(json.loads((self.output / "agent-release.json").read_bytes()), manifest)
        self.assertEqual((self.output / "agent-release.json.sig").stat().st_size, 64)
        for directory, (platform, binaries) in PLATFORMS.items():
            info = manifest["platforms"][platform]
            package = self.output / ASSETS[directory]
            self.assertEqual(info["sha256"], hashlib.sha256(package.read_bytes()).hexdigest())
            self.assertEqual(info["bytes"], package.stat().st_size)
            with zipfile.ZipFile(package) as z:
                self.assertEqual(set(z.namelist()), set(binaries))
                for name in binaries:
                    self.assertEqual(z.read(name), (self.artifacts / directory / name).read_bytes())
        with self.assertRaisesRegex(RuntimeError, "already exists"):
            self.assemble()

    def test_stable_signed_release_uses_independent_server_sequence(self):
        version = "v0.2.1"
        for directory, _ in PLATFORMS.items():
            info = self.artifacts / directory / "BUILD-INFO"
            info.write_text(info.read_text(encoding="ascii").replace(VERSION, version),
                            encoding="ascii")
        manifest = prepare(self.artifacts, self.output, version, REVISION,
                           209, 209, self.private, self.public)
        self.assertEqual(manifest["version"], version)
        self.assertEqual(manifest["min_server_sequence"], 209)
        self.assertEqual(manifest["max_server_sequence"], 209)
        self.assertEqual((self.output / "agent-release.json.sig").stat().st_size, 64)

    def test_corrupt_set_not_published(self):
        (self.artifacts / "linux" / "allmy-remote").write_bytes(b"changed")
        with self.assertRaisesRegex(RuntimeError, "checksum mismatch"):
            self.assemble()
        self.assertFalse(self.output.exists())

    def test_invalid_compatibility(self):
        with self.assertRaisesRegex(RuntimeError, "compatibility"):
            self.assemble(max_server=157)
        self.assertFalse(self.output.exists())

    def test_wrong_public_key(self):
        other = self.root / "other.pem"
        subprocess.run(["openssl", "genpkey", "-algorithm", "ED25519",
                        "-out", str(other)], check=True)
        subprocess.run(["openssl", "pkey", "-in", str(other), "-pubout",
                        "-out", str(self.public)], check=True)
        with self.assertRaises(subprocess.CalledProcessError):
            self.assemble()
        self.assertFalse(self.output.exists())
        self.assertEqual(list(self.root.glob(".agent-release-*")), [])


if __name__ == "__main__":
    unittest.main()
