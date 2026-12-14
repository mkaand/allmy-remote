"""Publish the already tested linux/amd64 image; only trusted master CI calls this."""
import base64
import hashlib
import json
import os
import re
import subprocess
import tempfile
import time
import urllib.error
import urllib.parse
import urllib.request

from verify_release import (DIGEST, REPO, SOURCE, check_ci_store, ci_identity,
                            inspect_image, require, version_order)

IMAGE = "ghcr.io/" + REPO
REGISTRY = "https://ghcr.io"
MANIFEST_TYPES = (
    "application/vnd.oci.image.manifest.v1+json",
    "application/vnd.docker.distribution.manifest.v2+json",
)
MAX_MANIFEST = 1024 * 1024
PUSH_RETRY_DELAYS = (15, 45)


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


OPENER = urllib.request.build_opener(NoRedirect())


def http(method, path, headers, data=None, limit=MAX_MANIFEST):
    req = urllib.request.Request(REGISTRY + path, method=method, headers=headers, data=data)
    try:
        response = OPENER.open(req, timeout=30)
    except urllib.error.HTTPError as exc:
        response = exc
    with response:
        payload = response.read(limit + 1)
        require(len(payload) <= limit, "Oversized registry response")
        return response.status, response.headers, payload


def token(username=None, secret=None):
    scope = "repository:" + REPO + (":pull,push" if secret else ":pull")
    query = urllib.parse.urlencode({"service": "ghcr.io", "scope": scope})
    headers = {}
    if secret:
        headers["Authorization"] = "Basic " + base64.b64encode((username + ":" + secret).encode()).decode()
    status, _, body = http("GET", "/token?" + query, headers, limit=65536)
    require(status == 200, "Registry token request rejected (HTTP " + str(status) + ")")
    value = json.loads(body).get("token")
    require(isinstance(value, str) and bool(value), "Registry token missing")
    return value


def manifest_identity(body, headers):
    media_type = headers.get("Content-Type", "").split(";", 1)[0].strip()
    require(media_type in MANIFEST_TYPES, "Only single-image manifests are supported")
    value = json.loads(body)
    require(value.get("schemaVersion") == 2 and value.get("mediaType", media_type) == media_type,
            "Invalid manifest schema or media type")
    require(isinstance(value.get("config"), dict), "Missing image config")
    config = value["config"].get("digest")
    require(isinstance(config, str) and DIGEST.fullmatch(config), "Invalid config digest")
    layers = value.get("layers")
    require(isinstance(layers, list) and bool(layers), "Missing image layers")
    require(all(isinstance(layer, dict) and isinstance(layer.get("digest"), str)
                and DIGEST.fullmatch(layer["digest"]) for layer in layers), "Invalid layer digest")
    digest = "sha256:" + hashlib.sha256(body).hexdigest()
    require(headers.get("Docker-Content-Digest") == digest, "Registry manifest digest mismatch")
    return digest, config, media_type


class Registry:
    def __init__(self, bearer):
        self.headers = {"Authorization": "Bearer " + bearer, "Accept": ", ".join(MANIFEST_TYPES)}

    def get(self, ref):
        status, headers, body = http("GET", "/v2/" + REPO + "/manifests/" + ref, self.headers)
        if status == 404:
            # Only an explicit manifest-not-found is eligible for a new alias.
            errors = json.loads(body).get("errors", [])
            require(any(e.get("code") == "MANIFEST_UNKNOWN" for e in errors), "Unexpected registry 404")
            return None
        require(status == 200, "Manifest lookup rejected (HTTP " + str(status) + ")")
        digest, config, media_type = manifest_identity(body, headers)
        if DIGEST.fullmatch(ref):
            require(ref == digest, "Requested digest mismatch")
        return digest, config, media_type, body

    def check_blobs(self, candidate):
        # HEAD verifies registry availability, not a download/hash of each blob.
        # Never follow redirects with registry credentials or log response data.
        value = json.loads(candidate[3])
        digests = list(dict.fromkeys([value["config"]["digest"]] +
                                     [layer["digest"] for layer in value["layers"]]))
        for digest in digests:
            require(DIGEST.fullmatch(digest), "Invalid blob digest")
            status, headers, _ = http("HEAD", "/v2/" + REPO + "/blobs/" + digest, self.headers)
            print("GHCR_BLOB_CHECK digest=" + digest + " status=" + str(status), flush=True)
            require(status == 200, "Registry blob availability not verified (HTTP " + str(status) + ")")
            reported = headers.get("Docker-Content-Digest")
            require(reported is None or reported == digest, "Registry blob digest mismatch")

    def put(self, tag, candidate):
        digest, _, media_type, body = candidate
        status, headers, _ = http("PUT", "/v2/" + REPO + "/manifests/" + tag,
                                  {**self.headers, "Content-Type": media_type}, body)
        require(status == 201 and headers.get("Docker-Content-Digest") == digest,
                "Manifest publication did not confirm exact digest")


def current_master():
    value = subprocess.check_output(["git", "ls-remote", "origin", "refs/heads/master"], text=True, timeout=30).split()
    require(len(value) == 2 and value[1] == "refs/heads/master", "Cannot establish current master")
    return value[0]


def push_staging(staging, revision):
    # Retry only the explicit registry missing-blob failure, on the same
    # staging ref. Other failures and timeouts remain fail-closed.
    ref = IMAGE + ":" + staging
    for attempt in range(len(PUSH_RETRY_DELAYS) + 1):
        require(current_master() == revision, "Master changed; staging push stopped")
        result = subprocess.run(["docker", "push", ref], check=False, timeout=180,
                                stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
                                text=True, errors="replace")
        lines = [line.strip().lower() for line in (result.stdout or "").splitlines()]
        missing_blob = any(line in {"unknown blob", "blob unknown to registry",
                                    "error: unknown blob", "error: blob unknown to registry"}
                           for line in lines)
        pushed = sum(bool(re.fullmatch(r"[0-9a-f]+: pushed", line)) for line in lines)
        existing = sum(bool(re.fullmatch(r"[0-9a-f]+: layer already exists", line)) for line in lines)
        # Do not echo arbitrary registry/CLI output or credentials.
        print(f"GHCR_STAGE_PUSH attempt={attempt + 1} exit={result.returncode} "
              f"pushed_layers={pushed} existing_layers={existing} "
              f"unknown_blob={int(missing_blob)}", flush=True)
        if result.returncode == 0:
            return
        if not missing_blob or attempt == len(PUSH_RETRY_DELAYS):
            raise RuntimeError("Staging push failed; discovery unchanged")
        time.sleep(PUSH_RETRY_DELAYS[attempt])


def same_image(registry, ref, candidate):
    value = registry.get(ref)
    require(value is not None and value[0] == candidate[0] and value[1] == candidate[1],
            "Registry verification failed for " + ref)


def publish_aliases(registry, anonymous, candidate, identity, check_master, check_previous, *, promote=True):
    digest, config, _, _ = candidate
    # The package may start private. No discovery tag is changed until the
    # anonymously accessible manifest is verified by its immutable digest.
    same_image(anonymous, digest, candidate)
    require(check_master() == identity["revision"], "Stale master; refusing publication")
    tags = ("sha-" + identity["revision"], "v" + identity["version"])
    existing = {tag: registry.get(tag) for tag in tags}
    for tag, value in existing.items():
        require(value is None or (value[0] == digest and value[1] == config),
                "Immutable tag conflict: " + tag)
    previous = registry.get("preview")
    if previous is not None and previous[0] != digest:
        check_previous(previous, identity)
    for tag in tags:
        if existing[tag] is None:
            registry.put(tag, candidate)
        same_image(registry, tag, candidate)
        same_image(anonymous, tag, candidate)
    require(check_master() == identity["revision"], "Master changed; discovery not updated")
    if not promote:
        same_image(anonymous, digest, candidate)
        return
    # Compare the discovery snapshot again immediately before publication.
    # Only this serialized job may write preview; manual writers are unsupported.
    current = registry.get("preview")
    require((current[0] if current else None) == (previous[0] if previous else None),
            "Discovery tag changed concurrently")
    if current is None or current[0] != digest:
        registry.put("preview", candidate)
    same_image(registry, "preview", candidate)
    same_image(anonymous, "preview", candidate)


def previous_sequence(previous, identity):
    check_ci_store()
    ref = IMAGE + "@" + previous[0]
    subprocess.run(["docker", "pull", "--platform", "linux/amd64", ref], check=True, timeout=120)
    obj = json.loads(subprocess.check_output(["docker", "image", "inspect", ref], text=True, timeout=30))[0]
    labels = obj["Config"]["Labels"] or {}
    seq = labels.get("io.allmy.remote.release.sequence", "")
    require(obj["Id"] == previous[1] and obj.get("Descriptor") is None
            and obj["Os"] == "linux" and obj["Architecture"] == "amd64" and ref in obj.get("RepoDigests", [])
            and labels.get("org.opencontainers.image.source") == SOURCE
            and labels.get("io.allmy.remote.schema") == str(identity["expected_schema"])
            and re.fullmatch(r"[1-9][0-9]{0,14}", seq),
            "Cannot establish previous preview identity")
    try:
        previous_version = version_order(labels.get("org.opencontainers.image.version"), int(seq))
    except RuntimeError:
        raise RuntimeError("Cannot establish previous preview identity") from None
    require(int(seq) < identity["sequence"], "Non-increasing preview sequence")
    require(version_order(identity["version"], identity["sequence"]) > previous_version,
            "Non-increasing public version")


def main():
    require(os.environ.get("GITHUB_EVENT_NAME") == "push"
            and os.environ.get("GITHUB_REF") == "refs/heads/master"
            and os.environ.get("GITHUB_REPOSITORY") == REPO, "Not an authorized master publication")
    identity = ci_identity()
    # Routine publication is restricted to the accepted schema 5 boundary.
    # A future schema transition needs its own separately reviewed release gate.
    require(identity["expected_schema"] == 5, "Unsupported automatic publication schema")
    if current_master() != identity["revision"]:
        print("STALE_MASTER: publication skipped; discovery unchanged")
        return
    image_id = inspect_image("allmy-remote:ci", identity)
    run_id, attempt = os.environ["GITHUB_RUN_ID"], os.environ["GITHUB_RUN_ATTEMPT"]
    require(re.fullmatch(r"[1-9][0-9]{0,19}", run_id)
            and re.fullmatch(r"[1-9][0-9]{0,9}", attempt), "Invalid run identity")
    staging = "ci-" + run_id + "-" + attempt
    secret = os.environ.pop("GHCR_TOKEN")
    actor = os.environ["GITHUB_ACTOR"]
    with tempfile.TemporaryDirectory(prefix="allmy-remote-registry-") as config:
        old_config = os.environ.get("DOCKER_CONFIG")
        os.environ["DOCKER_CONFIG"] = config
        try:
            subprocess.run(["docker", "login", "ghcr.io", "-u", actor, "--password-stdin"],
                           input=secret + "\n", text=True, check=True, timeout=30)
            # A run/attempt-specific staging tag allows first-time package
            # creation without touching any immutable alias or discovery tag.
            subprocess.run(["docker", "tag", image_id, IMAGE + ":" + staging], check=True, timeout=30)
            print("GHCR_STAGE_CONFIG " + image_id, flush=True)
            push_staging(staging, identity["revision"])
            registry = Registry(token(actor, secret))
            candidate = registry.get(staging)
            require(candidate is not None and candidate[1] == image_id, "Published config differs from tested image")
            same_image(registry, candidate[0], candidate)
            registry.check_blobs(candidate)
            try:
                anonymous = Registry(token())
                same_image(anonymous, candidate[0], candidate)
            except (RuntimeError, OSError, ValueError):
                raise RuntimeError("Public package access not verified. Check GHCR visibility and rerun only the failed publication job; preview unchanged.") from None
            publish_aliases(registry, anonymous, candidate, identity, current_master, previous_sequence)
            print("GHCR_PUBLICATION PASS version=v" + identity["version"] + " revision=" + identity["revision"]
                  + " digest=" + candidate[0] + " image_id=" + image_id)
        finally:
            if old_config is None:
                os.environ.pop("DOCKER_CONFIG", None)
            else:
                os.environ["DOCKER_CONFIG"] = old_config


if __name__ == "__main__":
    main()
