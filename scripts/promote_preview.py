"""Promote an already staged immutable schema-5 image after owner acceptance."""
import os
import subprocess

from publish_preview import (IMAGE, Registry, current_master, previous_sequence,
                             publish_aliases, same_image, token)
from verify_release import DIGEST, REPO, expected, inspect_image, require


def main():
    require(os.environ.get("GITHUB_EVENT_NAME") == "workflow_dispatch"
            and os.environ.get("GITHUB_REF") == "refs/heads/master"
            and os.environ.get("GITHUB_REPOSITORY") == REPO,
            "Not an authorized master promotion")
    revision = os.environ["PROMOTE_REVISION"]
    sequence = os.environ["PROMOTE_SEQUENCE"]
    digest = os.environ["PROMOTE_DIGEST"]
    require(DIGEST.fullmatch(digest), "Invalid promotion digest")
    require(revision == os.environ["GITHUB_SHA"] == current_master(),
            "Promotion must target current master")
    identity = expected(revision, sequence)
    require(identity["expected_schema"] == 5, "Invalid promotion schema")
    anonymous = Registry(token())
    candidate = anonymous.get(digest)
    require(candidate is not None, "Staged digest unavailable")
    for alias in ("sha-" + revision, "v" + identity["version"]):
        same_image(anonymous, alias, candidate)
    image = IMAGE + "@" + digest
    subprocess.run(["docker", "pull", "--platform", "linux/amd64", image],
                   check=True, timeout=180)
    require(inspect_image(image, identity) == candidate[1], "Staged image identity mismatch")
    secret = os.environ.pop("GHCR_TOKEN")
    registry = Registry(token(os.environ["GITHUB_ACTOR"], secret))
    same_image(registry, digest, candidate)
    for alias in ("sha-" + revision, "v" + identity["version"]):
        same_image(registry, alias, candidate)
    publish_aliases(registry, anonymous, candidate, identity, current_master, previous_sequence)
    print("GHCR_PROMOTION PASS version=v" + identity["version"] + " digest=" + digest)


if __name__ == "__main__":
    main()
