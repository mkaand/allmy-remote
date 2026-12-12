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
            re.fullmatch(r"version=v0[.]2[.]0-preview[.][1-9][0-9]*[.][1-9][0-9]*", lines[0]) and
            re.fullmatch(r"revision=[0-9a-f]{40}", lines[1]) and
            lines[2] == "platform=linux/amd64", "Invalid agent build identity")
    return lines[0].split("=", 1)[1]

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
    u = sub.add_parser("uninstall")
    u.add_argument("--uid", type=int, required=True)
    u.add_argument("--confirm-local-wipe", action="store_true")
    sub.add_parser("rollback-portal")
    args = p.parse_args()
    require(os.geteuid() == 0, "One-time administrator authorization required")
    {"install": install, "uninstall": uninstall, "rollback-portal": rollback}[args.action](args)

if __name__ == "__main__":
    try:
        main()
    except (RuntimeError, OSError, subprocess.CalledProcessError, ValueError) as exc:
        print("Installation operation stopped:", exc, file=sys.stderr)
        sys.exit(1)
