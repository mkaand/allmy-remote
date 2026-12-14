"""Validate the CI-built image identity and disabled production media contract."""
import json
import os
import re
import subprocess
import sys
import urllib.error
import urllib.request

from release_version import read_version

REPO = "mkaand/allmy-remote"
SOURCE = "https://github.com/" + REPO
DIGEST = re.compile(r"sha256:[0-9a-f]{64}")
REVISION = re.compile(r"[0-9a-f]{40}")
SEQUENCE = re.compile(r"[1-9][0-9]{0,14}")
MEDIA = (
    ("POST", "/api/v1/media/request"),
    ("POST", "/api/v1/media/status"),
    ("POST", "/api/v1/media/stop"),
    ("POST", "/api/v1/media/approve"),
    ("POST", "/api/v1/media/agent-stop"),
    ("GET", "/api/v1/media/agent"),
    ("GET", "/api/v1/media/viewer"),
)

TERMINAL = (
    ("POST", "/api/v1/terminal/request"),
    ("POST", "/api/v1/terminal/status"),
    ("POST", "/api/v1/terminal/stop"),
    ("POST", "/api/v1/terminal/approve"),
    ("POST", "/api/v1/terminal/agent-stop"),
    ("GET", "/api/v1/terminal/agent"),
    ("GET", "/api/v1/terminal/viewer"),
    ("POST", "/api/v1/terminal/helper/grant"),
    ("POST", "/api/v1/terminal/helper/enroll"),
    ("POST", "/api/v1/terminal/helper/verify"),
    ("POST", "/api/v1/terminal/helper/revoke"),
    ("GET", "/api/v1/terminal/helper/channel"),
)


def require(condition, message):
    if not condition:
        raise RuntimeError(message)


def version_order(version, sequence):
    require(isinstance(version, str) and type(sequence) is int
            and SEQUENCE.fullmatch(str(sequence)), "Invalid version or sequence")
    if version == "0.2.0-preview." + str(sequence):
        return (0, sequence)
    stable = re.fullmatch(r"0[.]2[.]([1-9][0-9]{0,19})", version)
    require(stable is not None and int(stable[1]) < 2**64, "Invalid version")
    return (1, int(stable[1]))


def expected(revision, sequence, version=None):
    require(REVISION.fullmatch(revision), "Invalid revision")
    require(SEQUENCE.fullmatch(sequence), "Invalid release sequence")
    if version is None:
        version = "0.2.0-preview." + sequence
    category, _ = version_order(version, int(sequence))
    return {"version": version, "revision": revision,
            "sequence": int(sequence), "expected_schema": 6 if category == 1 else 5}


def ci_identity():
    return expected(os.environ["GITHUB_SHA"], os.environ["GITHUB_RUN_NUMBER"], read_version())


def check_image(obj, identity):
    labels = obj["Config"]["Labels"] or {}
    require(DIGEST.fullmatch(obj["Id"]) and obj.get("Descriptor") is None, "Invalid classic image ID")
    require(obj["Os"] == "linux" and obj["Architecture"] == "amd64", "Wrong image platform")
    require(obj["Config"]["User"] == "65532:65532", "Unexpected image user")
    require(obj["Config"]["Entrypoint"] == ["/allmy-remote"], "Unexpected entrypoint")
    require(labels.get("org.opencontainers.image.source") == SOURCE, "Wrong OCI source")
    require(labels.get("org.opencontainers.image.version") == identity["version"], "Wrong OCI version")
    require(labels.get("org.opencontainers.image.revision") == identity["revision"], "Wrong OCI revision")
    require(labels.get("io.allmy.remote.release.sequence") == str(identity["sequence"]), "Wrong release sequence")
    require(labels.get("io.allmy.remote.schema") == str(identity["expected_schema"]), "Wrong schema label")
    return obj["Id"]


def require_classic_store(info):
    # The tested-image tar and registry publication contract uses config IDs.
    # Refuse a different CI backend instead of treating a manifest ID as config.
    status = info.get("DriverStatus")
    require(isinstance(status, list) and all(isinstance(row, list) and len(row) == 2
            and all(isinstance(x, str) for x in row) for row in status), "Invalid CI Docker driver status")
    require(info.get("Driver") in {"overlay2", "fuse-overlayfs", "btrfs", "zfs", "vfs"}
            and not any(row[0] == "driver-type" for row in status),
            "Publication requires a classic Docker image store; refusing incompatible CI backend")


def check_ci_store():
    require_classic_store(json.loads(subprocess.check_output(
        ["docker", "info", "--format", "{{json .}}"], text=True, timeout=30)))


def inspect_image(image, identity):
    check_ci_store()
    obj = json.loads(subprocess.check_output(["docker", "image", "inspect", image], text=True, timeout=30))[0]
    return check_image(obj, identity)


def check_runtime(origin, identity):
    def request(method, path, want):
        req = urllib.request.Request(origin + path, method=method)
        try:
            response = urllib.request.urlopen(req, timeout=5)
        except urllib.error.HTTPError as exc:
            response = exc
        with response:
            require(response.status == want, f"{method} {path}: expected {want}, got {response.status}")
            return response.read(65536), response.headers

    body, headers = request("GET", "/api/v1/version", 200)
    require(json.loads(body) == identity, "Runtime identity mismatch")
    require(headers.get("Cache-Control") == "no-store", "Runtime identity cache policy")
    request("GET", "/api/v1/session", 401)
    request("GET", "/api/v1/devices", 401)
    for method, path in MEDIA + TERMINAL:
        request(method, path, 404)
    _, headers = request("GET", "/", 200)
    csp = headers.get("Content-Security-Policy", "")
    require("img-src 'self';" in csp and "connect-src 'self';" in csp, "Unexpected media CSP")


if __name__ == "__main__":
    identity = ci_identity()
    image_id = inspect_image(sys.argv[1], identity)
    check_runtime(sys.argv[2], identity)
    if len(sys.argv) == 4:
        obj = json.loads(subprocess.check_output(
            ["docker", "container", "inspect", sys.argv[3]], text=True, timeout=30))[0]
        require(obj["Image"] == image_id and obj.get("ImageManifestDescriptor") is None,
                "CI running classic image identity mismatch")
        print("CI_CLASSIC_CONTAINER_IDENTITY PASS")
    print(f"RELEASE_CONTRACT PASS image={image_id} identity={json.dumps(identity, sort_keys=True)}")
