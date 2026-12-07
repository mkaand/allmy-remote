"""Offline contract tests; no registry access or Docker mutations."""
import hashlib
import json
import pathlib
import sys
import unittest
from unittest.mock import patch

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parents[1] / "scripts"))
from publish_preview import MANIFEST_TYPES, manifest_identity, publish_aliases, previous_sequence, IMAGE
from verify_release import SOURCE, check_image, expected, require_classic_store

REV = "a" * 40
ID = "sha256:" + "b" * 64
IDENTITY = expected(REV, "66")
CANDIDATE = ("sha256:" + "c" * 64, ID, MANIFEST_TYPES[0], b"fixture")


class FakeRegistry:
    def __init__(self, values, events):
        self.values = values
        self.events = events

    def get(self, ref):
        return self.values.get(ref)

    def put(self, tag, candidate):
        self.events.append(tag)
        self.values[tag] = candidate


class PublicationTests(unittest.TestCase):
    def registries(self):
        values = {CANDIDATE[0]: CANDIDATE}
        events = []
        return FakeRegistry(values, events), FakeRegistry(values, events), events

    def test_identity(self):
        self.assertEqual(IDENTITY, {"version": "0.2.0-preview.66", "revision": REV,
                                    "sequence": 66, "expected_schema": 5})
        for seq in ("0", "-1", "01", "1.1", "a"):
            with self.assertRaises(RuntimeError):
                expected(REV, seq)
        with self.assertRaises(RuntimeError):
            expected("master", "66")

    def test_image_contract(self):
        obj = {"Id": ID, "Os": "linux", "Architecture": "amd64", "Config": {
            "User": "65532:65532", "Entrypoint": ["/allmy-remote"], "Labels": {
                "org.opencontainers.image.source": SOURCE,
                "org.opencontainers.image.version": IDENTITY["version"],
                "org.opencontainers.image.revision": REV,
                "io.allmy.remote.release.sequence": "66", "io.allmy.remote.schema": "5",
            }}}
        self.assertEqual(check_image(obj, IDENTITY), ID)
        obj["Config"]["Labels"]["io.allmy.remote.schema"] = "4"
        with self.assertRaises(RuntimeError):
            check_image(obj, IDENTITY)

    def test_publication_classic_store_gate(self):
        require_classic_store({"Driver": "overlay2", "DriverStatus": [["Backing Filesystem", "extfs"]]})
        for info in ({"Driver": "overlayfs", "DriverStatus": [["driver-type", "io.containerd.snapshotter.v1"]]},
                     {"Driver": "overlay2", "DriverStatus": [["driver-type", "io.containerd.snapshotter.v1"]]},
                     {"Driver": "overlayfs", "DriverStatus": []},
                     {"Driver": "overlay2", "DriverStatus": None}):
            with self.subTest(info=info), self.assertRaises(RuntimeError):
                require_classic_store(info)

    def test_manifest(self):
        body = json.dumps({"schemaVersion": 2, "mediaType": MANIFEST_TYPES[0],
                           "config": {"digest": ID}, "layers": [{"digest": ID}]}).encode()
        digest = "sha256:" + hashlib.sha256(body).hexdigest()
        headers = {"Content-Type": MANIFEST_TYPES[0], "Docker-Content-Digest": digest}
        self.assertEqual(manifest_identity(body, headers), (digest, ID, MANIFEST_TYPES[0]))
        headers["Docker-Content-Digest"] = ID
        with self.assertRaises(RuntimeError):
            manifest_identity(body, headers)
        headers["Content-Type"] = "application/vnd.oci.image.index.v1+json"
        with self.assertRaises(RuntimeError):
            manifest_identity(body, headers)

    def test_discovery_last_and_retry(self):
        registry, anon, events = self.registries()
        publish_aliases(registry, anon, CANDIDATE, IDENTITY, lambda: REV, lambda *_: None)
        self.assertEqual(events, ["sha-" + REV, "v0.2.0-preview.66", "preview"])
        publish_aliases(registry, anon, CANDIDATE, IDENTITY, lambda: REV, lambda *_: None)
        self.assertEqual(len(events), 3)

    def test_automatic_publication_rejects_previous_schema_mismatch(self):
        previous = CANDIDATE
        image = {"Id": previous[1], "Os": "linux", "Architecture": "amd64",
                 "RepoDigests": [IMAGE + "@" + previous[0]], "Config": {"Labels": {
                     "org.opencontainers.image.source": SOURCE,
                     "org.opencontainers.image.version": "0.2.0-preview.65",
                     "io.allmy.remote.release.sequence": "65",
                     "io.allmy.remote.schema": "5",
                 }}}
        with patch("publish_preview.check_ci_store"), patch("publish_preview.subprocess.run"), \
                patch("publish_preview.subprocess.check_output") as output:
            output.return_value = json.dumps([image])
            previous_sequence(previous, IDENTITY)
            image["Config"]["Labels"]["io.allmy.remote.schema"] = "4"
            output.return_value = json.dumps([image])
            with self.assertRaisesRegex(RuntimeError, "Cannot establish previous preview identity"):
                previous_sequence(previous, IDENTITY)

    def test_stage_does_not_change_discovery(self):
        registry, anon, events = self.registries()
        old = (ID, ID, MANIFEST_TYPES[0], b"previous")
        registry.values["preview"] = old
        publish_aliases(registry, anon, CANDIDATE, IDENTITY, lambda: REV,
                        lambda *_: None, promote=False)
        self.assertEqual(events, ["sha-" + REV, "v0.2.0-preview.66"])
        self.assertEqual(registry.get("preview"), old)
        publish_aliases(registry, anon, CANDIDATE, IDENTITY, lambda: REV,
                        lambda *_: None)
        self.assertEqual(events[-1], "preview")

    def test_private_or_conflicting_tags_fail_closed(self):
        registry, anon, events = self.registries()
        with self.assertRaises(RuntimeError):
            publish_aliases(registry, FakeRegistry({}, []), CANDIDATE, IDENTITY, lambda: REV, lambda *_: None)
        registry.values["v0.2.0-preview.66"] = (ID, ID, MANIFEST_TYPES[0], b"other")
        with self.assertRaises(RuntimeError):
            publish_aliases(registry, anon, CANDIDATE, IDENTITY, lambda: REV, lambda *_: None)
        self.assertEqual(events, [])

    def test_stale_master_and_previous_rejection(self):
        registry, anon, events = self.registries()
        with self.assertRaises(RuntimeError):
            publish_aliases(registry, anon, CANDIDATE, IDENTITY, lambda: "d" * 40, lambda *_: None)
        self.assertEqual(events, [])
        registry.values["preview"] = (ID, ID, MANIFEST_TYPES[0], b"previous")
        def reject(*_):
            raise RuntimeError("Non-increasing sequence")
        with self.assertRaises(RuntimeError):
            publish_aliases(registry, anon, CANDIDATE, IDENTITY, lambda: REV, reject)
        self.assertEqual(events, [])

    def test_master_changes_before_discovery(self):
        registry, anon, events = self.registries()
        revisions = iter([REV, "d" * 40])
        with self.assertRaises(RuntimeError):
            publish_aliases(registry, anon, CANDIDATE, IDENTITY, lambda: next(revisions), lambda *_: None)
        self.assertNotIn("preview", events)


if __name__ == "__main__":
    unittest.main()
