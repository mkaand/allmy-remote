"""One-time owner-approved Operation 034 promotion, no rebuild or host writes."""
import os
import subprocess

from publish_preview import IMAGE, Registry, current_master, previous_sequence, same_image, token
from verify_release import REPO, expected, inspect_image, require

REVISION = "6cd93a207a6711174d08eb3d31d89c79a4f150db"
DIGEST = "sha256:b694453bbbe89a31d8d49e03e111b6d40075def55f995ba3b2c8cd65d51dc483"
CONFIG = "sha256:29595d197a23befc0144254a866c8487bf09f3df03e0b4a1e488b9641d57580f"
OLD_DIGEST = "sha256:6a7c75350b6bbb282dc9460c50d955354e2e7733f8199e112cdc431e7423d7d6"
OLD_CONFIG = "sha256:71ab33acd33e0efc4ed411c655347619f6113bc3cc05262613d7dfcd30643c56"


def verify_discovery(registry, anonymous):
    actual = registry.get("preview")
    require(actual is not None and actual[:2] in ((OLD_DIGEST, OLD_CONFIG), (DIGEST, CONFIG)),
            "Unexpected discovery identity; refusing promotion")
    same_image(anonymous, "preview", actual)
    return actual


def main():
    require(os.environ.get("GITHUB_EVENT_NAME") == "push"
            and os.environ.get("GITHUB_REF") == "refs/heads/master"
            and os.environ.get("GITHUB_REPOSITORY") == REPO, "Unauthorized transition event")
    head = os.environ["GITHUB_SHA"]
    parents = subprocess.check_output(["git", "rev-list", "--parents", "-n", "1", head],
                                      text=True, timeout=30).split()
    require(parents == [head, REVISION], "Transition must be a direct child of accepted master")
    require(current_master() == head, "Master changed; refusing promotion")
    identity = expected(REVISION, "84")
    anonymous = Registry(token())
    candidate = anonymous.get(DIGEST)
    require(candidate is not None and candidate[:2] == (DIGEST, CONFIG), "Accepted manifest/config mismatch")
    aliases = ("sha-" + REVISION, "v" + identity["version"])
    for alias in aliases:
        same_image(anonymous, alias, candidate)
    image = IMAGE + "@" + DIGEST
    subprocess.run(["docker", "pull", "--platform", "linux/amd64", image], check=True, timeout=180)
    require(inspect_image(image, identity) == CONFIG, "Accepted image identity mismatch")
    registry = Registry(token(os.environ["GITHUB_ACTOR"], os.environ.pop("GHCR_TOKEN")))
    same_image(registry, DIGEST, candidate)
    for alias in aliases:
        same_image(registry, alias, candidate)
    previous = verify_discovery(registry, anonymous)
    if previous[0] != DIGEST:
        previous_sequence(previous, identity)
    require(current_master() == head, "Master changed; refusing discovery write")
    require(verify_discovery(registry, anonymous)[:2] == previous[:2], "Discovery changed concurrently")
    if previous[0] != DIGEST:
        registry.put("preview", candidate)
    same_image(registry, "preview", candidate)
    same_image(anonymous, "preview", candidate)
    print("GHCR_PROMOTION PASS version=v" + identity["version"] + " digest=" + DIGEST)


if __name__ == "__main__":
    main()
