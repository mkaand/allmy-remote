"""Validate the CI-built image identity and disabled production media contract."""
import json
import os
import re
import subprocess
import sys
import urllib.error
import urllib.request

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


def require(condition, message):
    if not condition:
        raise RuntimeError(message)


def expected(revision, sequence):
    require(REVISION.fullmatch(revision), "Invalid revision")
    require(SEQUENCE.fullmatch(sequence), "Invalid release sequence")
    return {"version": "0.2.0-preview." + sequence, "revision": revision,
            "sequence": int(sequence), "expected_schema": 4}


def ci_identity():
    return expected(os.environ["GITHUB_SHA"], os.environ["GITHUB_RUN_NUMBER"])


def check_image(obj, identity):
    labels = obj["Config"]["Labels"] or {}
    require(DIGEST.fullmatch(obj["Id"]), "Invalid image ID")
    require(obj["Os"] == "linux" and obj["Architecture"] == "amd64", "Wrong image platform")
    require(obj["Config"]["User"] == "65532:65532", "Unexpected image user")
    require(obj["Config"]["Entrypoint"] == ["/allmy-remote"], "Unexpected entrypoint")
    require(labels.get("org.opencontainers.image.source") == SOURCE, "Wrong OCI source")
    require(labels.get("org.opencontainers.image.version") == identity["version"], "Wrong OCI version")
    require(labels.get("org.opencontainers.image.revision") == identity["revision"], "Wrong OCI revision")
    require(labels.get("io.allmy.remote.release.sequence") == str(identity["sequence"]), "Wrong release sequence")
    require(labels.get("io.allmy.remote.schema") == str(identity["expected_schema"]), "Wrong schema label")
    return obj["Id"]


def inspect_image(image, identity):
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
    for method, path in MEDIA:
        request(method, path, 404)
    _, headers = request("GET", "/", 200)
    csp = headers.get("Content-Security-Policy", "")
    require("img-src 'self';" in csp and "connect-src 'self';" in csp, "Unexpected media CSP")


if __name__ == "__main__":
    identity = ci_identity()
    image_id = inspect_image(sys.argv[1], identity)
    check_runtime(sys.argv[2], identity)
    print(f"RELEASE_CONTRACT PASS image={image_id} identity={json.dumps(identity, sort_keys=True)}")
