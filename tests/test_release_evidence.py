"""Synthetic review artifacts; no registry, credentials or Docker mutation."""
import pathlib
import sys
import tempfile
import unittest

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parents[1] / "scripts"))
import release_evidence as e


def checksums(root, names, manifest="SHA256SUMS"):
    (root / manifest).write_text("".join(
        f"{e.file_descriptor(root / name)['sha256']}  {name}\n" for name in sorted(names)),
        encoding="ascii")


class EvidenceTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        root = pathlib.Path(temp.name)
        self.server, self.agents, self.installer, self.helpers = [
            root / name for name in ("server", "agents", "installer", "helpers")]
        for path in (self.server, self.agents, self.installer, self.helpers):
            path.mkdir()
        (self.server / "server.tar").write_bytes(b"synthetic exported image")
        (self.server / "image-id.txt").write_text("sha256:" + "a" * 64 + "\n")
        checksums(self.server, ("server.tar", "image-id.txt"))
        for directory, (platform, binaries) in e.PLATFORMS.items():
            path = self.agents / directory
            path.mkdir()
            for name in binaries:
                (path / name).write_bytes(name.encode())
            (path / "BUILD-INFO").write_text(
                f"version=v0.2.1\nrevision={'b' * 40}\nplatform={platform}\n")
            checksums(path, binaries)
        for name in e.installer_names():
            path = self.agents / "linux" / name
            (self.installer / name).write_bytes(
                e.INSTALLER.read_bytes() if name == "install-linux.py" else
                path.read_bytes() if path.exists() else name.encode())
        checksums(self.installer, e.installer_names(), "INSTALL-SHA256SUMS")
        for directory, (platform, name) in e.BINARIES.items():
            path = self.helpers / directory
            path.mkdir()
            (path / name).write_bytes(name.encode())
            (path / "BUILD-INFO").write_text(
                f"version=v0.2.1\nrevision={'b' * 40}\nplatform={platform}\nsequence=233\n")
            checksums(path, (name,))

    def evidence(self, **changes):
        args = dict(version="0.2.1", revision="b" * 40, sequence=233,
                    run_id="123", attempt="1", event="pull_request", pr_head="c" * 40)
        args.update(changes)
        return e.build_evidence(self.server, self.agents, self.installer, self.helpers, **args)

    def test_complete_review_evidence(self):
        value = self.evidence()
        self.assertEqual(value["identity"]["expected_schema"], 6)
        self.assertEqual(value["ci"]["pull_request_head"], "c" * 40)
        self.assertFalse(value["publication_authorized"])
        self.assertFalse(value["physical_acceptance"])
        self.assertFalse(value["terminal_helpers"]["production_signature"])

    def test_installer_rehashed_but_wrong_binary_is_rejected(self):
        (self.installer / "allmy-agent").write_bytes(b"wrong binary")
        checksums(self.installer, e.installer_names(), "INSTALL-SHA256SUMS")
        with self.assertRaisesRegex(RuntimeError, "Installer differs"):
            self.evidence()

    def test_installer_script_rehashed_but_wrong_revision_is_rejected(self):
        (self.installer / "install-linux.py").write_bytes(b"wrong installer")
        checksums(self.installer, e.installer_names(), "INSTALL-SHA256SUMS")
        with self.assertRaisesRegex(RuntimeError, "Installer script differs"):
            self.evidence()

    def test_server_tampering_rejected(self):
        (self.server / "server.tar").write_bytes(b"changed")
        with self.assertRaisesRegex(RuntimeError, "Evidence checksum mismatch"):
            self.evidence()

    def test_helper_sequence_mismatch(self):
        path = self.helpers / "linux" / "BUILD-INFO"
        path.write_text(path.read_text().replace("233", "234"))
        with self.assertRaisesRegex(RuntimeError, "Helper build identity"):
            self.evidence()

    def test_invalid_run_identity(self):
        for changes in ({"attempt": "0"}, {"pr_head": ""}, {"event": "workflow_dispatch"}):
            with self.subTest(changes=changes), self.assertRaises(RuntimeError):
                self.evidence(**changes)
