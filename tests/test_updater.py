"""Offline updater state-machine and security-contract tests."""
import copy
import hashlib
import json
from pathlib import Path
import sys
import tempfile
import unittest
from unittest.mock import patch
import sqlite3
import os

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "deploy" / "updater"))
import updater as u


def release(seq):
    return {"digest": "sha256:" + format(seq, "064x"),
            "config_digest": "sha256:" + format(seq + 100, "064x"),
            "local_image_id": "sha256:" + format(seq + 100, "064x"),
            "image_store": "classic",
            "revision": format(seq, "040x"), "version": "0.2." + str(seq), "sequence": seq}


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
        self.fail_cleanup = False
        self.removed = []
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
            return release(70)["digest"], release(70)["config_digest"]
        self.first = False
        return self.next["digest"], self.next["config_digest"]

    def candidate(self, discovered):
        self.events.append(("pull",))
        return self.next

    def remove_retired(self, active, retired):
        assert not self.store.journal.exists()
        assert self.store.current()["current"] == active == self.running
        assert active["digest"] != retired["digest"]
        if self.fail_cleanup:
            raise RuntimeError("Test cleanup conflict")
        self.removed.append(retired["sequence"])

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

    def test_cleanup_after_commit_and_no_update(self):
        self.assertEqual(u.update(self.store, self.runtime), "UPDATED")
        self.assertEqual(self.runtime.removed, [67])
        self.assertFalse(self.store.cleanup.exists())
        self.assertEqual(u.update(self.store, self.runtime), "NO_UPDATE")
        self.assertEqual(self.runtime.removed, [67])

    def test_cleanup_after_rollback(self):
        self.runtime.fail_verify = True
        self.assertEqual(u.update(self.store, self.runtime), "ROLLED_BACK")
        self.assertEqual(self.runtime.removed, [69])
        self.assertFalse(self.store.cleanup.exists())
        self.assertEqual(u.update(self.store, self.runtime), "REJECTED_DIGEST")

    def test_cleanup_failure_retries_without_rollback(self):
        self.runtime.fail_cleanup = True
        self.assertEqual(u.update(self.store, self.runtime), "UPDATED")
        self.assertEqual(self.store.pending_cleanup(), [self.old])
        self.assertEqual(self.runtime.running, self.new)
        before = self.store.cleanup.read_bytes()
        self.assertEqual(u.update(self.store, self.runtime, True), "NO_UPDATE")
        self.assertEqual(self.store.cleanup.read_bytes(), before)
        self.runtime.fail_cleanup = False
        self.assertEqual(u.update(self.store, self.runtime), "NO_UPDATE")
        self.assertEqual(self.runtime.removed, [67])
        self.assertFalse(self.store.cleanup.exists())

    def test_cleanup_never_runs_with_failed_recovery(self):
        self.runtime.fail_after_apply = True
        with self.assertRaisesRegex(RuntimeError, "SQLite schema"):
            u.update(self.store, self.runtime)
        self.assertTrue(self.store.journal.exists())
        self.assertEqual(self.runtime.removed, [])

    def test_cleanup_queue_survives_preflight_failure(self):
        self.runtime.discovery_changes = True
        with self.assertRaisesRegex(RuntimeError, "Preview changed"):
            u.update(self.store, self.runtime)
        self.assertEqual(self.store.pending_cleanup(), [self.new])
        self.assertEqual(self.runtime.removed, [])
        self.runtime.discovery_changes = False
        self.runtime.next = self.old
        self.assertEqual(u.update(self.store, self.runtime), "NO_UPDATE")
        self.assertEqual(self.runtime.removed, [69])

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
        self.assertEqual(self.runtime.removed, [69])

    def test_committed_transaction_finishes_without_restart(self):
        u.atomic_json(self.store.journal, {"previous_state": self.state, "candidate": self.new})
        u.atomic_json(self.store.state, {"current": self.new, "previous": self.old})
        self.store.select(self.new)
        self.runtime.running = self.new
        self.assertEqual(u.update(self.store, self.runtime), "RECOVERED")
        self.assertEqual(self.runtime.events, [("verify", 69)])
        self.assertEqual(self.runtime.removed, [67])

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
                           "config": {"digest": self.new["config_digest"]},
                           "layers": [{"digest": self.new["digest"]}]}).encode()
        digest = "sha256:" + hashlib.sha256(body).hexdigest()
        headers = {"Content-Type": u.MEDIA_TYPES[0], "Docker-Content-Digest": digest}
        self.assertEqual(u.manifest(body, headers), (digest, self.new["config_digest"]))
        headers["Docker-Content-Digest"] = self.old["digest"]
        with self.assertRaisesRegex(RuntimeError, "digest mismatch"):
            u.manifest(body, headers)
        headers["Content-Type"] = "application/vnd.oci.image.index.v1+json"
        with self.assertRaisesRegex(RuntimeError, "Unsupported"):
            u.manifest(body, headers)

    def test_stable_version_replay_and_schema_boundary(self):
        self.assertEqual(u.update(self.store, self.runtime), "UPDATED")
        self.assertEqual(self.store.current()["current"], self.new)
        for candidate in (dict(release(70), version="0.2.0-preview.70"),
                          dict(release(71), version=self.new["version"])):
            self.runtime.next = candidate
            with self.assertRaisesRegex(RuntimeError, "Release schema differs|Non-increasing public version"):
                u.update(self.store, self.runtime)
            self.assertFalse(self.store.journal.exists())
            self.assertEqual(self.store.current()["current"], self.new)
        next_stable = release(72)
        self.runtime.next = next_stable
        self.assertEqual(u.update(self.store, self.runtime), "UPDATED")
        self.assertEqual(self.store.current()["current"], next_stable)
        self.runtime.next = dict(release(73), version="0.2.1")
        with self.assertRaisesRegex(RuntimeError, "Non-increasing public version"):
            u.update(self.store, self.runtime)

    def test_legacy_state_and_cross_schema_journal_require_offline_migration(self):
        legacy = dict(self.old, version="0.2.0-preview.67")
        legacy_state = {"current": legacy, "previous": None}
        u.atomic_json(self.store.state, legacy_state)
        self.store.select(legacy)
        with self.assertRaisesRegex(RuntimeError, "explicit offline migration"):
            u.update(self.store, self.runtime)
        self.assertEqual(self.runtime.events, [])
        self.assertFalse(self.store.journal.exists())
        u.atomic_json(self.store.journal, {"previous_state": legacy_state, "candidate": self.new})
        with self.assertRaisesRegex(RuntimeError, "explicit offline migration"):
            u.update(self.store, self.runtime)
        self.assertEqual(self.runtime.events, [])
        self.assertTrue(self.store.journal.exists())

    def test_old_schema_cleanup_retained(self):
        legacy = dict(release(66), version="0.2.0-preview.66")
        runtime = u.Runtime(self.store, {"compose_fingerprint": "a" * 64,
                                         "volume_mountpoint": "/unused"})
        u.atomic_json(self.store.cleanup, [legacy])
        with patch.object(runtime, "run") as run:
            u.drain_cleanup(self.store, runtime, self.old)
            run.assert_not_called()
        self.assertEqual(self.store.pending_cleanup(), [legacy])

    def test_stable_release_identity_validation(self):
        for value in ("0.2.1", "0.2.10", "0.2.18446744073709551615"):
            stable = dict(self.new, version=value)
            self.assertEqual(u.validate_release(stable), stable)
        for value in ("0.2.0", "v0.2.1", "0.2.01", "0.2.1-rc.1",
                      "0.2.18446744073709551616", "0.2.0-preview.68"):
            with self.assertRaisesRegex(RuntimeError, "Invalid version"):
                u.validate_release(dict(self.new, version=value))

    def test_invalid_release(self):
        for field, value in (("sequence", True), ("digest", "preview"), ("revision", "master"), ("version", "development")):
            with self.assertRaises(RuntimeError):
                u.validate_release(dict(self.new, **{field: value}))

    def test_image_contract(self):
        release = self.new
        obj = {"Id": release["config_digest"], "Os": "linux", "Architecture": "amd64",
               "RepoDigests": [u.ref(release)], "Config": {"User": "65532:65532", "Entrypoint": ["/allmy-remote"],
               "Labels": {"org.opencontainers.image.source": u.SOURCE,
                          "org.opencontainers.image.version": release["version"],
                          "org.opencontainers.image.revision": release["revision"],
                          "io.allmy.remote.release.sequence": str(release["sequence"]), "io.allmy.remote.schema": str(u.EXPECTED_SCHEMA)}}}
        self.assertEqual(u.image_release(obj, release["digest"], release["config_digest"], "classic"), release)
        obj["Config"]["Labels"]["io.allmy.remote.schema"] = "4"
        with self.assertRaisesRegex(RuntimeError, "schema"):
            u.image_release(obj, release["digest"], release["config_digest"], "classic")


class DockerIdentityTests(unittest.TestCase):
    """Reported real digest pairs from Codex #025; minimal modeled inspect fields.
    Full host inspect/container descriptor acceptance remains a VPS gate."""

    def fixture(self, seq, kind):
        pairs = {
            67: ("217ea60c4a9c1a4080a60ad23466d6797ea8d61413cea8002338f3a710c820cc",
                 "bd4960f02786bb1d79f71add26c76956916be9de8f9a7386899ce5203b777102",
                 "4d5fd7dd9bea1cf95a7436644d08942086a1ebbf"),
            71: ("187cb5aa2d7bd4c4969f2f6baf7abf4518ce07ee28ceabf831083dc7aba52b87",
                 "9be47b9c41f78355ef6a3ef5593c72ce9857d9b83920819950841ffada97e19e",
                 "1c504af0875ee3df6774b53f18a37b42cd502603"),
        }
        digest, config, revision = pairs[seq]
        digest, config = "sha256:" + digest, "sha256:" + config
        local = config if kind == "classic" else digest
        version = "0.2.0-preview." + str(seq)
        value = {"digest": digest, "config_digest": config, "local_image_id": local,
                 "image_store": kind, "revision": revision, "version": version, "sequence": seq}
        obj = {"Id": local, "Os": "linux", "Architecture": "amd64",
               "RepoDigests": [u.IMAGE + "@" + digest],
               "Config": {"User": "65532:65532", "Entrypoint": ["/allmy-remote"],
                          "Labels": {"org.opencontainers.image.source": u.SOURCE,
                                     "org.opencontainers.image.version": version,
                                     "org.opencontainers.image.revision": revision,
                                     "io.allmy.remote.release.sequence": str(seq),
                                     "io.allmy.remote.schema": "5"}}}
        container = {"Image": local}
        if kind == "containerd":
            obj["Descriptor"] = {"digest": digest, "mediaType": u.MEDIA_TYPES[0]}
            container["ImageManifestDescriptor"] = dict(obj["Descriptor"], platform={"os": "linux", "architecture": "amd64"})
        return value, obj, container

    def test_backend_detection(self):
        self.assertEqual(u.image_store({"Driver": "overlay2", "DriverStatus": [["Backing Filesystem", "extfs"]]}), "classic")
        self.assertEqual(u.image_store({"Driver": "overlayfs", "DriverStatus": [["driver-type", "io.containerd.snapshotter.v1"]]}), "containerd")
        for info in ({"Driver": "overlayfs", "DriverStatus": []},
                     {"Driver": "overlay2", "DriverStatus": [["driver-type", "unknown"]]},
                     {"Driver": "overlay2", "DriverStatus": None},
                     {"Driver": "overlayfs", "DriverStatus": [["driver-type", "io.containerd.snapshotter.v1"]] * 2}):
            with self.subTest(info=info), self.assertRaises(RuntimeError):
                u.image_store(info)

    def test_reported_release_pairs_in_both_stores(self):
        for seq in (67, 71):
            for kind in ("classic", "containerd"):
                with self.subTest(seq=seq, kind=kind):
                    value, obj, container = self.fixture(seq, kind)
                    self.assertEqual(u.image_release(obj, value["digest"], value["config_digest"], kind), value)
                    u.container_image(container, value)

    def test_cross_store_id_not_accepted(self):
        for kind in ("classic", "containerd"):
            value, obj, container = self.fixture(71, kind)
            wrong = value["digest"] if kind == "classic" else value["config_digest"]
            obj["Id"] = wrong
            container["Image"] = wrong
            with self.assertRaises(RuntimeError):
                u.image_release(obj, value["digest"], value["config_digest"], kind)
            with self.assertRaises(RuntimeError):
                u.container_image(container, value)
            with self.assertRaises(RuntimeError):
                u.validate_release(dict(value, local_image_id=wrong))

    def test_containerd_manifest_binding_required(self):
        value, obj, container = self.fixture(71, "containerd")
        for bad in (None, {"digest": value["config_digest"], "mediaType": u.MEDIA_TYPES[0]},
                    {"digest": value["digest"], "mediaType": "application/vnd.oci.image.index.v1+json"}):
            with self.subTest(bad=bad), self.assertRaises(RuntimeError):
                u.image_release(dict(obj, Descriptor=bad), value["digest"], value["config_digest"], "containerd")
            with self.assertRaises(RuntimeError):
                u.container_image(dict(container, ImageManifestDescriptor=bad), value)
        wrong = dict(container["ImageManifestDescriptor"], platform={"os": "linux", "architecture": "arm64"})
        with self.assertRaises(RuntimeError):
            u.container_image(dict(container, ImageManifestDescriptor=wrong), value)

    def test_repo_digest_and_platform_still_required(self):
        for kind in ("classic", "containerd"):
            value, obj, _ = self.fixture(67, kind)
            for change in ({"RepoDigests": []}, {"Architecture": "arm64"}, {"Os": "windows"}):
                with self.subTest(kind=kind, change=change), self.assertRaises(RuntimeError):
                    u.image_release(dict(obj, **change), value["digest"], value["config_digest"], kind)

    def test_containerd_update_no_update_and_rollback(self):
        for fail in (False, True):
            with self.subTest(fail=fail), tempfile.TemporaryDirectory() as tmp:
                store = u.Store(Path(tmp))
                old, _, _ = self.fixture(67, "containerd")
                new, _, _ = self.fixture(71, "containerd")
                # Synthetic stable identities use the same modeled storage backend.
                old["version"], new["version"] = "0.2.1", "0.2.2"
                state = {"current": old, "previous": None}
                u.atomic_json(store.state, state)
                store.select(old)
                runtime = FakeRuntime(store, old, new)
                runtime.fail_verify = fail
                self.assertEqual(u.update(store, runtime), "ROLLED_BACK" if fail else "UPDATED")
                self.assertEqual(store.current(), state if fail else {"current": new, "previous": old})
                self.assertEqual(u.update(store, runtime), "REJECTED_DIGEST" if fail else "NO_UPDATE")
                self.assertFalse(store.journal.exists())

    def test_store_change_and_config_drift_block_update(self):
        old, _, _ = self.fixture(67, "containerd")
        new, _, _ = self.fixture(71, "classic")
        old["version"], new["version"] = "0.2.1", "0.2.2"
        with tempfile.TemporaryDirectory() as tmp:
            store = u.Store(Path(tmp))
            u.atomic_json(store.state, {"current": old, "previous": None})
            store.select(old)
            runtime = FakeRuntime(store, old, new)
            with self.assertRaisesRegex(RuntimeError, "image store changed"):
                u.update(store, runtime)
            self.assertFalse(store.journal.exists())
            runtime.next = dict(old, config_digest=new["config_digest"])
            with self.assertRaisesRegex(RuntimeError, "manifest config mismatch"):
                u.update(store, runtime)
            self.assertFalse(store.journal.exists())

    def test_legacy_state_and_unknown_store_fail_closed(self):
        value, _, _ = self.fixture(71, "classic")
        legacy = {k: v for k, v in value.items() if k not in ("config_digest", "local_image_id", "image_store")}
        legacy["image_id"] = value["config_digest"]
        with self.assertRaises(RuntimeError):
            u.validate_release(legacy)
        with self.assertRaises(RuntimeError):
            u.validate_release(dict(value, image_store="unknown"))


class RetentionDockerTests(unittest.TestCase):
    """Historical schema-5 modeled daemon regression tests, not a runtime option."""

    def setUp(self):
        historical = patch.object(u, "EXPECTED_SCHEMA", 5)
        historical.start()
        self.addCleanup(historical.stop)

    def exercise(self, kind="classic", change=None, digest_tag=False, host_fixture=False):
        fixture = DockerIdentityTests()
        retired, obj, _ = fixture.fixture(71, kind)
        active, _, _ = fixture.fixture(67, kind)
        if host_fixture:
            # Exact reference fields reported by actual Docker 29.10.1
            # containerd inspection in Codex #027 (not a full inspect dump).
            retired = {"digest": "sha256:db392d5fd4add15835bf33b6a94e7b8b1a6570dd042733c123bc40c8f2108301",
                       "config_digest": "sha256:aa915de1e38e01eb8950a78236a4da3fa4b4f0181c0a771262966c5da8853e4f",
                       "local_image_id": "sha256:db392d5fd4add15835bf33b6a94e7b8b1a6570dd042733c123bc40c8f2108301",
                       "image_store": "containerd", "revision": "15b7aca4623c004db309b81f7a1c3a6a222a2ea8",
                       "version": "0.2.0-preview.73", "sequence": 73}
            obj["Id"] = retired["local_image_id"]
            obj["Descriptor"]["digest"] = retired["digest"]
            obj["RepoDigests"] = [u.ref(retired)]
            obj["Config"]["Labels"].update({
                "org.opencontainers.image.revision": retired["revision"],
                "org.opencontainers.image.version": retired["version"],
                "io.allmy.remote.release.sequence": "73"})
        obj["RepoTags"] = [u.ref(retired)] if digest_tag else []
        cid = "c" * 64
        container = {"Id": cid, "Image": active["local_image_id"],
                     "Config": {"Image": u.ref(active)}}
        change = change or ""
        if change == "tag":
            obj["RepoTags"].append("other:keep")
        if change == "same_repo_tag":
            obj["RepoTags"].append(u.IMAGE + ":preview")
        if change == "other_digest_tag":
            obj["RepoTags"] = ["other/repo@" + retired["digest"]]
        if change == "different_digest_tag":
            obj["RepoTags"] = [u.ref(active)]
        if change == "duplicate_digest_tag":
            obj["RepoTags"] = [u.ref(retired), u.ref(retired)]
        if change == "malformed_tags":
            obj["RepoTags"] = u.ref(retired)
        if change == "classic_digest_tag":
            obj["RepoTags"] = [u.ref(retired)]
        if change == "alias":
            obj["RepoDigests"].append("other/repo@" + retired["digest"])
        if change == "used":
            container["Image"] = retired["local_image_id"]
        if change == "reference":
            container["Config"]["Image"] = u.ref(retired)
        if change == "identity":
            obj["Config"]["Labels"]["io.allmy.remote.schema"] = "4"
        with tempfile.TemporaryDirectory() as tmp:
            store = u.Store(Path(tmp))
            u.atomic_json(store.state, {"current": active, "previous": None})
            store.select(active)
            runtime = u.Runtime(store, {"compose_fingerprint": "a" * 64,
                                        "volume_mountpoint": "/unused"})
            commands = []
            removed = False
            def run(args, timeout=60):
                nonlocal removed
                commands.append(args)
                if args == ["image", "inspect", u.ref(retired)]:
                    if change in ("absent", "inspect_error"):
                        raise RuntimeError("inspect unavailable")
                    return json.dumps([obj])
                if args == ["image", "ls", "--all", "--quiet", "--no-trunc"]:
                    return active["local_image_id"] + ("\n" + retired["local_image_id"] if not removed and change != "absent" else "")
                if args == ["ps", "--all", "--quiet", "--no-trunc"]:
                    return cid
                if args == ["container", "inspect", cid]:
                    return json.dumps([container])
                if args == ["image", "rm", "--no-prune", u.ref(retired)]:
                    removed = True
                    return ""
                raise AssertionError("Unexpected command " + repr(args))
            runtime.run = run
            runtime.store_kind = lambda: "containerd" if change == "store" else kind
            def registry_get(digest):
                if change == "registry":
                    raise RuntimeError("registry unavailable")
                return digest, retired["config_digest"]
            runtime.registry.get = registry_get
            if change == "journal":
                u.atomic_json(store.journal, {})
            if change == "active":
                retired = active
            if change and change != "absent":
                with self.assertRaises(RuntimeError):
                    runtime.remove_retired(active, retired)
                self.assertFalse(removed)
            else:
                runtime.remove_retired(active, retired)
                self.assertEqual(removed, change != "absent")
            self.assertEqual([args for args in commands if args[:2] == ["image", "rm"]],
                             [["image", "rm", "--no-prune", u.ref(retired)]] if removed else [])

    def test_targeted_classic_and_containerd_removal(self):
        for kind in ("classic", "containerd"):
            with self.subTest(kind=kind):
                self.exercise(kind)

    def test_containerd_reported_immutable_repotag(self):
        self.exercise("containerd", digest_tag=True, host_fixture=True)

    def test_containerd_digest_tag_does_not_allow_extra_references(self):
        for change in ("tag", "same_repo_tag", "other_digest_tag", "different_digest_tag",
                       "duplicate_digest_tag", "malformed_tags", "alias", "used", "reference"):
            with self.subTest(change=change):
                self.exercise("containerd", change=change, digest_tag=True, host_fixture=True)
        self.exercise("classic", change="classic_digest_tag")

    def test_cleanup_guard_rejects_unsafe_targets(self):
        for change in ("tag", "alias", "used", "reference", "identity", "store",
                       "registry", "journal", "active", "inspect_error"):
            with self.subTest(change=change):
                self.exercise(change=change)

    def test_already_absent_is_idempotent(self):
        self.exercise(change="absent")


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

    def test_media_opt_in_changes_fingerprint_and_validates_proxy(self):
        cfg = copy.deepcopy(self.cfg)
        env = cfg["services"]["server"]["environment"]
        env.update(ALLMY_MEDIA_ENABLED="true", ALLMY_TRUSTED_PROXY_IP="172.19.0.1",
                   ALLMY_ORIGIN="https://remote.example.invalid")
        enabled = self.contract(cfg)
        self.assertEqual(len(enabled), 64)
        env["ALLMY_MEDIA_ENABLED"] = "false"
        self.assertNotEqual(self.contract(cfg), enabled)
        env["ALLMY_MEDIA_ENABLED"] = "true"
        for invalid in ("", "8.8.8.8", "192.0.2.1", "172.19.0.0/16"):
            with self.subTest(proxy=invalid):
                env["ALLMY_TRUSTED_PROXY_IP"] = invalid
                with self.assertRaises(RuntimeError):
                    self.contract(cfg)
        env["ALLMY_TRUSTED_PROXY_IP"] = "172.19.0.1"
        for invalid in ("http://remote.example.invalid", "https://localhost", "https://127.0.0.1",
                        "https://remote.example.invalid/path", "https://remote.example.invalid?"):
            with self.subTest(origin=invalid):
                env["ALLMY_ORIGIN"] = invalid
                with self.assertRaises(RuntimeError):
                    self.contract(cfg)
        env["ALLMY_ORIGIN"] = "https://remote.example.invalid"
        env["ALLMY_MEDIA_ENABLED"] = "yes"
        with self.assertRaises(RuntimeError):
            self.contract(cfg)

    def test_standard_terminal_opt_in_is_pinned_and_helper_flag_forbidden(self):
        cfg = copy.deepcopy(self.cfg)
        env = cfg["services"]["server"]["environment"]
        env.update(ALLMY_TERMINAL_ENABLED="true", ALLMY_TRUSTED_PROXY_IP="172.19.0.1",
                   ALLMY_ORIGIN="https://remote.example.invalid")
        enabled = self.contract(cfg)
        env["ALLMY_TERMINAL_ENABLED"] = "false"
        self.assertNotEqual(self.contract(cfg), enabled)
        env["ALLMY_TERMINAL_ENABLED"] = "true"
        for invalid in ("", "8.8.8.8", "192.0.2.1", "172.19.0.0/16"):
            with self.subTest(proxy=invalid), self.assertRaises(RuntimeError):
                env["ALLMY_TRUSTED_PROXY_IP"] = invalid
                self.contract(cfg)
        env["ALLMY_TRUSTED_PROXY_IP"] = "172.19.0.1"
        for invalid in ("http://remote.example.invalid", "https://localhost",
                        "https://127.0.0.1", "https://remote.example.invalid/path"):
            with self.subTest(origin=invalid), self.assertRaises(RuntimeError):
                env["ALLMY_ORIGIN"] = invalid
                self.contract(cfg)
        env["ALLMY_ORIGIN"] = "https://remote.example.invalid"
        env["ALLMY_TERMINAL_ENABLED"] = "yes"
        with self.assertRaises(RuntimeError):
            self.contract(cfg)
        env["ALLMY_TERMINAL_ENABLED"] = "true"
        env["ALLMY_ELEVATED_TERMINAL_ENABLED"] = "true"
        with self.assertRaises(RuntimeError):
            self.contract(cfg)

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





class InteractiveHTTPContractTests(unittest.TestCase):
    def test_independent_media_and_standard_terminal_probe_contract(self):
        from types import SimpleNamespace
        runtime = SimpleNamespace(port=u.PORT)
        current = release(96)
        csp = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
        for media in (False, True):
            for terminal in (False, True):
                with self.subTest(media=media, terminal=terminal):
                    codes = {route: 403 if media else 404 for route in u.MEDIA}
                    codes.update({route: 403 if terminal else 404 for route in u.TERMINAL})
                    codes.update({route: 404 for route in u.HELPER_TERMINAL})
                    calls = []
                    def fake_request(url, *, method="GET"):
                        path = u.urllib.parse.urlsplit(url).path
                        route = (method, path)
                        calls.append(route)
                        if path == "/health":
                            return 200, {}, b'{"status":"ok"}'
                        if path == "/ready":
                            return 200, {}, b'{"status":"ready"}'
                        if path == "/api/v1/version":
                            return 200, {"Cache-Control": "no-store"}, json.dumps(u.identity(current)).encode()
                        if path in ("/api/v1/session", "/api/v1/devices"):
                            return 401, {}, b""
                        if route in codes:
                            return codes[route], {}, b""
                        if path == "/":
                            return 200, {"Content-Security-Policy": csp}, b""
                        raise AssertionError(path)
                    env = {"ALLMY_MEDIA_ENABLED": str(media).lower(),
                           "ALLMY_TERMINAL_ENABLED": str(terminal).lower()}
                    with patch.object(u, "request", fake_request):
                        u.Runtime.http(runtime, current, env)
                        self.assertTrue(all(route in calls for route in codes))
                        for route in (u.MEDIA[0], u.TERMINAL[0], *u.HELPER_TERMINAL):
                            original = codes[route]
                            codes[route] = 404 if original == 403 else 403
                            with self.assertRaisesRegex(RuntimeError, "HTTP contract failed"):
                                u.Runtime.http(runtime, current, env)
                            codes[route] = original


class SchemaSixDatabaseTests(unittest.TestCase):
    def test_live_schema_gate(self):
        # Simulate the fixed service ownership in an isolated SQLite fixture;
        # actual uid/gid and read-only systemd mount remain host acceptance.
        from types import SimpleNamespace
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            path = root / "core.sqlite"
            with sqlite3.connect(path) as conn:
                conn.execute("CREATE TABLE operators (id INTEGER PRIMARY KEY)")
                conn.execute("INSERT INTO operators VALUES (1)")
                conn.execute("PRAGMA user_version=5")
            os.chmod(root, 0o700)
            os.chmod(path, 0o600)
            original_lstat = Path.lstat

            def owned_lstat(target):
                st = original_lstat(target)
                return SimpleNamespace(st_uid=65532, st_gid=65532, st_mode=st.st_mode)

            with patch.object(Path, "lstat", owned_lstat):
                with self.assertRaisesRegex(RuntimeError, "Unsupported live SQLite schema"):
                    u.database(path, thorough=True, stopped=True)
            with sqlite3.connect(path) as conn:
                conn.execute("PRAGMA user_version=6")
            with patch.object(Path, "lstat", owned_lstat):
                with self.assertRaises(sqlite3.Error):
                    u.database(path, thorough=True, stopped=True)
            with sqlite3.connect(path) as conn:
                conn.execute("CREATE TABLE devices (id TEXT PRIMARY KEY)")
                conn.execute("CREATE TABLE terminal_helper_credentials (device_id TEXT PRIMARY KEY REFERENCES devices(id), credential_hash BLOB)")
            with patch.object(Path, "lstat", owned_lstat):
                u.database(path, thorough=True, stopped=True)


if __name__ == "__main__":
    unittest.main()
