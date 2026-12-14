"""Disposable hosted-CI rehearsal with the previously published schema-5 image.

Never run against an installed deployment. No production data, credentials,
registry writes, updater state changes or automatic restore policy.
"""
import json
import os
from pathlib import Path
import secrets
import shutil
import sqlite3
import stat
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.request

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "scripts"))
from verify_release import check_image, ci_identity, expected, require, MEDIA, TERMINAL

OLD_IMAGE = "ghcr.io/mkaand/allmy-remote@sha256:65bf9813256a27b334e50c417f5b34e7e8decb08a184982fd79cd45c8e08bd5d"
OLD_CONFIG = "sha256:7ae54a903b067fd3743d048c825b0249595bd23d5ee77d3743ffa67ab144126f"
OLD_IDENTITY = expected("aefdc113e27bd2bfe15dceb96c3c531cb7ec8d69", "177")
NEW_IMAGE = "allmy-remote:ci"
PORT = 18082
ORIGIN = f"http://localhost:{PORT}"


def docker(*args, data=None, want_success=True, timeout=60):
    result = subprocess.run(["docker", *args], input=data, text=True,
                            stdout=subprocess.PIPE, stderr=subprocess.PIPE, timeout=timeout)
    if want_success:
        require(result.returncode == 0, "Docker operation failed: " + args[0])
    else:
        require(result.returncode != 0, "Unexpected successful Docker operation: " + args[0])
    return result.stdout.strip(), result.stderr


def request(path, method="GET", body=None, cookie=None, origin=False, want=200):
    headers = {}
    if body is not None:
        headers["Content-Type"] = "application/json"
    if cookie:
        headers["Cookie"] = cookie
    if origin:
        headers["Origin"] = ORIGIN
    req = urllib.request.Request(ORIGIN + path, method=method, headers=headers,
                                 data=json.dumps(body).encode() if body is not None else None)
    try:
        response = urllib.request.urlopen(req, timeout=5)
    except urllib.error.HTTPError as exc:
        response = exc
    with response:
        require(response.status == want, f"Unexpected HTTP status: {method} {path}: {response.status}")
        raw = response.read(65536)
        return (json.loads(raw) if raw and response.headers.get("Content-Type", "").startswith("application/json") else None,
                response.headers)


def ready(identity):
    for _ in range(60):
        try:
            result, _ = request("/ready")
            if result == {"status": "ready"}:
                break
        except (OSError, RuntimeError):
            pass
        time.sleep(0.25)
    else:
        raise RuntimeError("Rehearsal server not ready")
    require(request("/api/v1/version")[0] == identity, "Rehearsal runtime identity mismatch")


def snapshot(db, schema):
    require(db.is_file() and not db.is_symlink(), "Missing private database")
    for path, mode in ((db.parent, 0o700), (db, 0o600)):
        st = path.lstat()
        require((st.st_uid, st.st_gid, stat.S_IMODE(st.st_mode)) == (65532, 65532, mode),
                "Unexpected fixture database ownership")
    require(not any(os.path.lexists(str(db) + suffix) for suffix in ("-wal", "-shm")),
            "Fixture not cleanly checkpointed")
    with sqlite3.connect(db.as_uri() + "?mode=ro&immutable=1", uri=True) as conn:
        require(conn.execute("PRAGMA user_version").fetchone() == (schema,), "Wrong fixture schema")
        require(conn.execute("PRAGMA quick_check").fetchall() == [("ok",)], "Fixture integrity failed")
        require(not conn.execute("PRAGMA foreign_key_check").fetchone(), "Fixture foreign keys failed")
        if schema == 6:
            require(conn.execute("SELECT count(*) FROM terminal_helper_credentials").fetchone() == (0,),
                    "Migration unexpectedly granted elevated enrollment")
        else:
            require(not conn.execute("SELECT 1 FROM sqlite_master WHERE name='terminal_helper_credentials'").fetchone(),
                    "Schema-5 fixture unexpectedly contains helper table")
        return {table: conn.execute("SELECT * FROM " + table + " ORDER BY 1").fetchall()
                for table in ("operators", "operator_sessions", "devices", "enrollment_grants")}


def main():
    require(os.environ.get("CI") == "true" and os.environ.get("GITHUB_ACTIONS") == "true"
            and os.geteuid() == 0, "Hosted CI only")
    run_id = os.environ["GITHUB_RUN_ID"]
    attempt = os.environ["GITHUB_RUN_ATTEMPT"]
    require(run_id.isdecimal() and attempt.isdecimal(), "Invalid CI identity")
    name = "allmy-ci-schema-" + run_id + "-" + attempt + "-" + secrets.token_hex(5)
    volume = name + "-data"
    created = False
    running = False
    new_identity = ci_identity()
    require(new_identity["expected_schema"] == 6, "Expected schema-6 candidate")
    docker("pull", OLD_IMAGE, timeout=120)
    old_obj = json.loads(docker("image", "inspect", OLD_IMAGE)[0])[0]
    require(check_image(old_obj, OLD_IDENTITY) == OLD_CONFIG and OLD_IMAGE in old_obj.get("RepoDigests", []),
            "Published schema-5 image identity mismatch")
    new_obj = json.loads(docker("image", "inspect", NEW_IMAGE)[0])[0]
    check_image(new_obj, new_identity)
    # Unique volume and container; no host project, network, or path reused.
    docker("volume", "create", "--label", "allmy.ci.rehearsal=" + name, volume)
    created = True
    try:
        vol = json.loads(docker("volume", "inspect", volume)[0])[0]
        require(vol["Name"] == volume and vol["Driver"] == "local"
                and vol["Labels"].get("allmy.ci.rehearsal") == name and not vol.get("Options"),
                "Unexpected disposable volume")
        mount = Path(vol["Mountpoint"])
        require(mount.is_absolute() and mount.name == "_data" and mount.parent.name == volume,
                "Unexpected disposable volume path")
        db = mount / "state" / "core.sqlite"
        common = ["--pull=never", "--user", "65532:65532", "--read-only",
                  "--cap-drop", "ALL", "--security-opt", "no-new-privileges",
                  "--memory", "256m", "--pids-limit", "64",
                  "--mount", f"type=volume,source={volume},target=/data",
                  "-e", "ALLMY_DATA_DIR=/data/state", "-e", "ALLMY_ORIGIN=" + ORIGIN]

        def offline(image, *args, data=None, fail=False):
            # No network or port during bootstrap/migration/refusal checks.
            return docker("run", "--rm", "--name", name + "-offline", "--network", "none",
                          "-i", *common, image, *args, data=data, want_success=not fail)

        def start(image, identity):
            nonlocal running
            docker("run", "-d", "--name", name, "-p", f"127.0.0.1:{PORT}:8080",
                   *common, image)
            running = True
            ready(identity)

        def stop():
            nonlocal running
            docker("stop", "-t", "10", name)
            status = json.loads(docker("container", "inspect", name)[0])[0]["State"]
            require(status["ExitCode"] == 0 and not status["Running"], "Unclean fixture shutdown")
            docker("rm", name)
            running = False

        password = secrets.token_urlsafe(24)
        offline(OLD_IMAGE, "init-admin", data=password + "\n")
        start(OLD_IMAGE, OLD_IDENTITY)
        _, headers = request("/api/v1/session/login", "POST",
                             {"username": "admin", "password": password}, origin=True)
        cookie = headers["Set-Cookie"].split(";", 1)[0]
        for platform in ("windows", "linux"):
            grant = request("/api/v1/enrollment/grants", "POST", {"name": "CI " + platform},
                            cookie, True, 201)[0]["grant"]
            device = request("/api/v1/enrollment/exchange", "POST",
                             {"grant": grant, "platform": platform}, want=201)[0]
            if platform == "windows":
                request("/api/v1/devices/" + device["id"] + "/revoke", "POST",
                        cookie=cookie, origin=True)
        request("/api/v1/enrollment/grants", "POST", {"name": "CI pending"},
                cookie, True, 201)
        stop()
        before = snapshot(db, 5)
        require(len(before["operators"]) == 1 and len(before["devices"]) == 2
                and len(before["operator_sessions"]) == 1 and len(before["enrollment_grants"]) == 1,
                "Incomplete schema-5 fixture")
        # Private backup outside the disposable volume. No backup exported.
        with tempfile.TemporaryDirectory(prefix="allmy-ci-schema-backup-") as directory:
            backup = Path(directory) / "core.sqlite"
            shutil.copyfile(db, backup)
            backup.chmod(0o600)
            require(backup.read_bytes() == db.read_bytes(), "Backup content mismatch")

            _, err = offline(NEW_IMAGE, fail=True)
            require("requires explicit offline migration" in err, "Unexpected new-image refusal")
            require(snapshot(db, 5) == before, "Refused startup changed fixture")
            offline(NEW_IMAGE, "migrate-schema")
            require(snapshot(db, 6) == before, "Migration changed ordinary records")
            _, err = offline(OLD_IMAGE, fail=True)
            require("unsupported schema version 6" in err, "Old image failed for unexpected reason")
            require(snapshot(db, 6) == before, "Old image refusal changed records")

            start(NEW_IMAGE, new_identity)
            devices, _ = request("/api/v1/devices", cookie=cookie)
            require(len(devices) == 2 and {d["platform"] for d in devices} == {"windows", "linux"}
                    and any(d["status"] == "revoked" for d in devices)
                    and not any(d.get("elevated_terminal_available") for d in devices),
                    "Migrated registry/authentication mismatch")
            for method, path in MEDIA + TERMINAL:
                request(path, method, want=404)
            stop()
            require(snapshot(db, 6) == before, "Post-start records differ")

            # Explicit offline restore of the synthetic backup only. Never
            # start an old image against migrated storage or automate restore.
            restored = db.with_name("core.sqlite.ci-restore")
            require(not os.path.lexists(restored), "Unexpected restore path")
            with restored.open("xb") as stream:
                stream.write(backup.read_bytes())
                stream.flush()
                os.fsync(stream.fileno())
            os.chown(restored, 65532, 65532)
            restored.chmod(0o600)
            os.replace(restored, db)
            fd = os.open(db.parent, os.O_DIRECTORY | os.O_RDONLY)
            try:
                os.fsync(fd)
            finally:
                os.close(fd)
            require(snapshot(db, 5) == before, "Restored schema or records differ")
            start(OLD_IMAGE, OLD_IDENTITY)
            require(len(request("/api/v1/devices", cookie=cookie)[0]) == 2,
                    "Restored administrator/registry unavailable")
            stop()
            require(snapshot(db, 5) == before, "Recovered database records differ")
        print("SCHEMA_TRANSITION_REHEARSAL PASS: published schema 5, explicit migration, ordinary records, disabled routes, incompatible startup refusal, offline backup recovery", flush=True)
    finally:
        if running:
            docker("rm", "-f", name)
        # The offline container is --rm; a timeout must not leave it alive.
        found = docker("ps", "-aq", "--filter", "name=^/" + name + "-offline$")[0]
        if found:
            docker("rm", "-f", name + "-offline")
        if created:
            docker("volume", "rm", volume)


if __name__ == "__main__":
    main()
