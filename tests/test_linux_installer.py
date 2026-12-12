"""Offline installation policy and trust-boundary tests; no host mutation."""
import importlib.util
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location("installer", Path(__file__).resolve().parents[1] / "deploy/linux/install-linux.py")
m = importlib.util.module_from_spec(spec)
spec.loader.exec_module(m)


class InstallerPolicy(unittest.TestCase):
    def test_exact_noble_only(self):
        for base, current, official, expected in (
            ("noble", m.BASE, m.BASE, "backport"),
            ("noble", m.PATCHED, m.BASE, "patched"),
            ("noble", m.BASE, m.BASE + ".1", "official"),
            ("noble", m.PATCHED, m.BASE + ".1", "official"),
            ("noble", "47.0-1", "47.0-1", "skip"),
            ("noble", "", m.BASE, "skip"),
            ("jammy", m.BASE, m.BASE, "skip"),
            ("resolute", m.BASE, m.BASE, "skip"),
        ):
            with self.subTest(base=base, current=current, official=official):
                self.assertEqual(m.portal_action(base, current, official), expected)

    def test_no_patch_without_opt_in(self):
        with patch.object(m, "installed", return_value=m.BASE), patch.object(m, "official_latest", return_value=m.BASE), patch.object(m, "apt_install") as apt:
            m.portal_install(Path("/unused"), "noble", False)
            apt.assert_not_called()

    def test_rollback_required(self):
        with patch.object(m, "installed", return_value=m.BASE), patch.object(m, "official_latest", return_value=""), patch.object(m, "available_versions", return_value=[]):
            with self.assertRaisesRegex(RuntimeError, "no rollback"):
                m.portal_install(Path("/unused"), "noble", True)

    def test_update_build_identity(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            info = root / "BUILD-INFO"
            info.write_text("version=v0.2.0-preview.169.1\nrevision=" + "a" * 40 +
                            "\nplatform=linux/amd64\n")
            self.assertEqual(m.bundle_version(root), "v0.2.0-preview.169.1")
            info.write_text("version=development\nrevision=" + "a" * 40 +
                            "\nplatform=linux/amd64\n")
            with self.assertRaisesRegex(RuntimeError, "build identity"):
                m.bundle_version(root)

    def test_update_units_are_manifest_owned(self):
        for name in m.UPDATE_UNITS:
            self.assertIn(name, m.EXPECTED)
            self.assertEqual(m.SHARED["/etc/systemd/system/" + name], name)

    def test_checksum_manifest_rejects_tampering_and_extra_file(self):
        # Exercise parser with synthetic files; root ownership checked by
        # separate production boundary. No privileged actions are invoked.
        with tempfile.TemporaryDirectory() as tmp, patch.object(m, "root_dir"), patch.object(m, "protected"):
            root = Path(tmp)
            for name in m.EXPECTED:
                (root / name).write_text(name)
            manifest = root / "INSTALL-SHA256SUMS"
            manifest.write_text("".join(f"{m.digest(root / n)}  {n}\n" for n in sorted(m.EXPECTED)))
            sha = m.digest(manifest)
            self.assertEqual(set(m.verify_bundle(root, sha)), m.EXPECTED)
            (root / "allmy-agent").write_text("changed")
            with self.assertRaisesRegex(RuntimeError, "checksum mismatch"):
                m.verify_bundle(root, sha)
            (root / "allmy-agent").write_text("allmy-agent")
            (root / "extra").touch()
            with self.assertRaisesRegex(RuntimeError, "Unexpected"):
                m.verify_bundle(root, sha)


if __name__ == "__main__":
    unittest.main()
