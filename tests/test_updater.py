"""Offline updater state-machine and security-contract tests."""
import copy
import hashlib
import json
from pathlib import Path
import sys
import tempfile
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "deploy" / "updater"))
import updater as u


def release(seq):
    return {"digest": "sha256:" + format(seq, "064x"),
            "image_id": "sha256:" + format(seq + 100, "064x"),
            "revision": format(seq, "040x"), "version": "0.2.0-preview." + str(seq), "sequence": seq}


class FakeRuntime:
    def __init__(self, store, old, candidate):
        self.store, self.running, self.next = store, old, candidate
        self.events = []
        self.fail_apply = False
        self.fail_verify = False
        self.fail_recovery = False
        self.bad_schema = False
        self.fail_after_apply = False
        self.discovery_changes = False
        self.first = True

    def verify(self, value, **kwargs):
        self.events.append(("verify", value["sequence"]))
        self.store.selected(value)
        u.require(self.running == value, "Runtime mismatch")
        if self.fail_verify and value == self.next:
            raise RuntimeError("Candidate not ready")
        if self.fail_recovery and value != self.next:
            raise RuntimeError("Recovery failed")

    def discover(self):
        self.events.append(("discover",))
        if self.discovery_changes and not self.first:
            return release(70)["digest"], release(70)["image_id"]
        self.first = False
        return self.next["digest"], self.next["image_id"]

    def candidate(self, discovered):
        self.events.append(("pull",))
        return self.next

    def db(self, **kwargs):
        self.events.append(("db",))
        u.require(not self.bad_schema, "Unsupported live SQLite schema")

    def local(self, value):
        self.events.append(("local", value["sequence"]))

    def apply(self, value):
        self.events.append(("apply", value["sequence"]))
        assert self.store.journal.exists()
        self.store.selected(value)
        if self.fail_apply and value == self.next:
            raise RuntimeError("Apply failed")
        self.running = value
        if self.fail_after_apply and value == self.next:
            self.bad_schema = True
            raise RuntimeError("Schema changed")


class UpdaterTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.store = u.Store(Path(self.tmp.name))
        self.old, self.new = release(67), release(69)
        self.state = {"current": self.old, "previous": None}
        u.atomic_json(self.store.state, self.state)
        self.store.select(self.old)
        self.runtime = FakeRuntime(self.store, self.old, self.new)

    def test_no_update_no_pull_or_restart(self):
        self.runtime.next = self.old
        before = self.store.state.read_bytes(), self.store.override.read_bytes()
        self.assertEqual(u.update(self.store, self.runtime), "NO_UPDATE")
        self.assertEqual(self.runtime.events, [("verify", 67), ("discover",)])
        self.assertEqual(before, (self.store.state.read_bytes(), self.store.override.read_bytes()))

    def test_check_only_never_pulls(self):
        self.assertEqual(u.update(self.store, self.runtime, True), "UPDATE_AVAILABLE")
        self.assertEqual(self.runtime.events, [("verify", 67), ("discover",)])
        self.assertFalse(self.store.journal.exists())

    def test_success_and_no_update(self):
        self.assertEqual(u.update(self.store, self.runtime), "UPDATED")
        self.assertEqual(self.store.current(), {"current": self.new, "previous": self.old})
        self.assertFalse(self.store.journal.exists())
        self.assertEqual(u.update(self.store, self.runtime), "NO_UPDATE")
        self.assertEqual([x for x in self.runtime.events if x[0] == "apply"], [("apply", 69)])

    def test_apply_failure_rolls_back_and_rejects(self):
        self.runtime.fail_apply = True
        self.assertEqual(u.update(self.store, self.runtime), "ROLLED_BACK")
        self.assertEqual(self.store.current(), self.state)
        self.assertEqual(self.store.rejects(), {self.new["digest"]: 69})
        self.assertEqual(u.update(self.store, self.runtime), "REJECTED_DIGEST")
        self.assertEqual([x for x in self.runtime.events if x[0] == "apply"], [("apply", 69), ("apply", 67)])

    def test_verify_failure_rolls_back(self):
        self.runtime.fail_verify = True
        self.assertEqual(u.update(self.store, self.runtime), "ROLLED_BACK")
        self.assertEqual(self.runtime.running, self.old)

    def test_changed_schema_blocks_rollback_and_retains_journal(self):
        self.runtime.fail_after_apply = True
        with self.assertRaisesRegex(RuntimeError, "SQLite schema"):
            u.update(self.store, self.runtime)
        self.assertTrue(self.store.journal.exists())
        self.assertEqual(self.runtime.running, self.new)
        self.assertNotIn(("apply", 67), self.runtime.events)

    def test_pending_transaction_recovery(self):
        u.atomic_json(self.store.journal, {"previous_state": self.state, "candidate": self.new})
        self.store.select(self.new)
        self.runtime.running = self.new
        with self.assertRaisesRegex(RuntimeError, "Pending transaction"):
            u.update(self.store, self.runtime, True)
        self.assertEqual(u.update(self.store, self.runtime), "RECOVERED")
        self.assertEqual(self.runtime.running, self.old)
        self.assertFalse(self.store.journal.exists())

    def test_committed_transaction_finishes_without_restart(self):
        u.atomic_json(self.store.journal, {"previous_state": self.state, "candidate": self.new})
        u.atomic_json(self.store.state, {"current": self.new, "previous": self.old})
        self.store.select(self.new)
        self.runtime.running = self.new
        self.assertEqual(u.update(self.store, self.runtime), "RECOVERED")
        self.assertEqual(self.runtime.events, [("verify", 69)])

    def test_failed_recovery_retains_journal(self):
        u.atomic_json(self.store.journal, {"previous_state": self.state, "candidate": self.new})
        self.store.select(self.new)
        self.runtime.running = self.new
        self.runtime.fail_recovery = True
        with self.assertRaisesRegex(RuntimeError, "Recovery failed"):
            u.update(self.store, self.runtime)
        self.assertTrue(self.store.journal.exists())

    def test_non_increasing_replay_and_rejected_high_water(self):
        for seq in (66, 67):
            self.runtime.next = release(seq)
            if seq == 67:
                self.runtime.next["digest"] = "sha256:" + "f" * 64
            with self.assertRaisesRegex(RuntimeError, "Non-increasing"):
                u.update(self.store, self.runtime)
        self.store.reject(release(70))
        self.runtime.next = self.new
        with self.assertRaisesRegex(RuntimeError, "Non-increasing"):
            u.update(self.store, self.runtime)
        self.assertFalse(self.store.journal.exists())

    def test_discovery_change_blocks_transaction(self):
        self.runtime.discovery_changes = True
        with self.assertRaisesRegex(RuntimeError, "Preview changed"):
            u.update(self.store, self.runtime)
        self.assertFalse(self.store.journal.exists())

    def test_override_drift_blocks_update(self):
        self.store.select(self.new)
        with self.assertRaisesRegex(RuntimeError, "Selected image"):
            u.update(self.store, self.runtime)
        self.assertNotIn(("pull",), self.runtime.events)

    def test_manifest_validation(self):
        body = json.dumps({"schemaVersion": 2, "mediaType": u.MEDIA_TYPES[0],
                           "config": {"digest": self.new["image_id"]},
                           "layers": [{"digest": self.new["digest"]}]}).encode()
        digest = "sha256:" + hashlib.sha256(body).hexdigest()
        headers = {"Content-Type": u.MEDIA_TYPES[0], "Docker-Content-Digest": digest}
        self.assertEqual(u.manifest(body, headers), (digest, self.new["image_id"]))
        headers["Docker-Content-Digest"] = self.old["digest"]
        with self.assertRaisesRegex(RuntimeError, "digest mismatch"):
            u.manifest(body, headers)
        headers["Content-Type"] = "application/vnd.oci.image.index.v1+json"
        with self.assertRaisesRegex(RuntimeError, "Unsupported"):
            u.manifest(body, headers)

    def test_invalid_release(self):
        for field, value in (("sequence", True), ("digest", "preview"), ("revision", "master"), ("version", "development")):
            with self.assertRaises(RuntimeError):
                u.validate_release(dict(self.new, **{field: value}))

    def test_image_contract(self):
        release = self.new
        obj = {"Id": release["image_id"], "Os": "linux", "Architecture": "amd64",
               "RepoDigests": [u.ref(release)], "Config": {"User": "65532:65532", "Entrypoint": ["/allmy-remote"],
               "Labels": {"org.opencontainers.image.source": u.SOURCE,
                          "org.opencontainers.image.version": release["version"],
                          "org.opencontainers.image.revision": release["revision"],
                          "io.allmy.remote.release.sequence": str(release["sequence"]), "io.allmy.remote.schema": "4"}}}
        self.assertEqual(u.image_release(obj, release["digest"], release["image_id"]), release)
        obj["Config"]["Labels"]["io.allmy.remote.schema"] = "5"
        with self.assertRaisesRegex(RuntimeError, "schema"):
            u.image_release(obj, release["digest"], release["image_id"])


class ComposeRegressionTests(unittest.TestCase):
    """Replay the complete, nonsecret JSON emitted by CI #69, Compose 2.38.2."""

    def setUp(self):
        fixture = Path(__file__).resolve().parent / "fixtures" / "compose-2.38.2-ci69.json"
        self.cfg = json.loads(fixture.read_text())
        self.selected = self.cfg["services"]["server"]["image"]

    def contract(self, cfg=None, selected=None):
        return u.compose_contract(self.cfg if cfg is None else cfg, u.PROJECT,
                                  u.PORT, u.VOLUME, self.selected if selected is None else selected)

    def test_exact_ci69_fixture(self):
        self.assertEqual(self.cfg["networks"]["default"]["ipam"], {})
        self.assertEqual(len(self.contract()), 64)

    def test_safe_serialization_equivalence(self):
        expected = self.contract()
        for null_fields in (False, True):
            for empty_ipam in (False, True):
                with self.subTest(null_fields=null_fields, empty_ipam=empty_ipam):
                    cfg = copy.deepcopy(self.cfg)
                    if not null_fields:
                        for key in ("command", "entrypoint"):
                            cfg["services"]["server"].pop(key)
                    if not empty_ipam:
                        cfg["networks"]["default"].pop("ipam")
                    self.assertEqual(self.contract(cfg), expected)

    def test_only_image_is_ignored_for_release_fingerprint(self):
        cfg = copy.deepcopy(self.cfg)
        other = u.IMAGE + "@sha256:" + "b" * 64
        cfg["services"]["server"]["image"] = other
        self.assertEqual(self.contract(cfg, other), self.contract())
        with self.assertRaises(RuntimeError):
            self.contract(cfg)
        cfg["services"]["server"]["environment"]["ALLMY_ORIGIN"] = "https://changed.invalid"
        self.assertNotEqual(self.contract(cfg, other), self.contract())

    def test_real_fixture_rejects_unsafe_changes(self):
        mutations = (
            ("network name", lambda c: c["networks"]["default"].update(name="wrong")),
            ("network external", lambda c: c["networks"]["default"].update(external=False)),
            ("network external integer", lambda c: c["networks"]["default"].update(external=1)),
            ("network ipam subnet", lambda c: c["networks"]["default"].update(ipam={"config": [{"subnet": "192.0.2.0/24"}]})),
            ("network ipam driver", lambda c: c["networks"]["default"].update(ipam={"driver": "default"})),
            ("network ipam null", lambda c: c["networks"]["default"].update(ipam=None)),
            ("network ipam list", lambda c: c["networks"]["default"].update(ipam=[])),
            ("network driver", lambda c: c["networks"]["default"].update(driver="bridge")),
            ("network static IP", lambda c: c["services"]["server"]["networks"].update(default={"ipv4_address": "192.0.2.2"})),
            ("second network", lambda c: c["networks"].update(other={"name": "other", "external": True})),
            ("command empty", lambda c: c["services"]["server"].update(command=[])),
            ("command override", lambda c: c["services"]["server"].update(command=["init-admin"])),
            ("entrypoint empty", lambda c: c["services"]["server"].update(entrypoint=[])),
            ("entrypoint override", lambda c: c["services"]["server"].update(entrypoint=["/bin/sh"])),
            ("public bind", lambda c: c["services"]["server"]["ports"][0].update(host_ip="0.0.0.0")),
            ("extra volume", lambda c: c["services"]["server"]["volumes"].append({"type": "bind", "source": "/", "target": "/host"})),
            ("volume external", lambda c: c["volumes"]["preview-data"].update(external=False)),
            ("volume name", lambda c: c["volumes"]["preview-data"].update(name="wrong")),
            ("privileged", lambda c: c["services"]["server"].update(privileged=True)),
            ("root user", lambda c: c["services"]["server"].update(user="0:0")),
            ("writable rootfs", lambda c: c["services"]["server"].update(read_only=False)),
            ("capability", lambda c: c["services"]["server"].update(cap_add=["SYS_ADMIN"])),
            ("security options", lambda c: c["services"]["server"].update(security_opt=[])),
            ("restart", lambda c: c["services"]["server"].update(restart="no")),
            ("memory", lambda c: c["services"]["server"].update(mem_limit="536870912")),
            ("pids", lambda c: c["services"]["server"].update(pids_limit=128)),
            ("build", lambda c: c["services"]["server"].update(build={"context": "."})),
            ("environment", lambda c: c["services"]["server"]["environment"].update(UNEXPECTED="value")),
        )
        for name, mutate in mutations:
            with self.subTest(name=name):
                cfg = copy.deepcopy(self.cfg)
                mutate(cfg)
                with self.assertRaises(RuntimeError):
                    self.contract(cfg)


if __name__ == "__main__":
    unittest.main()
