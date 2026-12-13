"""Publish only complete, verified signed agent sets from current master CI."""
import hashlib
import json
import os
from pathlib import Path
import subprocess
import tempfile

from prepare_agent_release import ASSETS, REVISION, release_kind
from publish_preview import current_master
from verify_agent_set import require

REPO = "mkaand/allmy-remote"
NAMES = set(ASSETS.values()) | {"agent-release.json", "agent-release.json.sig"}


def gh(*args):
    return subprocess.check_output(["gh", *args], text=True, timeout=180)


def master_guard(revision):
    require(current_master() == revision, "Stale master; agent publication stopped")


def release_view(tag):
    return json.loads(gh("release", "view", tag, "--repo", REPO,
                         "--json", "tagName,isDraft,isPrerelease,targetCommitish,assets"))


def verify_view(view, tag, expected, draft):
    require(tag.startswith("agent-"), "Unexpected release tag")
    prerelease = release_kind(tag[len("agent-"):]) == "preview"
    require(view.get("tagName") == tag and view.get("isDraft") is draft
            and view.get("isPrerelease") is prerelease,
            "Unexpected release identity or publication state")
    assets = view.get("assets", [])
    require(len(assets) == len(expected) and
            {a.get("name"): a.get("size") for a in assets} == expected,
            "Incomplete or unexpected uploaded release assets")


def digest(path):
    with path.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def verify_tag(tag, revision):
    ref = json.loads(gh("api", "repos/" + REPO + "/git/ref/tags/" + tag))
    require(ref.get("ref") == "refs/tags/" + tag and
            ref.get("object", {}).get("type") == "commit" and
            ref.get("object", {}).get("sha") == revision,
            "Agent release tag does not identify the tested commit")


def publish(directory, version, revision):
    prerelease = release_kind(version) == "preview"
    require(REVISION.fullmatch(revision), "Invalid publication identity")
    require({p.name for p in directory.iterdir()} == NAMES, "Unexpected local assets")
    require(all(p.is_file() and not p.is_symlink() for p in directory.iterdir()),
            "Unsafe local release assets")
    metadata = json.loads((directory / "agent-release.json").read_bytes())
    require(metadata.get("version") == version and metadata.get("revision") == revision,
            "Manifest release identity mismatch")
    expected = {name: (directory / name).stat().st_size for name in NAMES}
    require(all(expected.values()), "Empty release asset")
    tag = "agent-" + version
    master_guard(revision)
    # Never move, overwrite or reuse an existing tag or published release.
    gh("api", "--method", "POST", "repos/" + REPO + "/git/refs",
       "-f", "ref=refs/tags/" + tag, "-f", "sha=" + revision)
    verify_tag(tag, revision)
    gh("release", "create", tag, *(str(directory / n) for n in sorted(NAMES)),
       "--repo", REPO, "--verify-tag", "--target", revision, "--draft",
       *(["--prerelease"] if prerelease else []),
       "--latest=false", "--title", "AllMy Remote Agents " + version,
       "--notes", "Signed Windows and Linux amd64 agent release. Revision: " + revision)
    verify_view(release_view(tag), tag, expected, True)
    with tempfile.TemporaryDirectory(prefix="verified-agent-release-") as temp:
        gh("release", "download", tag, "--repo", REPO, "--dir", temp,
           "--pattern", "agent-release.json*", "--pattern", "allmy-agent-*.zip")
        downloaded = Path(temp)
        require({p.name for p in downloaded.iterdir()} == NAMES, "Downloaded asset set differs")
        for name in NAMES:
            require(digest(downloaded / name) == digest(directory / name), "Uploaded asset differs: " + name)
    verify_tag(tag, revision)
    master_guard(revision)
    gh("release", "edit", tag, "--repo", REPO, "--draft=false",
       "--prerelease=" + ("true" if prerelease else "false"), "--latest=false")
    verify_view(release_view(tag), tag, expected, False)
    verify_tag(tag, revision)
    print("AGENT_RELEASE_PUBLICATION PASS " + version + " " + revision)


def main():
    require(os.environ.get("GITHUB_EVENT_NAME") == "push" and
            os.environ.get("GITHUB_REF") == "refs/heads/master" and
            os.environ.get("GITHUB_REPOSITORY") == REPO, "Unauthorized agent publication")
    version = "v0.2.0-preview." + os.environ["GITHUB_RUN_NUMBER"] + "." + os.environ["GITHUB_RUN_ATTEMPT"]
    publish(Path(os.environ["AGENT_RELEASE_DIR"]), version, os.environ["GITHUB_SHA"])


if __name__ == "__main__":
    main()
