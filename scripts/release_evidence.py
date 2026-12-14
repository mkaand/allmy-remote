"""Read-only evidence for exact CI artifacts; never signs, publishes or deploys."""
import hashlib
import importlib.util
import json
import os
from pathlib import Path
import re
import sys

from release_version import read_version
from verify_agent_set import PLATFORMS, require, verify
from verify_release import DIGEST, REVISION, expected
from prepare_terminal_helper_release import BINARIES, MAX_BINARY

INSTALLER = Path(__file__).resolve().parents[1] / "deploy/linux/install-linux.py"


def installer_names():
    spec = importlib.util.spec_from_file_location("installer_policy", INSTALLER)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module.EXPECTED


def file_descriptor(path):
    require(path.is_file() and not path.is_symlink() and path.stat().st_size > 0,
            "Missing or unsafe evidence file: " + path.name)
    with path.open("rb") as stream:
        return {"sha256": hashlib.file_digest(stream, "sha256").hexdigest(),
                "bytes": path.stat().st_size}


def exact_files(directory, names):
    require(directory.is_dir() and not directory.is_symlink()
            and {p.name for p in directory.iterdir()} == set(names),
            "Unexpected evidence artifact contents: " + directory.name)


def checked_files(directory, names, manifest):
    exact_files(directory, set(names) | {manifest})
    entries = {name: file_descriptor(directory / name) for name in sorted(names)}
    proof = file_descriptor(directory / manifest)
    lines = (directory / manifest).read_text(encoding="ascii").splitlines()
    require(len(lines) == len(entries)
            and set(lines) == {f"{entry['sha256']}  {name}" for name, entry in entries.items()},
            "Evidence checksum mismatch: " + directory.name)
    return entries, proof


def build_evidence(server, agents, installer, helpers, *, version, revision,
                   sequence, run_id, attempt, event, pr_head=""):
    identity = expected(revision, str(sequence), version)
    require(identity["expected_schema"] == 6, "Stable schema-6 evidence required")
    require(all(re.fullmatch(r"[1-9][0-9]{0,19}", x) for x in (run_id, attempt)),
            "Invalid CI run or attempt")
    require(event in ("push", "pull_request") and
            ((event == "push" and pr_head == "") or
             (event == "pull_request" and REVISION.fullmatch(pr_head))),
            "Invalid CI checkout identity")
    server_files, server_checksums = checked_files(server, {"server.tar", "image-id.txt"}, "SHA256SUMS")
    image_id = (server / "image-id.txt").read_text(encoding="ascii").strip()
    require(DIGEST.fullmatch(image_id), "Invalid tested server image identity")
    public_version = "v" + version
    exact_files(agents, set(PLATFORMS))
    # Top-level entries in these two artifact roots are directories.
    agent_set = verify(agents, public_version, revision)
    installer_files, installer_manifest = checked_files(installer, installer_names(), "INSTALL-SHA256SUMS")
    linux_dir = agents / "linux"
    for name in (*PLATFORMS["linux"][1], "BUILD-INFO", "SHA256SUMS"):
        require(installer_files[name] == file_descriptor(linux_dir / name),
                "Installer differs from verified Linux artifact: " + name)
    require(installer_files["install-linux.py"] == file_descriptor(INSTALLER),
            "Installer script differs from tested checkout")
    exact_files(helpers, set(BINARIES))
    helper_set = {}
    for directory, (platform, name) in BINARIES.items():
        path = helpers / directory
        exact_files(path, {name, "BUILD-INFO", "SHA256SUMS"})
        require((path / "BUILD-INFO").read_text(encoding="ascii").splitlines() ==
                [f"version={public_version}", f"revision={revision}",
                 f"platform={platform}", f"sequence={sequence}"],
                "Helper build identity mismatch")
        descriptor = file_descriptor(path / name)
        require(descriptor["bytes"] <= MAX_BINARY
                and (path / "SHA256SUMS").read_text(encoding="ascii").splitlines() ==
                [f"{descriptor['sha256']}  {name}"], "Helper evidence checksum mismatch")
        helper_set[platform] = {"name": name, **descriptor}
    return {
        "evidence_schema": 1,
        "purpose": "ci-review-only",
        "identity": identity,
        "ci": {"event": event, "run_id": run_id, "attempt": attempt,
               "tested_revision": revision, "pull_request_head": pr_head or None},
        "server": {"image_id": image_id, "files": server_files,
                   "checksum_manifest": server_checksums},
        "agents": agent_set,
        "linux_installer": {"files": installer_files, "checksum_manifest": installer_manifest},
        "terminal_helpers": {"binaries": helper_set, "production_signature": False},
        "publication_authorized": False,
        "physical_acceptance": False,
    }


if __name__ == "__main__":
    require(len(sys.argv) == 5, "Expected four exact artifact roots")
    print(json.dumps(build_evidence(*map(Path, sys.argv[1:]), version=read_version(),
                                    revision=os.environ["GITHUB_SHA"],
                                    sequence=int(os.environ["GITHUB_RUN_NUMBER"]),
                                    run_id=os.environ["GITHUB_RUN_ID"],
                                    attempt=os.environ["GITHUB_RUN_ATTEMPT"],
                                    event=os.environ["GITHUB_EVENT_NAME"],
                                    pr_head=os.environ.get("PR_HEAD_SHA", "")),
                     indent=2, sort_keys=True))
