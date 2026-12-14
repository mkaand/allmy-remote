#!/usr/bin/env python3
"""Root-staged preview installer. No distro settings or shared credential deletion."""
import argparse
import fcntl
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import stat
import subprocess
import sys
import tempfile

BASE = "46.2-0ubuntu1"
PATCHED = BASE + "+allmy1"
PACKAGE = "xdg-desktop-portal-gnome"
ORIGINAL_SHA256 = "0a1d5607e2229070678dbcbeb823dafdbb982dc05e7df8ef7afdf2616f219e8f"
ROOT = Path("/var/lib/allmy-remote-install")
BINARIES = ("allmy-agent", "allmy-remote", "allmy-credential-broker")
TEMPLATES = ("provision-broker.sh", "allmy-remote-credential@.service",
             "allmy-remote-credential@.socket", "allmy-remote-credential-legacy.conf")
UPDATE_UNITS = ("allmy-remote-update@.service", "allmy-remote-update@.socket")
SHARED = {
    "/usr/local/bin/allmy-agent": "allmy-agent",
    "/usr/local/bin/allmy-remote": "allmy-remote",
    "/usr/local/libexec/allmy-credential-broker": "allmy-credential-broker",
    "/etc/systemd/system/allmy-remote-credential@.service": TEMPLATES[1],
    "/etc/systemd/system/allmy-remote-credential@.socket": TEMPLATES[2],
    "/usr/share/applications/com.allmy.Remote.desktop": "com.allmy.Remote.desktop",
    "/etc/systemd/system/allmy-remote-update@.service": UPDATE_UNITS[0],
    "/etc/systemd/system/allmy-remote-update@.socket": UPDATE_UNITS[1],
}
EXTRAS = ("BUILD-INFO", "SHA256SUMS", "install-linux.py", "portal-backport.deb",
          "xdg-desktop-portal-gnome_46.2.orig.tar.xz",
          "xdg-desktop-portal-gnome_46.2-0ubuntu1.debian.tar.xz",
          "upstream.patch", "portal.buildinfo", "build-portal-backport.sh")
EXPECTED = set(BINARIES + TEMPLATES + UPDATE_UNITS + EXTRAS + ("com.allmy.Remote.desktop",))

def require(ok, msg):
    if not ok:
        raise RuntimeError(msg)

def run(*args, capture=False):
    return subprocess.run(args, check=True, text=True,
                          stdout=subprocess.PIPE if capture else None).stdout

def digest(path):
    h = hashlib.sha256()
    with open(path, "rb") as stream:
        for chunk in iter(lambda: stream.read(1024 * 1024), b""):
            h.update(chunk)
    return h.hexdigest()

def protected(path, directory=False):
    s = path.lstat()
    require((stat.S_ISDIR(s.st_mode) if directory else stat.S_ISREG(s.st_mode))
            and s.st_uid == 0 and not s.st_mode & 0o022
            and (directory or s.st_nlink == 1), "Unsafe root-staged path: " + str(path))

def root_dir(path):
    require(path.is_absolute(), "Absolute staging path required")
    for p in (path, *path.parents):
        protected(p, True)

def verify_bundle(path, manifest_hash):
    root_dir(path)
    require(re.fullmatch(r"[a-f0-9]{64}", manifest_hash), "Expected manifest digest required")
    manifest = path / "INSTALL-SHA256SUMS"
    protected(manifest)
    require(digest(manifest) == manifest_hash, "Installer manifest digest mismatch")
    require({p.name for p in path.iterdir()} == EXPECTED | {"INSTALL-SHA256SUMS"},
            "Unexpected or missing installer files")
    entries = {}
    for line in manifest.read_text(encoding="ascii").splitlines():
        m = re.fullmatch(r"([a-f0-9]{64})  ([A-Za-z0-9_.@+-]+)", line)
        require(m and m[2] in EXPECTED and m[2] not in entries, "Invalid installer checksum")
        entries[m[2]] = m[1]
    require(set(entries) == EXPECTED, "Incomplete installer checksum set")
    for name, sha in entries.items():
        protected(path / name)
        require(digest(path / name) == sha, "Installer checksum mismatch: " + name)
    return entries

def bundle_version(bundle):
    lines = (bundle / "BUILD-INFO").read_text(encoding="ascii").splitlines()
    require(len(lines) == 3 and
            re.fullmatch(r"version=v0[.]2[.](?:0-preview[.][1-9][0-9]{0,19}[.][1-9][0-9]{0,19}|[1-9][0-9]{0,19})", lines[0]) and
            re.fullmatch(r"revision=[0-9a-f]{40}", lines[1]) and
            lines[2] == "platform=linux/amd64", "Invalid agent build identity")
    version = lines[0].split("=", 1)[1]
    version_tuple(version)
    return version

def install_update_units(bundle, uid):
    for name in UPDATE_UNITS:
        run("install", "-o", "root", "-g", "root", "-m", "0644",
            str(bundle / name), "/etc/systemd/system/" + name)
    run("systemctl", "daemon-reload")
    run("systemctl", "enable", "--now", "allmy-remote-update@" + uid + ".socket")
    run("systemctl", "is-active", "--quiet", "allmy-remote-update@" + uid + ".socket")

def os_base():
    values = {}
    for line in Path("/etc/os-release").read_text().splitlines():
        if "=" in line:
            k, v = line.split("=", 1)
            values[k] = v.strip('"')
    ident = values.get("ID")
    require(ident in ("ubuntu", "zorin"), "Installer currently supports Ubuntu and Zorin only")
    base = values.get("UBUNTU_CODENAME") or values.get("VERSION_CODENAME")
    require(base in ("jammy", "noble"), "Unreviewed Ubuntu base")
    return base

def installed():
    p = subprocess.run(["dpkg-query", "-W", "-f=${db:Status-Abbrev} ${Version}", PACKAGE],
                       text=True, capture_output=True)
    return p.stdout[4:].strip() if p.returncode == 0 and p.stdout.startswith("ii ") else ""

def newer(a, b):
    return subprocess.run(["dpkg", "--compare-versions", a, "gt", b]).returncode == 0

def portal_action(base, current, official):
    # Never apply the narrow Noble patch over an unknown or newer package.
    if base != "noble" or current not in (BASE, PATCHED):
        return "skip"
    if official and newer(official, BASE):
        return "official"
    return "patched" if current == PATCHED else "backport"

def available_versions():
    # APT repository versions, not the locally installed version in policy.
    rows = run("apt-cache", "madison", PACKAGE, capture=True).splitlines()
    versions = []
    for row in rows:
        parts = [v.strip() for v in row.split("|")]
        if (len(parts) == 3 and parts[1] and parts[1] != PATCHED
                and re.search(r"\bnoble(?:-updates|-security)?/main\b", parts[2])):
            versions.append(parts[1])
    return versions

def official_latest():
    result = ""
    for v in available_versions():
        if not result or newer(v, result):
            result = v
    return result

def deb_identity(path, version):
    for field, want in (("Package", PACKAGE), ("Version", version), ("Architecture", "amd64")):
        require(run("dpkg-deb", "-f", str(path), field, capture=True).strip() == want,
                "Portal package identity mismatch")

def apt_install(*packages):
    # No removal or arbitrary upgrades; APT signature verification stays enabled.
    run("apt-get", "-y", "--no-remove", "--no-install-recommends", "install", *packages)

def portal_install(bundle, base, apply):
    current = installed()
    action = portal_action(base, current, official_latest())
    print("PORTAL_POLICY", action, current or "not-installed", flush=True)
    if action == "official":
        print("Newer repository package available; use normal distribution updates. Backport skipped.")
    if action != "backport" or not apply:
        return
    require(BASE in available_versions(), "Original repository package unavailable; no rollback")
    root_dir(ROOT)
    rollback = ROOT / "portal-rollback.deb"
    require(not rollback.exists(), "Existing rollback package: review before replacing")
    with tempfile.TemporaryDirectory(dir=ROOT) as work:
        subprocess.run(["apt-get", "download", PACKAGE + "=" + BASE], cwd=work, check=True)
        files = list(Path(work).glob("*.deb"))
        require(len(files) == 1, "Rollback download ambiguous")
        deb_identity(files[0], BASE)
        require(digest(files[0]) == ORIGINAL_SHA256, "Original Ubuntu package checksum mismatch")
        shutil.copyfile(files[0], rollback)
        rollback.chmod(0o600)
    deb = bundle / "portal-backport.deb"
    deb_identity(deb, PATCHED)
    try:
        apt_install(str(deb))
        require(installed() == PATCHED, "Backport installation not verified")
    except Exception:
        if installed() == PATCHED:
            run("apt-get", "-y", "--no-remove", "--allow-downgrades", "install", str(rollback))
        raise
    print("Portal backport installed; normal logout/reboot required. No APT hold.")

def install(args):
    bundle = Path(args.bundle)
    entries = verify_bundle(bundle, args.manifest_sha256)
    version = bundle_version(bundle)
    base = os_base()
    require(run("dpkg", "--print-architecture", capture=True).strip() == "amd64", "amd64 required")
    uid = str(args.uid)
    require(args.uid >= 1000, "Explicit desktop UID required")
    if ROOT.exists():
        root_dir(ROOT)
        require({p.name for p in ROOT.iterdir()} == {"portal-rollback.deb"} and installed() == PATCHED,
                "Existing or partial installer state: reconcile before reinstall")
        protected(ROOT / "portal-rollback.deb")
        require(digest(ROOT / "portal-rollback.deb") == ORIGINAL_SHA256, "Rollback checksum mismatch")
    for dest in SHARED:
        require(not os.path.lexists(dest), "Existing installation: " + dest)
    for path in ("/etc/allmy-remote/credentials/" + uid + ".mode",
                 "/var/lib/allmy-remote-cred-" + uid):
        require(not os.path.lexists(path), "Existing credential provisioning")
    require(subprocess.run(["getent", "passwd", "allmy-cred-" + uid],
                           stdout=subprocess.DEVNULL).returncode == 2, "Existing broker account")
    # Require an explicitly clean, logged-in user's enrollment; old manual
    # deployments must be selectively removed before using this installer.
    account = run("getent", "passwd", uid, capture=True).strip().split(":")
    require(len(account) == 7 and account[2] == uid, "Desktop account not found")
    print("Installing for UID", uid, "Ubuntu base", base, flush=True)
    ROOT.mkdir(mode=0o700, exist_ok=True)
    record = ROOT / "installation.json"
    record.write_text(json.dumps({"uid": uid, "state": "pending", "version": version, "files": entries}) + "\n")
    run("apt-get", "update")
    gtk = "libgtk-3-0" if base == "jammy" else "libgtk-3-0t64"
    apt_install(gtk, "libsecret-1-0", "libayatana-appindicator3-1", "libpipewire-0.3-0",
                "libxcb1", "libxcb-randr0", "python3", "xdg-desktop-portal", "pipewire")
    portal_install(bundle, base, args.portal_backport)
    cmd = ["bash", str(bundle / TEMPLATES[0]), "--fresh", uid, str(bundle)]
    if args.allow_legacy_key:
        cmd.append("--allow-legacy-key")
    run(*cmd)
    run("install", "-o", "root", "-g", "root", "-m", "0644",
        str(bundle / "com.allmy.Remote.desktop"), "/usr/share/applications/com.allmy.Remote.desktop")
    install_update_units(bundle, uid)
    for path, name in SHARED.items():
        protected(Path(path))
        require(digest(path) == entries[name], "Installed file mismatch")
    record.write_text(json.dumps({"uid": uid, "state": "installed", "version": version, "files": entries}) + "\n")
    print("INSTALL PASS. Launch AllMy Remote as the desktop user; pair and opt in locally.")

def version_tuple(version):
    stable = re.fullmatch(r"v0[.]2[.]([1-9][0-9]{0,19})", version)
    if stable:
        patch = int(stable[1])
        require(patch < 2**64, "Stable version overflow")
        return (1, patch, 0)
    match = re.fullmatch(r"v0[.]2[.]0-preview[.]([1-9][0-9]{0,19})[.]([1-9][0-9]{0,19})", version)
    require(match is not None, "Invalid preview or stable version")
    values = tuple(map(int, match.groups()))
    require(all(n < 2**64 for n in values), "Preview version overflow")
    return (0, *values)


def atomic_record(path, data):
    protected(path)
    fd, temp = tempfile.mkstemp(prefix=".installation-bootstrap-", dir=path.parent)
    try:
        with os.fdopen(fd, "w", encoding="ascii") as stream:
            stream.write(json.dumps(data, sort_keys=True) + "\n")
            stream.flush()
            os.fsync(stream.fileno())
        os.replace(temp, path)
        sync_dir(path.parent)
    finally:
        if os.path.lexists(temp):
            os.unlink(temp)


def sync_dir(path):
    fd = os.open(path, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def bootstrap_target_state(path, previous, new):
    if not os.path.lexists(path):
        require(previous is None, "Existing installed binary missing: " + str(path))
        return False
    protected(path)
    actual = digest(path)
    require(actual == new or (previous is not None and actual == previous),
            "Unknown installed content: " + str(path))
    return actual == new


def desktop_agent_lock(uid):
    # Open the already-existing per-user lock without following links or
    # writing as root into a user-controlled directory.
    runtime = Path("/run/user") / uid
    root_dir(runtime.parent)
    fd = os.open(runtime, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
    try:
        st = os.fstat(fd)
        require(st.st_uid == int(uid) and not st.st_mode & 0o077,
                "Unsafe user runtime directory")
        lock = os.open("allmy-remote.lock", os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK,
                       dir_fd=fd)
        try:
            st = os.fstat(lock)
            require(stat.S_ISREG(st.st_mode) and st.st_uid == int(uid)
                    and not st.st_mode & 0o077 and st.st_nlink == 1,
                    "Unsafe desktop agent lock")
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
            return lock
        except Exception:
            os.close(lock)
            raise
    finally:
        os.close(fd)


def copy_bootstrap_file(source, destination, expected, mode):
    root_dir(destination.parent)
    # The exact reserved temporary sibling can be replaced on recovery.
    # Never copy or retain the previous executable.
    temp = destination.with_name(destination.name + ".allmy-bootstrap-new")
    if os.path.lexists(temp):
        protected(temp)
        temp.unlink()
    fd = os.open(temp, os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW, mode)
    try:
        with os.fdopen(fd, "wb") as out, source.open("rb") as inp:
            shutil.copyfileobj(inp, out, 1024 * 1024)
            out.flush()
            os.fchmod(out.fileno(), mode)
            os.fsync(out.fileno())
        require(digest(temp) == expected, "Bootstrap binary staging mismatch")
        os.replace(temp, destination)
        sync_dir(destination.parent)
    finally:
        if os.path.lexists(temp):
            temp.unlink()


def bootstrap(args):
    """One-time administrator-authorized migration of a legacy installer record."""
    uid = str(args.uid)
    require(1000 <= args.uid < 2**32 and args.uid != 65534, "Explicit desktop UID required")
    bundle = Path(args.bundle)
    entries = verify_bundle(bundle, args.manifest_sha256)
    version = bundle_version(bundle)
    root_dir(ROOT)
    fd = os.open(ROOT, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
    try:
        fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
        lock = desktop_agent_lock(uid)
        try:
            bootstrap_locked(bundle, entries, version, uid, args.manifest_sha256)
        finally:
            os.close(lock)
    finally:
        os.close(fd)


def bootstrap_locked(bundle, entries, version, uid, manifest_sha):
    record = ROOT / "installation.json"
    protected(record)
    data = json.loads(record.read_text(encoding="ascii"))
    require(data.get("uid") == uid and isinstance(data.get("files"), dict),
            "Installer ownership mismatch")
    require(not os.path.lexists(ROOT / "agent-update"),
            "Updater already initialized; use normal update recovery")
    account = run("getent", "passwd", uid, capture=True).strip().split(":")
    require(len(account) == 7 and account[2] == uid and account[0], "Desktop account not found")
    replacements = {name: Path(dest) for dest, name in SHARED.items()
                    if name in BINARIES + UPDATE_UNITS}
    if data.get("state") == "installed":
        require("version" not in data, "Installer already supports automatic updates")
        for dest, name in SHARED.items():
            if name in UPDATE_UNITS:
                require(not os.path.lexists(dest), "Unexpected existing update unit")
            else:
                protected(Path(dest))
                require(digest(dest) == data["files"].get(name), "Legacy installed file mismatch: " + dest)
        old = run("runuser", "-u", account[0], "--", "/usr/local/bin/allmy-agent", "--version",
                  capture=True).strip()
        require(version_tuple(version) > version_tuple(old), "Bootstrap must upgrade the installed version")
        previous = {name: data["files"].get(name) for name in replacements}
        next_files = dict(data["files"])
        for name in replacements:
            next_files[name] = entries[name]
        data = {"uid": uid, "state": "bootstrap-pending", "version": version,
                "files": next_files, "previous": previous, "bundle_manifest": manifest_sha}
        atomic_record(record, data)
    else:
        require(data.get("state") == "bootstrap-pending" and data.get("version") == version
                and data.get("bundle_manifest") == manifest_sha
                and set(data.get("previous", {})) == set(replacements),
                "Unrecognized pending bootstrap; use the same verified bundle")
        require(all(data["files"].get(n) == entries[n] for n in replacements),
                "Pending bootstrap release differs")
    # Validate every destination before making any further replacement.
    completed = {}
    for name, path in replacements.items():
        root_dir(path.parent)
        completed[name] = bootstrap_target_state(path, data["previous"][name], entries[name])
    for dest, name in SHARED.items():
        if name not in replacements:
            protected(Path(dest))
            require(digest(dest) == data["files"].get(name), "Unrelated installed file differs: " + dest)
    for name in ("allmy-agent", "allmy-credential-broker", "allmy-remote", *UPDATE_UNITS):
        if not completed[name]:
            copy_bootstrap_file(bundle / name, replacements[name], entries[name],
                                0o755 if name in BINARIES else 0o644)
    for name, path in replacements.items():
        protected(path)
        require(digest(path) == entries[name], "Bootstrap installation mismatch")
    run("systemctl", "daemon-reload")
    run("systemctl", "try-restart", "allmy-remote-credential@" + uid + ".service")
    run("systemctl", "is-active", "--quiet", "allmy-remote-credential@" + uid + ".socket")
    run("systemctl", "enable", "--now", "allmy-remote-update@" + uid + ".socket")
    run("systemctl", "is-active", "--quiet", "allmy-remote-update@" + uid + ".socket")
    final = {"uid": uid, "state": "installed", "version": version, "files": data["files"]}
    atomic_record(record, final)
    print("BOOTSTRAP PASS. Existing enrollment and portal retained. Launch AllMy Remote as the desktop user.")


def require_stable_transition_idle(uid):
    # The maintenance caller stops only the update socket/service before
    # taking the locks. Do not enable/disable or silently restart them here.
    for suffix in (".socket", ".service"):
        unit = "allmy-remote-update@" + uid + suffix
        require(run("systemctl", "show", "--property=LoadState", "--value", unit,
                    capture=True).strip() == "loaded", "Installed updater unit unavailable")
        require(run("systemctl", "show", "--property=ActiveState", "--value", unit,
                    capture=True).strip() == "inactive", "Stop the updater socket and service before maintenance")
    update_root = ROOT / "agent-update"
    if os.path.lexists(update_root):
        root_dir(update_root)
        require(not any(update_root.iterdir()), "Pending updater state; complete normal recovery first")


def stable_transition(args):
    """Explicit, forward-only first stable transition of an initialized installer."""
    uid = str(args.uid)
    require(1000 <= args.uid < 2**32 and args.uid != 65534, "Explicit desktop UID required")
    bundle = Path(args.bundle)
    entries = verify_bundle(bundle, args.manifest_sha256)
    version = bundle_version(bundle)
    require(version == "v0.2.1", "Only the first stable release is eligible")
    root_dir(ROOT)
    fd = os.open(ROOT, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
    try:
        fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
        lock = desktop_agent_lock(uid)
        try:
            stable_transition_locked(bundle, entries, version, uid, args.manifest_sha256)
        finally:
            os.close(lock)
    finally:
        os.close(fd)


def stable_transition_locked(bundle, entries, version, uid, manifest_sha):
    require(version == "v0.2.1", "Only the first stable release is eligible")
    require_stable_transition_idle(uid)
    record = ROOT / "installation.json"
    protected(record)
    data = json.loads(record.read_text(encoding="ascii"))
    require(data.get("uid") == uid and isinstance(data.get("files"), dict),
            "Installer ownership mismatch")
    replacements = {name: Path(dest) for dest, name in SHARED.items() if name in BINARIES}
    # All unrelated installed artifacts and service policies must remain
    # exactly as recorded. Never replace the portal or credential setup.
    for dest, name in SHARED.items():
        path = Path(dest)
        root_dir(path.parent)
        protected(path)
        require(re.fullmatch(r"[a-f0-9]{64}", str(data["files"].get(name, ""))),
                "Missing installed file identity")
        if name not in replacements:
            require(digest(path) == data["files"][name], "Unrelated installed file differs: " + dest)
        if name in UPDATE_UNITS:
            require(entries[name] == data["files"][name], "Updater unit change requires separate review")
    if data.get("state") == "installed":
        old = data.get("version")
        require(isinstance(old, str) and old.startswith("v0.2.0-preview.")
                and version_tuple(old)[0] == 0, "Initialized preview installation required")
        require(set(data) == {"uid", "state", "version", "files"}, "Unexpected installation record")
        for name, path in replacements.items():
            require(digest(path) == data["files"][name], "Installed binary differs: " + name)
        previous = {name: data["files"][name] for name in replacements}
        next_files = dict(data["files"])
        next_files.update({name: entries[name] for name in replacements})
        data = {"uid": uid, "state": "stable-transition-pending", "version": version,
                "files": next_files, "previous": previous, "previous_version": old,
                "bundle_manifest": manifest_sha}
        atomic_record(record, data)
    else:
        require(data.get("state") == "stable-transition-pending"
                and set(data) == {"uid", "state", "version", "files", "previous",
                                  "previous_version", "bundle_manifest"}
                and data.get("version") == version and data.get("bundle_manifest") == manifest_sha
                and isinstance(data.get("previous"), dict)
                and set(data["previous"]) == set(replacements)
                and isinstance(data.get("previous_version"), str)
                and data["previous_version"].startswith("v0.2.0-preview.")
                and version_tuple(data["previous_version"])[0] == 0,
                "Unrecognized pending stable transition; use the same verified bundle")
    require(all(re.fullmatch(r"[a-f0-9]{64}", str(data["previous"].get(n, "")))
                and data["files"].get(n) == entries[n] for n in replacements),
            "Pending stable transition release differs")
    # Validate all destinations before replacing any more. An interrupted
    # transition resumes forward from recorded old or exact new content.
    completed = {name: bootstrap_target_state(path, data["previous"][name], entries[name])
                 for name, path in replacements.items()}
    for name in ("allmy-agent", "allmy-credential-broker", "allmy-remote"):
        if not completed[name]:
            copy_bootstrap_file(bundle / name, replacements[name], entries[name], 0o755)
    for name, path in replacements.items():
        protected(path)
        require(digest(path) == entries[name], "Stable transition binary mismatch")
    # Same existing broker service, vault, account and credential policy.
    run("systemctl", "try-restart", "allmy-remote-credential@" + uid + ".service")
    run("systemctl", "is-active", "--quiet", "allmy-remote-credential@" + uid + ".socket")
    require_stable_transition_idle(uid)
    atomic_record(record, {"uid": uid, "state": "installed", "version": version, "files": data["files"]})
    print("STABLE TRANSITION PASS. Enrollment and portal retained. Updater socket remains stopped for maintenance acceptance.")


def uninstall(args):
    root_dir(ROOT)
    fd = os.open(ROOT, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
    try:
        fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
        uninstall_locked(args)
    finally:
        os.close(fd)

def uninstall_locked(args):
    uid = str(args.uid)
    update_root = ROOT / "agent-update"
    if os.path.lexists(update_root):
        root_dir(update_root)
        require(not any(update_root.iterdir()), "Pending updater state: reconcile before uninstall")
    record = ROOT / "installation.json"
    protected(record)
    data = json.loads(record.read_text())
    require(data["uid"] == uid and data["state"] == "installed", "Installer ownership mismatch")
    # This is step two. Local user must run wipe-local first and revoke server
    # enrollment. Verify empty broker vault via its authenticated client.
    require(args.confirm_local_wipe, "Explicit local wipe and dashboard revoke confirmation required")
    for dest, name in SHARED.items():
        protected(Path(dest))
        require(digest(dest) == data["files"][name], "Changed installed file: " + dest)
    account = run("getent", "passwd", uid, capture=True).strip().split(":")
    require(len(account) == 7 and account[2] == uid and account[0], "Desktop account not found")
    run("runuser", "-u", account[0], "--", "env", "XDG_RUNTIME_DIR=/run/user/" + uid,
        "/usr/local/bin/allmy-agent", "verify-empty-broker")
    creds = Path("/etc/allmy-remote/credentials")
    root_dir(creds)
    # Single-user installer. Refuse any other credential marker or key.
    allowed = {uid + suffix for suffix in (".mode", ".key", ".key.cred")}
    require(all(p.name in allowed for p in creds.iterdir()), "Other credential provisioning exists")
    mode = creds / (uid + ".mode")
    protected(mode)
    require(mode.read_text() == "broker-v1\n", "Unexpected provider")
    state = Path("/var/lib/allmy-remote-cred-" + uid)
    require(not state.is_symlink() and state.is_dir(), "Unexpected vault directory")
    require(all(p.name == "vault.v1" and p.is_file() and not p.is_symlink()
                for p in state.iterdir()), "Unknown vault files; refusing removal")
    dropin = Path("/etc/systemd/system/allmy-remote-credential@" + uid + ".service.d")
    if dropin.exists():
        root_dir(dropin)
        require({p.name for p in dropin.iterdir()} == {"10-key.conf"}, "Unknown broker override")
        protected(dropin / "10-key.conf")
    run("systemctl", "disable", "--now", "allmy-remote-update@" + uid + ".socket")
    run("systemctl", "stop", "allmy-remote-update@" + uid + ".service")
    if update_root.exists():
        update_root.rmdir()
    socket = "allmy-remote-credential@" + uid + ".socket"
    service = "allmy-remote-credential@" + uid + ".service"
    run("systemctl", "disable", "--now", socket)
    run("systemctl", "stop", service)
    for p in creds.iterdir():
        protected(p)
        p.unlink()
    for p in state.iterdir():
        p.unlink()
    state.rmdir()
    if dropin.exists():
        (dropin / "10-key.conf").unlink()
        dropin.rmdir()
    run("userdel", "allmy-cred-" + uid)
    for dest in SHARED:
        Path(dest).unlink()
    run("systemctl", "daemon-reload")
    # Keep rollback material and the separately managed portal package.
    record.unlink()
    if not any(ROOT.iterdir()):
        ROOT.rmdir()
    print("UNINSTALL PASS. Portal package and shared system state retained.")

def rollback(args):
    root_dir(ROOT)
    path = ROOT / "portal-rollback.deb"
    protected(path)
    deb_identity(path, BASE)
    require(digest(path) == ORIGINAL_SHA256, "Rollback checksum mismatch")
    require(installed() == PATCHED, "Refusing to downgrade unknown/newer portal package")
    require(not newer(official_latest() or BASE, BASE), "Newer repository package available; prefer it")
    run("apt-get", "-y", "--no-remove", "--allow-downgrades", "install", str(path))
    require(installed() == BASE, "Portal rollback not verified")
    path.unlink()
    if not any(ROOT.iterdir()):
        ROOT.rmdir()
    print("PORTAL ROLLBACK PASS. Logout/reboot required.")

def main():
    p = argparse.ArgumentParser(description=__doc__)
    sub = p.add_subparsers(dest="action", required=True)
    i = sub.add_parser("install")
    i.add_argument("--uid", type=int, required=True)
    i.add_argument("--bundle", required=True)
    i.add_argument("--manifest-sha256", required=True)
    i.add_argument("--portal-backport", action="store_true")
    i.add_argument("--allow-legacy-key", action="store_true")
    b = sub.add_parser("bootstrap-update")
    b.add_argument("--uid", type=int, required=True)
    b.add_argument("--bundle", required=True)
    b.add_argument("--manifest-sha256", required=True)
    t = sub.add_parser("stable-transition")
    t.add_argument("--uid", type=int, required=True)
    t.add_argument("--bundle", required=True)
    t.add_argument("--manifest-sha256", required=True)
    u = sub.add_parser("uninstall")
    u.add_argument("--uid", type=int, required=True)
    u.add_argument("--confirm-local-wipe", action="store_true")
    sub.add_parser("rollback-portal")
    args = p.parse_args()
    require(os.geteuid() == 0, "One-time administrator authorization required")
    {"install": install, "bootstrap-update": bootstrap, "stable-transition": stable_transition,
     "uninstall": uninstall, "rollback-portal": rollback}[args.action](args)

if __name__ == "__main__":
    try:
        main()
    except (RuntimeError, OSError, subprocess.CalledProcessError, ValueError) as exc:
        print("Installation operation stopped:", exc, file=sys.stderr)
        sys.exit(1)
