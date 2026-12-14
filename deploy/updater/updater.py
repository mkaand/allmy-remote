#!/usr/bin/env python3
"""Host-only schema-6 updater. Install only after explicit offline migration and accepted bootstrap."""
import argparse
import fcntl
import hashlib
import ipaddress
import json
import os
from pathlib import Path
import re
import sqlite3
import stat
import subprocess
import tempfile
import time
import urllib.error
import urllib.parse
import urllib.request

BASE = Path("/etc/allmy-remote/updater")
IMAGE = "ghcr.io/mkaand/allmy-remote"
REPO = "mkaand/allmy-remote"
SOURCE = "https://github.com/" + REPO
PROJECT = "allmy-remote-preview"
PORT = 18081
VOLUME = PROJECT + "_preview-data"
EXPECTED_SCHEMA = 6
DIGEST = re.compile(r"sha256:[0-9a-f]{64}\Z")
REVISION = re.compile(r"[0-9a-f]{40}\Z")
SEQUENCE = re.compile(r"[1-9][0-9]{0,14}\Z")
MEDIA_TYPES = (
    "application/vnd.oci.image.manifest.v1+json",
    "application/vnd.docker.distribution.manifest.v2+json",
)
MEDIA = (
    ("POST", "/api/v1/media/request"), ("POST", "/api/v1/media/status"),
    ("POST", "/api/v1/media/stop"), ("POST", "/api/v1/media/approve"),
    ("POST", "/api/v1/media/agent-stop"), ("GET", "/api/v1/media/agent"),
    ("GET", "/api/v1/media/viewer"),
)

TERMINAL = (
    ("POST", "/api/v1/terminal/request"), ("POST", "/api/v1/terminal/status"),
    ("POST", "/api/v1/terminal/stop"), ("POST", "/api/v1/terminal/approve"),
    ("POST", "/api/v1/terminal/agent-stop"), ("GET", "/api/v1/terminal/agent"),
    ("GET", "/api/v1/terminal/viewer"),
)

HELPER_TERMINAL = (
    ("POST", "/api/v1/terminal/helper/grant"),
    ("POST", "/api/v1/terminal/helper/enroll"), ("POST", "/api/v1/terminal/helper/verify"),
    ("POST", "/api/v1/terminal/helper/revoke"), ("GET", "/api/v1/terminal/helper/channel"),
)


def require(condition, message):
    if not condition:
        raise RuntimeError(message)


def valid_digest(value):
    return isinstance(value, str) and DIGEST.fullmatch(value) is not None


def image_store(info):
    """Detect the daemon backend independently of image digest equality."""
    require(isinstance(info, dict) and isinstance(info.get("Driver"), str), "Invalid Docker storage driver")
    status = info.get("DriverStatus")
    require(isinstance(status, list) and all(isinstance(row, list) and len(row) == 2
            and all(isinstance(x, str) for x in row) for row in status), "Invalid Docker driver status")
    markers = [row[1] for row in status if row[0] == "driver-type"]
    if markers == ["io.containerd.snapshotter.v1"]:
        return "containerd"
    require(not markers and info["Driver"] in {"overlay2", "fuse-overlayfs", "btrfs", "zfs", "vfs"},
            "Unsupported or ambiguous Docker image store")
    return "classic"


def manifest_descriptor(value, digest, *, require_platform=False):
    require(isinstance(value, dict) and value.get("digest") == digest
            and value.get("mediaType") in MEDIA_TYPES, "Docker manifest descriptor mismatch")
    platform = value.get("platform")
    if platform is not None or require_platform:
        require(isinstance(platform, dict) and platform.get("os") == "linux"
                and platform.get("architecture") == "amd64", "Docker manifest platform mismatch")


def version_order(version, sequence):
    """Public version and independent monotonic build sequence."""
    require(isinstance(version, str) and type(sequence) is int
            and SEQUENCE.fullmatch(str(sequence)), "Invalid version or sequence")
    if version == "0.2.0-preview." + str(sequence):
        return (0, sequence)
    match = re.fullmatch(r"0[.]2[.]([1-9][0-9]{0,19})", version)
    require(match is not None and int(match[1]) < 2**64, "Invalid version")
    return (1, int(match[1]))


def newer_release(candidate, current):
    return (candidate["sequence"] > current["sequence"] and
            version_order(candidate["version"], candidate["sequence"]) >
            version_order(current["version"], current["sequence"]))


def validate_release(value):
    require(isinstance(value, dict), "Invalid release")
    require(set(value) == {"digest", "config_digest", "local_image_id", "image_store", "revision", "version", "sequence"}, "Unexpected release fields")
    require(all(valid_digest(value[key]) for key in ("digest", "config_digest", "local_image_id")), "Invalid image identity")
    require(value["image_store"] in ("classic", "containerd"), "Invalid image store")
    expected_id = value["config_digest"] if value["image_store"] == "classic" else value["digest"]
    require(value["local_image_id"] == expected_id, "Release image store identity mismatch")
    require(isinstance(value["revision"], str) and REVISION.fullmatch(value["revision"]), "Invalid revision")
    sequence = value["sequence"]
    require(type(sequence) is int and SEQUENCE.fullmatch(str(sequence)), "Invalid sequence")
    version_order(value["version"], sequence)
    return value


def release_schema(release):
    category, _ = version_order(release["version"], release["sequence"])
    return 6 if category == 1 else 5


def require_runtime_schema(release):
    validate_release(release)
    require(release_schema(release) == EXPECTED_SCHEMA,
            "Release schema differs; explicit offline migration and bootstrap required")


def identity(release):
    return {key: release[key] for key in ("version", "revision", "sequence")} | {"expected_schema": release_schema(release)}


def ref(release):
    return IMAGE + "@" + validate_release(release)["digest"]


def canonical(value):
    return json.dumps(value, sort_keys=True, separators=(",", ":"), ensure_ascii=True)


def fingerprint(value):
    return hashlib.sha256(canonical(value).encode()).hexdigest()


def sync_dir(directory):
    fd = os.open(directory, os.O_RDONLY | os.O_DIRECTORY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def atomic_json(path, value):
    fd, tmp = tempfile.mkstemp(dir=path.parent, prefix=".updater-")
    try:
        with os.fdopen(fd, "w") as handle:
            os.fchmod(handle.fileno(), 0o600)
            handle.write(canonical(value) + "\n")
            handle.flush()
            os.fsync(handle.fileno())
        os.replace(tmp, path)
        sync_dir(path.parent)
    finally:
        if os.path.exists(tmp):
            os.unlink(tmp)


def protected(path, directory=False):
    st = path.lstat()
    require(st.st_uid == 0 and st.st_gid == 0, "Non-root-owned updater path")
    require(stat.S_ISDIR(st.st_mode) if directory else stat.S_ISREG(st.st_mode), "Unexpected updater path type")
    require(stat.S_IMODE(st.st_mode) == (0o700 if directory else 0o600), "Unsafe updater permissions")


def present(path):
    return path.exists() or path.is_symlink()


def read_json(path):
    with path.open() as handle:
        return json.load(handle)


def remove(path):
    path.unlink(missing_ok=True)
    sync_dir(path.parent)


class Store:
    def __init__(self, base):
        self.base = base
        self.state = base / "release-state.json"
        self.journal = base / "update-journal.json"
        self.rejected = base / "rejected-releases.json"
        self.override = base / "image.json"
        self.cleanup = base / "cleanup-pending.json"

    def current(self):
        value = read_json(self.state)
        require(set(value) == {"current", "previous"}, "Invalid release state")
        require_runtime_schema(value["current"])
        if value["previous"] is not None:
            require_runtime_schema(value["previous"])
            require(newer_release(value["current"], value["previous"]), "Invalid previous release")
        return value

    def rejects(self):
        values = read_json(self.rejected) if present(self.rejected) else {}
        require(isinstance(values, dict) and len(values) <= 128, "Invalid rejected-release ledger")
        for digest, seq in values.items():
            require(valid_digest(digest) and type(seq) is int and SEQUENCE.fullmatch(str(seq)), "Invalid rejected release")
        return values

    def reject(self, candidate):
        values = self.rejects()
        require(len(values) < 128 or candidate["digest"] in values, "Rejected-release ledger full; operator review required")
        values[candidate["digest"]] = candidate["sequence"]
        atomic_json(self.rejected, values)

    def pending_cleanup(self):
        values = read_json(self.cleanup) if present(self.cleanup) else []
        require(isinstance(values, list) and len(values) <= 32, "Invalid image cleanup queue")
        for value in values:
            validate_release(value)
        require(len({value["digest"] for value in values}) == len(values), "Duplicate cleanup identity")
        return values

    def write_cleanup(self, values):
        require(len(values) <= 32, "Image cleanup queue full; operator review required")
        if values:
            atomic_json(self.cleanup, values)
        elif present(self.cleanup):
            remove(self.cleanup)

    def schedule_cleanup(self, active, retired):
        validate_release(active)
        validate_release(retired)
        require(active["digest"] != retired["digest"] and active["local_image_id"] != retired["local_image_id"],
                "Cleanup cannot target active image")
        values = self.pending_cleanup()
        next_values = [value for value in values if value["digest"] not in (active["digest"], retired["digest"])]
        next_values.append(retired)
        if next_values != values:
            self.write_cleanup(next_values)

    def image_document(self, release):
        return {"services": {"server": {"image": ref(release)}}}

    def select(self, release):
        atomic_json(self.override, self.image_document(release))

    def selected(self, release):
        require(read_json(self.override) == self.image_document(release), "Selected image differs from accepted state")


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


OPENER = urllib.request.build_opener(urllib.request.ProxyHandler({}), NoRedirect())


def request(url, *, method="GET", headers=None, limit=1048576):
    req = urllib.request.Request(url, method=method, headers=headers or {})
    try:
        response = OPENER.open(req, timeout=10)
    except urllib.error.HTTPError as exc:
        response = exc
    with response:
        body = response.read(limit + 1)
        require(len(body) <= limit, "Oversized HTTP response")
        return response.status, response.headers, body


def manifest(body, headers):
    media = headers.get("Content-Type", "").split(";", 1)[0].strip()
    require(media in MEDIA_TYPES, "Unsupported registry manifest type")
    value = json.loads(body)
    require(value.get("schemaVersion") == 2 and value.get("mediaType", media) == media, "Invalid manifest")
    config = value["config"]["digest"]
    require(valid_digest(config), "Invalid config digest")
    layers = value.get("layers")
    require(isinstance(layers, list) and bool(layers) and all(isinstance(x, dict) and valid_digest(x.get("digest")) for x in layers), "Invalid layer descriptors")
    digest = "sha256:" + hashlib.sha256(body).hexdigest()
    require(headers.get("Docker-Content-Digest") == digest, "Manifest digest mismatch")
    return digest, config


class Registry:
    def __init__(self):
        self.bearer = None

    def get(self, tag):
        require(tag == "preview" or valid_digest(tag) or re.fullmatch(r"sha-[0-9a-f]{40}|v0\.2\.0-preview\.[1-9][0-9]{0,14}|v0\.2\.[1-9][0-9]{0,19}", tag), "Invalid registry reference")
        if self.bearer is None:
            query = urllib.parse.urlencode({"service": "ghcr.io", "scope": "repository:" + REPO + ":pull"})
            status, _, body = request("https://ghcr.io/token?" + query, limit=65536)
            require(status == 200, "Anonymous registry token rejected")
            self.bearer = json.loads(body)["token"]
            require(isinstance(self.bearer, str) and bool(self.bearer), "Invalid registry token")
        status, headers, body = request("https://ghcr.io/v2/" + REPO + "/manifests/" + tag,
                                        headers={"Authorization": "Bearer " + self.bearer, "Accept": ", ".join(MEDIA_TYPES)})
        require(status == 200, "Registry manifest lookup failed")
        result = manifest(body, headers)
        if valid_digest(tag):
            require(result[0] == tag, "Immutable manifest mismatch")
        return result


def image_release(obj, digest, config_digest, store_kind):
    require(valid_digest(digest) and valid_digest(config_digest), "Invalid registry identity")
    require(store_kind in ("classic", "containerd"), "Unknown Docker image store")
    labels = obj["Config"].get("Labels") or {}
    require(IMAGE + "@" + digest in (obj.get("RepoDigests") or []), "Local immutable reference mismatch")
    expected_id = config_digest if store_kind == "classic" else digest
    require(obj["Id"] == expected_id, "Local immutable image mismatch")
    if store_kind == "containerd":
        # The daemon's content-addressed manifest target binds the verified
        # registry manifest (and its config descriptor) to this local image.
        manifest_descriptor(obj.get("Descriptor"), digest)
    else:
        require(obj.get("Descriptor") is None, "Unexpected classic image descriptor")
    require(obj["Os"] == "linux" and obj["Architecture"] == "amd64", "Wrong image platform")
    require(obj["Config"]["User"] == "65532:65532" and obj["Config"]["Entrypoint"] == ["/allmy-remote"]
            and not obj["Config"].get("Cmd") and not obj["Config"].get("Volumes"), "Wrong image runtime identity")
    require(labels.get("org.opencontainers.image.source") == SOURCE, "Wrong source or schema")
    seq = labels.get("io.allmy.remote.release.sequence", "")
    require(isinstance(seq, str) and SEQUENCE.fullmatch(seq), "Invalid image sequence")
    release = validate_release({"digest": digest, "config_digest": config_digest,
                                "local_image_id": obj["Id"], "image_store": store_kind,
                                "version": labels.get("org.opencontainers.image.version"),
                                "revision": labels.get("org.opencontainers.image.revision"), "sequence": int(seq)})
    require(labels.get("io.allmy.remote.schema") == str(release_schema(release)), "Wrong source or schema")
    return release


def privilege(options):
    return {str(x).replace("=", ":") for x in options or []} == {"no-new-privileges:true"}


def compose_contract(cfg, project, port, volume, selected):
    require(set(cfg) <= {"name", "services", "networks", "volumes"} and cfg.get("name") == project, "Unexpected Compose top-level contract")
    require(set(cfg["services"]) == {"server"}, "Unexpected Compose services")
    s = cfg["services"]["server"]
    allowed = {"image", "user", "read_only", "cap_drop", "security_opt", "pids_limit", "mem_limit", "stop_grace_period",
               "restart", "logging", "environment", "ports", "volumes", "networks", "pull_policy",
               "command", "entrypoint"}
    require(set(s) <= allowed, "Unexpected Compose service options")
    # Compose-go serializes inherited command/entrypoint as JSON null even
    # when absent from YAML. [] is an explicit override, NOT inheritance.
    require(s.get("command") is None and s.get("entrypoint") is None,
            "Compose command or entrypoint override forbidden")
    require(s.get("image") == selected and s.get("user") == "65532:65532", "Compose image or user mismatch")
    require(s.get("read_only") is True and s.get("cap_drop") == ["ALL"] and privilege(s.get("security_opt")), "Unsafe Compose hardening")
    require(int(s.get("mem_limit", 0)) == 268435456 and int(s.get("pids_limit", 0)) == 64, "Compose limits mismatch")
    require(s.get("restart") == "unless-stopped" and s.get("stop_grace_period") in ("15s", "15s0ms") and s.get("pull_policy") == "never", "Compose lifecycle mismatch")
    require(s.get("logging") == {"driver": "json-file", "options": {"max-file": "2", "max-size": "5m"}}, "Compose logging mismatch")
    ports = s.get("ports", [])
    require(len(ports) == 1 and ports[0].get("host_ip") == "127.0.0.1" and str(ports[0].get("published")) == str(port)
            and ports[0].get("target") == 8080 and ports[0].get("protocol", "tcp") == "tcp", "Unsafe Compose port")
    mounts = s.get("volumes", [])
    require(len(mounts) == 1 and mounts[0].get("type") == "volume" and mounts[0].get("source") == "preview-data"
            and mounts[0].get("target") == "/data" and not mounts[0].get("read_only")
            and not mounts[0].get("volume", {}).get("subpath"), "Unsafe Compose storage")
    volumes = cfg.get("volumes", {})
    require(set(volumes) == {"preview-data"} and volumes["preview-data"] == {"name": volume, "external": True}, "Existing external volume required")
    networks = cfg.get("networks", {})
    require(set(networks) == {"default"}, "Existing external network required")
    network = networks["default"]
    # Compose 2.38.2 serializes an external network with an empty IPAM
    # mapping. Only that no-op representation (or omission) is equivalent.
    require(isinstance(network, dict)
            and set(network) <= {"name", "external", "ipam"}
            and network.get("name") == project + "_default"
            and network.get("external") is True
            and network.get("ipam", {}) == {}, "Existing external network required")
    require(set(s.get("networks", {})) == {"default"}, "Unexpected service network")
    require(s["networks"]["default"] in ({}, None), "Unexpected service network options")
    env = s.get("environment", {})
    require(isinstance(env, dict) and set(env) <= {"ALLMY_DATA_DIR", "ALLMY_ORIGIN", "ALLMY_TRUSTED_PROXY_IP", "ALLMY_LISTEN", "ALLMY_ALLOW_NON_LOOPBACK", "ALLMY_MEDIA_ENABLED", "ALLMY_TERMINAL_ENABLED"}, "Unexpected Compose environment")
    require(env.get("ALLMY_DATA_DIR") == "/data/state" and isinstance(env.get("ALLMY_ORIGIN"), str), "Invalid Compose environment")
    require(all(isinstance(x, str) for x in env.values()), "Invalid environment value")
    require(env.get("ALLMY_LISTEN", "0.0.0.0:8080") == "0.0.0.0:8080" and env.get("ALLMY_ALLOW_NON_LOOPBACK", "true") == "true", "Listener drift")
    media = env.get("ALLMY_MEDIA_ENABLED", "false")
    require(media in ("true", "false"), "Invalid media setting")
    terminal = env.get("ALLMY_TERMINAL_ENABLED", "false")
    require(terminal in ("true", "false"), "Invalid terminal setting")
    if media == "true" or terminal == "true":
        try:
            proxy = ipaddress.ip_address(env.get("ALLMY_TRUSTED_PROXY_IP", ""))
            if isinstance(proxy, ipaddress.IPv6Address) and proxy.ipv4_mapped:
                proxy = proxy.ipv4_mapped
            origin = urllib.parse.urlsplit(env["ALLMY_ORIGIN"])
            origin_host = origin.hostname
            try:
                origin_ip = ipaddress.ip_address(origin_host)
                if isinstance(origin_ip, ipaddress.IPv6Address) and origin_ip.ipv4_mapped:
                    origin_ip = origin_ip.ipv4_mapped
                loopback_origin = origin_ip.is_loopback
            except ValueError:
                loopback_origin = origin_host == "localhost"
            private = any(proxy in ipaddress.ip_network(cidr) for cidr in
                          ("10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "fc00::/7"))
            require("%" not in env["ALLMY_TRUSTED_PROXY_IP"] and (proxy.is_loopback or private),
                    "Media or standard terminal requires a trusted private or loopback proxy")
            require(origin.scheme == "https" and bool(origin_host) and not loopback_origin
                    and origin.username is None and origin.password is None
                    and not origin.path and "?" not in env["ALLMY_ORIGIN"] and "#" not in env["ALLMY_ORIGIN"]
                    and (origin.port is None or 1 <= origin.port <= 65535), "Media or standard terminal requires a non-loopback HTTPS origin")
        except (ValueError, TypeError, KeyError) as exc:
            raise RuntimeError("Invalid media or terminal proxy or origin") from exc
    normalized = json.loads(canonical(cfg))
    normalized["services"]["server"]["image"] = "<accepted-image>"
    # Treat absent and explicitly inherited null fields identically across CLI
    # versions, only after rejecting every non-null override above.
    for key in ("command", "entrypoint"):
        normalized["services"]["server"].pop(key, None)
    normalized["networks"]["default"].pop("ipam", None)
    return fingerprint(normalized)


def container_image(container, release):
    validate_release(release)
    require(container["Image"] == release["local_image_id"], "Running image mismatch")
    if release["image_store"] == "containerd":
        manifest_descriptor(container.get("ImageManifestDescriptor"), release["digest"], require_platform=True)
    else:
        require(container.get("ImageManifestDescriptor") is None, "Unexpected classic container descriptor")


def container_contract(container, project, port, volume, release, env):
    cfg, host = container["Config"], container["HostConfig"]
    labels = cfg.get("Labels") or {}
    container_image(container, release)
    require(cfg["User"] == "65532:65532", "Running user mismatch")
    require(labels.get("com.docker.compose.project") == project and labels.get("com.docker.compose.service") == "server", "Running Compose identity mismatch")
    require(cfg.get("Entrypoint") == ["/allmy-remote"] and not cfg.get("Cmd"), "Running command drift")
    require(host["ReadonlyRootfs"] is True and host.get("CapDrop") == ["ALL"] and not host.get("CapAdd")
            and privilege(host.get("SecurityOpt")) and not host.get("Privileged"), "Running hardening drift")
    require(not host.get("Devices") and not host.get("DeviceRequests") and host.get("PidMode") in ("", None)
            and host.get("IpcMode") in ("", "private", None), "Unexpected running privileges")
    require(host.get("Memory") == 268435456 and host.get("PidsLimit") == 64, "Running limits drift")
    require(cfg.get("StopTimeout") in (15, None) and not host.get("Tmpfs"), "Unexpected running mounts or shutdown settings")
    require(host.get("RestartPolicy", {}).get("Name") == "unless-stopped", "Running restart drift")
    require(host.get("LogConfig") == {"Type": "json-file", "Config": {"max-file": "2", "max-size": "5m"}}, "Running logging drift")
    require(host.get("PortBindings") == {"8080/tcp": [{"HostIp": "127.0.0.1", "HostPort": str(port)}]}, "Running port drift")
    mounts = container.get("Mounts") or []
    require(len(mounts) == 1 and mounts[0].get("Type") == "volume" and mounts[0].get("Name") == volume
            and mounts[0].get("Destination") == "/data" and mounts[0].get("RW") is True, "Running volume drift")
    require(set(container["NetworkSettings"]["Networks"]) == {project + "_default"}, "Running network drift")
    entries = [x.split("=", 1) for x in cfg.get("Env", [])]
    actual = dict(entries)
    require(len(entries) == len(actual), "Duplicate runtime environment")
    expected = {"ALLMY_LISTEN": "0.0.0.0:8080", "ALLMY_ALLOW_NON_LOOPBACK": "true", "ALLMY_DATA_DIR": "/data/state"} | env
    # Docker injects PATH on some daemon versions; do not allow extra application environment.
    actual.pop("PATH", None)
    require(actual == expected, "Running environment drift")


def database(path, thorough=False, stopped=False):
    for p, directory, mode in ((path.parent, True, 0o700), (path, False, 0o600)):
        st = p.lstat()
        require(st.st_uid == 65532 and st.st_gid == 65532 and stat.S_IMODE(st.st_mode) == mode
                and (stat.S_ISDIR(st.st_mode) if directory else stat.S_ISREG(st.st_mode)), "Unsafe SQLite ownership or permissions")
    sidecars = [Path(str(path) + suffix) for suffix in ("-wal", "-shm")]
    for sidecar in sidecars:
        if present(sidecar):
            st = sidecar.lstat()
            require(stat.S_ISREG(st.st_mode) and st.st_uid == 65532 and st.st_gid == 65532 and not st.st_mode & 0o077,
                    "Unsafe SQLite sidecar")
    # Immutable is safe only for a stopped, cleanly checkpointed database
    # without either sidecar. The runtime checks all running volume users.
    # Live WAL reads always use mode=ro on a read-only host mount.
    clean_stopped = stopped and not any(present(p) for p in sidecars)
    uri = path.as_uri() + "?mode=ro" + ("&immutable=1" if clean_stopped else "")
    conn = sqlite3.connect(uri, uri=True, timeout=3)
    try:
        conn.execute("PRAGMA query_only=ON")
        conn.execute("BEGIN")
        require(conn.execute("PRAGMA user_version").fetchone() == (EXPECTED_SCHEMA,), "Unsupported live SQLite schema")
        if not clean_stopped:
            require(conn.execute("PRAGMA journal_mode").fetchone() == ("wal",), "SQLite WAL expected")
        require(conn.execute("SELECT count(*) FROM operators WHERE id=1").fetchone() == (1,), "Administrator missing")
        conn.execute("SELECT device_id,credential_hash FROM terminal_helper_credentials LIMIT 0")
        if thorough:
            require(conn.execute("PRAGMA quick_check").fetchall() == [("ok",)], "SQLite quick check failed")
            require(not conn.execute("PRAGMA foreign_key_check").fetchone(), "SQLite foreign key check failed")
        conn.rollback()
    finally:
        conn.close()


class Runtime:
    def __init__(self, store, config):
        self.store = store
        require(set(config) == {"compose_fingerprint", "volume_mountpoint"}, "Invalid updater configuration")
        require(isinstance(config["compose_fingerprint"], str) and re.fullmatch(r"[0-9a-f]{64}", config["compose_fingerprint"]), "Invalid Compose fingerprint")
        self.config = config
        self.registry = Registry()
        self.env = {"PATH": "/usr/sbin:/usr/bin:/sbin:/bin", "HOME": str(store.base), "LANG": "C.UTF-8", "DOCKER_HOST": "unix:///var/run/docker.sock"}
        self.docker = ["/usr/bin/docker", "--config", str(store.base / "docker")]
        self.project, self.port, self.volume = PROJECT, PORT, VOLUME

    def run(self, args, timeout=60):
        try:
            return subprocess.run(self.docker + args, cwd=self.store.base, env=self.env, check=True,
                                  capture_output=True, text=True, timeout=timeout).stdout
        except (OSError, subprocess.SubprocessError):
            raise RuntimeError("Docker operation failed: " + args[0]) from None

    def compose(self, args):
        return self.run(["compose", "--project-name", self.project, "--project-directory", str(self.store.base),
                         "--env-file", str(self.store.base / "empty.env"), "-f", str(self.store.base / "compose.yml"),
                         "-f", str(self.store.override)] + args, timeout=180)

    def configuration(self, release):
        self.store.selected(release)
        cfg = json.loads(self.compose(["config", "--format", "json"]))
        digest = compose_contract(cfg, self.project, self.port, self.volume, ref(release))
        require(digest == self.config["compose_fingerprint"], "Compose configuration changed")
        return cfg["services"]["server"]["environment"]

    def store_kind(self):
        return image_store(json.loads(self.run(["info", "--format", "{{json .}}"])))

    def local(self, release):
        require_runtime_schema(release)
        kind = self.store_kind()
        require(kind == release["image_store"], "Docker image store changed; bootstrap review required")
        obj = json.loads(self.run(["image", "inspect", ref(release)]))[0]
        require(image_release(obj, release["digest"], release["config_digest"], kind) == release,
                "Local release identity drift")

    def discover(self):
        return self.registry.get("preview")

    def candidate(self, discovered):
        digest, config_digest = discovered
        require(self.registry.get(digest) == discovered, "Discovery digest mismatch")
        kind = self.store_kind()
        self.run(["pull", "--platform", "linux/amd64", IMAGE + "@" + digest], timeout=180)
        require(self.store_kind() == kind, "Docker image store changed during pull")
        obj = json.loads(self.run(["image", "inspect", IMAGE + "@" + digest]))[0]
        candidate = image_release(obj, digest, config_digest, kind)
        require_runtime_schema(candidate)
        for tag in ("sha-" + candidate["revision"], "v" + candidate["version"], "preview"):
            require(self.registry.get(tag) == discovered, "Release alias changed")
        return candidate

    def image_ids(self):
        ids = self.run(["image", "ls", "--all", "--quiet", "--no-trunc"]).split()
        require(all(valid_digest(value) for value in ids), "Invalid Docker image inventory")
        return set(ids)

    def remove_retired(self, active, retired):
        # Only recorded, verified release identities may reach this method.
        # No global pruning, force, tag deletion or container removal.
        require_runtime_schema(active)
        require_runtime_schema(retired)
        require(not present(self.store.journal), "Cleanup forbidden during transaction")
        require(self.store.current()["current"] == active, "Cleanup active release changed")
        self.store.selected(active)
        require(active["digest"] != retired["digest"] and active["local_image_id"] != retired["local_image_id"],
                "Cleanup cannot target active image")
        require(self.store_kind() == active["image_store"] == retired["image_store"], "Cleanup image store changed")
        target = ref(retired)
        try:
            inspected = json.loads(self.run(["image", "inspect", target]))
        except RuntimeError:
            # Inspect errors are not proof of absence. Confirm the local ID
            # is absent using an independently successful daemon inventory.
            require(retired["local_image_id"] not in self.image_ids(), "Cleanup image identity uncertain")
            return
        require(isinstance(inspected, list) and len(inspected) == 1, "Unexpected cleanup image count")
        obj = inspected[0]
        require(image_release(obj, retired["digest"], retired["config_digest"], retired["image_store"]) == retired,
                "Cleanup release identity drift")
        # Docker 29 containerd may expose the sole immutable reference in
        # both RepoTags and RepoDigests. This is not an additional tag.
        tags = obj.get("RepoTags")
        require((tags in (None, []) or
                 (retired["image_store"] == "containerd" and tags == [target]))
                and obj.get("RepoDigests") == [target],
                "Cleanup image has additional references")
        ids = self.run(["ps", "--all", "--quiet", "--no-trunc"]).split()
        require(len(set(ids)) == len(ids) and all(re.fullmatch(r"[0-9a-f]{64}", value) for value in ids),
                "Invalid Docker container inventory")
        for offset in range(0, len(ids), 50):
            batch = ids[offset:offset + 50]
            containers = json.loads(self.run(["container", "inspect", *batch]))
            require(isinstance(containers, list) and len(containers) == len(batch)
                    and {item["Id"] for item in containers} == set(batch), "Cleanup container inventory changed")
            for item in containers:
                require(valid_digest(item["Image"]) and item["Image"] != retired["local_image_id"]
                        and isinstance(item["Config"].get("Image"), str)
                        and item["Config"]["Image"] != target, "Cleanup image used by a container")
        # Preserve a registry rollback source. No deletion if immutable
        # registry identity cannot be re-established.
        require(self.registry.get(retired["digest"]) == (retired["digest"], retired["config_digest"]),
                "Cleanup registry identity unavailable")
        require(self.run(["ps", "--all", "--quiet", "--no-trunc"]).split() == ids,
                "Cleanup container inventory changed")
        self.run(["image", "rm", "--no-prune", target])
        require(retired["local_image_id"] not in self.image_ids(), "Cleanup image remains locally present")

    def db(self, thorough=False):
        obj = json.loads(self.run(["volume", "inspect", self.volume]))[0]
        require(obj["Name"] == self.volume and obj["Driver"] == "local" and not obj.get("Options"), "Unexpected volume driver")
        path = Path(obj["Mountpoint"])
        require(path.is_absolute() and str(path) == self.config["volume_mountpoint"] and path.resolve() == path, "Volume mountpoint changed")
        require(not (path / "state").is_symlink(), "Unexpected state symlink")
        # A root SQLite reader must not create or own WAL/SHM files.
        # Refuse unsandboxed runs, including manual --check, on a writable mount.
        require(os.statvfs(path).f_flag & os.ST_RDONLY, "SQLite volume must be read-only to updater")
        users = self.run(["ps", "-q", "--filter", "volume=" + self.volume]).split()
        require(len(users) <= 1, "Unexpected running volume users")
        if users:
            obj = json.loads(self.run(["inspect", users[0]]))[0]
            labels = obj["Config"].get("Labels") or {}
            require(labels.get("com.docker.compose.project") == self.project
                    and labels.get("com.docker.compose.service") == "server", "Unexpected running volume owner")
        database(path / "state" / "core.sqlite", thorough, stopped=not users)
        require(self.run(["ps", "-q", "--filter", "volume=" + self.volume]).split() == users,
                "Volume users changed during SQLite check")

    def container(self, release, env):
        ids = self.compose(["ps", "-a", "-q", "server"]).split()
        require(len(ids) == 1 and re.fullmatch(r"[0-9a-f]{12,64}", ids[0]), "Unexpected server container count")
        obj = json.loads(self.run(["inspect", ids[0]]))[0]
        container_contract(obj, self.project, self.port, self.volume, release, env)
        require(obj["State"]["Running"] is True and not obj["State"].get("Restarting"), "Server not running")
        return obj["Id"]

    def apply(self, release):
        self.local(release)
        self.configuration(release)
        self.db(thorough=True)
        # Check identity of any existing project container even during
        # crash recovery. Never recreate an unrelated service or volume.
        ids = self.compose(["ps", "-a", "-q", "server"]).split()
        require(len(ids) <= 1, "Unexpected existing server count")
        if ids:
            obj = json.loads(self.run(["inspect", ids[0]]))[0]
            labels = obj["Config"].get("Labels") or {}
            mounts = obj.get("Mounts") or []
            journal = read_json(self.store.journal)
            allowed = [validate_release(journal["previous_state"]["current"]),
                       validate_release(journal["candidate"])]
            matches = [value for value in allowed if value["local_image_id"] == obj["Image"]]
            require(len(matches) == 1 and matches[0]["image_store"] == release["image_store"],
                    "Unexpected existing server image")
            self.local(matches[0])
            container_image(obj, matches[0])
            require(labels.get("com.docker.compose.project") == self.project
                    and labels.get("com.docker.compose.service") == "server"
                    and len(mounts) == 1 and mounts[0].get("Name") == self.volume
                    and mounts[0].get("Destination") == "/data", "Unexpected existing server identity")
        self.compose(["up", "-d", "--no-deps", "--no-build", "--pull", "never", "server"])

    def http(self, release, env):
        origin = "http://127.0.0.1:" + str(self.port)
        def check(method, path, want):
            status, headers, body = request(origin + path, method=method)
            require(status == want, "HTTP contract failed: " + path)
            return headers, body
        for path, expected in (("/health", "ok"), ("/ready", "ready")):
            _, body = check("GET", path, 200)
            require(json.loads(body) == {"status": expected}, "Health/readiness body mismatch")
        headers, body = check("GET", "/api/v1/version", 200)
        require(headers.get("Cache-Control") == "no-store" and json.loads(body) == identity(release), "Running version mismatch")
        for path in ("/api/v1/session", "/api/v1/devices"):
            check("GET", path, 401)
        # Host-loopback probes intentionally omit the public Host, HTTPS
        # forwarding header, Origin and credentials. Enabled media must
        # reject them at its transport boundary; disabled media has no routes.
        media_status = 403 if env.get("ALLMY_MEDIA_ENABLED") == "true" else 404
        for method, path in MEDIA:
            check(method, path, media_status)
        # The standard terminal flag is pinned by the Compose fingerprint.
        # The direct unauthenticated host probe must never enter its routes.
        terminal_status = 403 if env.get("ALLMY_TERMINAL_ENABLED") == "true" else 404
        for method, path in TERMINAL:
            check(method, path, terminal_status)
        # Elevated helper routes must remain absent in every public profile.
        for method, path in HELPER_TERMINAL:
            check(method, path, 404)
        headers, _ = check("GET", "/", 200)
        require(headers.get("Content-Security-Policy") == "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'", "Unexpected CSP")

    def verify(self, release, attempts=10, thorough=False):
        self.local(release)
        env = self.configuration(release)
        for attempt in range(attempts):
            try:
                cid = self.container(release, env)
                self.db(thorough)
                self.http(release, env)
                require(self.container(release, env) == cid, "Container changed during verification")
                return
            except (RuntimeError, OSError, ValueError, KeyError, TypeError, sqlite3.Error):
                if attempt + 1 < attempts:
                    time.sleep(2)
        raise RuntimeError("Running release verification failed")


def drain_cleanup(store, runtime, active):
    # Best effort only after accepted runtime verification, under the updater
    # lock. A failed cleanup must never roll back a healthy committed release.
    if not present(store.cleanup):
        return
    try:
        require(not present(store.journal), "Cleanup forbidden during transaction")
        values = store.pending_cleanup()
        remaining = []
        for retired in values:
            if retired["digest"] == active["digest"]:
                # A candidate may become current during a transaction.
                require(retired == active, "Cleanup active identity mismatch")
                continue
            try:
                runtime.remove_retired(active, retired)
                print("CLEANUP_COMPLETE sequence=" + str(retired["sequence"]), flush=True)
            except (RuntimeError, OSError, ValueError, KeyError, TypeError, AttributeError):
                remaining.append(retired)
                print("CLEANUP_DEFERRED sequence=" + str(retired["sequence"]), flush=True)
        if remaining != values:
            store.write_cleanup(remaining)
    except (RuntimeError, OSError, ValueError, KeyError, TypeError, AttributeError):
        print("CLEANUP_DEFERRED queue requires review", flush=True)


def finish_transaction(store, runtime, active, retired):
    # Persist the cleanup obligation BEFORE dropping the recovery journal.
    # A crash here retains both images and permits normal recovery.
    # Queue failures leave the journal intact, outside the rollback try block.
    require(store.current()["current"] == active, "Cleanup committed state mismatch")
    store.schedule_cleanup(active, retired)
    remove(store.journal)
    drain_cleanup(store, runtime, active)


def recover(store, runtime):
    journal = read_json(store.journal)
    require(set(journal) == {"previous_state", "candidate"}, "Invalid transaction journal")
    previous = journal["previous_state"]
    require(set(previous) == {"current", "previous"}, "Invalid journal state")
    old = validate_release(previous["current"])
    if previous["previous"] is not None:
        older = validate_release(previous["previous"])
        require(newer_release(old, older), "Invalid journal previous release")
    candidate = validate_release(journal["candidate"])
    require_runtime_schema(old)
    require_runtime_schema(candidate)
    if previous["previous"] is not None:
        require_runtime_schema(previous["previous"])
    require(candidate["image_store"] == old["image_store"], "Journal image store mismatch")
    require(newer_release(candidate, old), "Invalid transaction order")
    committed = {"current": candidate, "previous": old}
    current = store.current()
    require(current in (previous, committed), "Journal/state disagreement")
    if current == committed:
        try:
            runtime.verify(candidate, attempts=3, thorough=True)
        except RuntimeError:
            pass
        else:
            finish_transaction(store, runtime, candidate, old)
            return
    # Never start an old image against uncertain or changed live schema.
    # Preserve the journal and require intervention if recovery cannot be verified.
    runtime.db(thorough=True)
    runtime.local(old)
    store.select(old)
    runtime.apply(old)
    runtime.verify(old, thorough=True)
    atomic_json(store.state, previous)
    store.reject(candidate)
    finish_transaction(store, runtime, old, candidate)


def update(store, runtime, check_only=False):
    if present(store.journal):
        require(not check_only, "Pending transaction requires recovery")
        recover(store, runtime)
        return "RECOVERED"
    state = store.current()
    current = state["current"]
    runtime.verify(current, attempts=3)
    if not check_only:
        drain_cleanup(store, runtime, current)
    discovered = runtime.discover()
    digest, config_digest = discovered
    if digest == current["digest"]:
        require(config_digest == current["config_digest"], "Current manifest config mismatch")
        return "NO_UPDATE"
    rejected = store.rejects()
    if digest in rejected:
        return "REJECTED_DIGEST"
    if check_only:
        return "UPDATE_AVAILABLE"
    require(len(rejected) < 128, "Rejected-release ledger full")
    require(len(store.pending_cleanup()) < 32, "Image cleanup queue full; operator review required")
    candidate = validate_release(runtime.candidate(discovered))
    require_runtime_schema(candidate)
    require(candidate["image_store"] == current["image_store"], "Docker image store changed; bootstrap review required")
    require(candidate["sequence"] > max([current["sequence"], *rejected.values()]), "Non-increasing release sequence")
    require(newer_release(candidate, current), "Non-increasing public version")
    require(candidate["revision"] != current["revision"], "Revision already accepted")
    # Track eligible verified pulls before later preflight checks. Never
    # delete an unverified or replayed image, or one sharing the active ID.
    store.schedule_cleanup(current, candidate)
    runtime.verify(current, attempts=3, thorough=True)
    require(runtime.discover() == discovered, "Preview changed before transaction")
    atomic_json(store.journal, {"previous_state": state, "candidate": candidate})
    try:
        store.select(candidate)
        runtime.apply(candidate)
        runtime.verify(candidate, thorough=True)
        atomic_json(store.state, {"current": candidate, "previous": current})
    except Exception:
        recover(store, runtime)
        return "ROLLED_BACK"
    finish_transaction(store, runtime, candidate, current)
    return "UPDATED"


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--check", action="store_true", help="Verify accepted runtime and discover; no pull or recreation")
    args = parser.parse_args()
    require(os.geteuid() == 0, "Root required")
    os.umask(0o077)
    protected(BASE, directory=True)
    protected(BASE / "docker", directory=True)
    for name in ("updater.py", "compose.yml", "empty.env", "config.json", "release-state.json", "image.json", "docker/config.json"):
        protected(BASE / name)
    require((BASE / "empty.env").read_bytes() == b"", "Unexpected interpolation environment")
    require(read_json(BASE / "docker/config.json") == {}, "Anonymous Docker configuration required")
    lock_fd = os.open(BASE / "updater.lock", os.O_CREAT | os.O_RDWR | os.O_NOFOLLOW, 0o600)
    with os.fdopen(lock_fd, "a") as lock:
        protected(BASE / "updater.lock")
        try:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            print("LOCKED")
            return
        require(not present(BASE / "install-journal.json"), "Bootstrap recovery required")
        for name in ("update-journal.json", "rejected-releases.json", "cleanup-pending.json"):
            if present(BASE / name):
                protected(BASE / name)
        store = Store(BASE)
        result = update(store, Runtime(store, read_json(BASE / "config.json")), args.check)
        print(result)
        if result == "ROLLED_BACK":
            raise SystemExit(1)


if __name__ == "__main__":
    try:
        main()
    except RuntimeError as exc:
        # Fixed diagnostics only; never include Docker stderr, Compose contents or database records.
        print("FAILED: " + str(exc))
        raise SystemExit(1)
    except (OSError, ValueError, KeyError, TypeError, AttributeError, sqlite3.Error):
        print("FAILED: invalid host state, storage or registry response")
        raise SystemExit(1)
