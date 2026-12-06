"""Offline tests of cross-platform client artifact completeness and provenance."""
import hashlib
import pathlib
import sys
import tempfile
import unittest

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parents[1] / "scripts"))
from verify_agent_set import PLATFORMS, verify

VERSION = "v0.2.0-preview.81.1"
REVISION = "a" * 40


class AgentSetTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = pathlib.Path(temp.name)
        for directory, (platform, binaries) in PLATFORMS.items():
            path = self.root / directory
            path.mkdir()
            (path / "BUILD-INFO").write_text(
                f"version={VERSION}\nrevision={REVISION}\nplatform={platform}\n", encoding="ascii")
            lines = []
            for binary in binaries:
                data = binary.encode("ascii")
                (path / binary).write_bytes(data)
                lines.append(f"{hashlib.sha256(data).hexdigest()}  {binary}")
            (path / "SHA256SUMS").write_text("\n".join(lines) + "\n", encoding="ascii")

    def test_complete_set(self):
        result = verify(self.root, VERSION, REVISION)
        self.assertEqual(set(result["platforms"]), {"windows/amd64", "linux/amd64"})

    def test_missing_platform_binary(self):
        (self.root / "linux" / "allmy-remote").unlink()
        with self.assertRaisesRegex(RuntimeError, "incomplete"):
            verify(self.root, VERSION, REVISION)

    def test_mixed_version(self):
        with self.assertRaisesRegex(RuntimeError, "identity mismatch"):
            verify(self.root, VERSION + "2", REVISION)

    def test_corrupted_binary(self):
        (self.root / "windows" / "allmy-agent.exe").write_bytes(b"changed")
        with self.assertRaisesRegex(RuntimeError, "checksum mismatch"):
            verify(self.root, VERSION, REVISION)


if __name__ == "__main__":
    unittest.main()
