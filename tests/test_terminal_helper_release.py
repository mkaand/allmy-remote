"""Offline helper signing tests; ephemeral keys and inert synthetic binaries."""
import hashlib
import json
import pathlib
import subprocess
import sys
import tempfile
import unittest

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parents[1] / "scripts"))
from prepare_terminal_helper_release import BINARIES, PURPOSE, prepare


class TerminalHelperReleaseTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.base = pathlib.Path(temp.name)
        self.root = self.base / "artifacts"
        self.root.mkdir()
        self.output = self.base / "release"
        self.private = self.base / "private.pem"
        self.public = self.base / "public.pem"
        self.version, self.revision, self.sequence = "v0.2.1", "a" * 40, 212
        subprocess.run(["openssl", "genpkey", "-algorithm", "ED25519",
                        "-out", str(self.private)], check=True)
        subprocess.run(["openssl", "pkey", "-in", str(self.private), "-pubout",
                        "-out", str(self.public)], check=True)
        for directory, (platform, name) in BINARIES.items():
            source = self.root / directory
            source.mkdir()
            data = name.encode("ascii")
            (source / name).write_bytes(data)
            (source / "BUILD-INFO").write_text(
                f"version={self.version}\nrevision={self.revision}\nplatform={platform}\n"
                f"sequence={self.sequence}\n", encoding="ascii")
            (source / "SHA256SUMS").write_text(
                f"{hashlib.sha256(data).hexdigest()}  {name}\n", encoding="ascii")

    def assemble(self):
        return prepare(self.root, self.output, self.version, self.revision,
                       self.sequence, self.private, self.public)

    def test_complete_signed_helper_set(self):
        manifest = self.assemble()
        self.assertEqual(manifest["purpose"], PURPOSE)
        self.assertEqual(manifest["server_sequence"], self.sequence)
        self.assertEqual(json.loads((self.output / "terminal-helper-release.json").read_bytes()), manifest)
        self.assertEqual((self.output / "terminal-helper-release.json.sig").stat().st_size, 64)
        self.assertEqual({p.name for p in self.output.iterdir()},
                         {name for _, name in BINARIES.values()} |
                         {"terminal-helper-release.json", "terminal-helper-release.json.sig"})
        for platform, name in BINARIES.values():
            self.assertEqual(manifest["binaries"][platform]["sha256"],
                             hashlib.sha256((self.output / name).read_bytes()).hexdigest())

    def test_mixed_sequence_rejected(self):
        path = self.root / "linux" / "BUILD-INFO"
        path.write_text(path.read_text().replace("sequence=212", "sequence=211"))
        with self.assertRaisesRegex(RuntimeError, "identity mismatch"):
            self.assemble()
        self.assertFalse(self.output.exists())

    def test_tampered_binary_rejected(self):
        (self.root / "linux" / "allmy-terminal-helper").write_bytes(b"altered")
        with self.assertRaisesRegex(RuntimeError, "checksum mismatch"):
            self.assemble()
        self.assertFalse(self.output.exists())

    def test_ordinary_binary_rejected(self):
        (self.root / "windows" / "allmy-agent.exe").write_bytes(b"ordinary")
        with self.assertRaisesRegex(RuntimeError, "Incomplete"):
            self.assemble()
        self.assertFalse(self.output.exists())


if __name__ == "__main__":
    unittest.main()
