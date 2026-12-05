"""CI-only real Compose JSON contract. Does not create containers or volumes."""
import copy
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile

if os.environ.get("CI") != "true":
    raise SystemExit("Restricted to CI")
ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / "deploy" / "updater"))
import updater as u

with tempfile.TemporaryDirectory() as name:
    directory = Path(name)
    override = directory / "image.json"
    first = u.IMAGE + "@sha256:" + "a" * 64
    second = u.IMAGE + "@sha256:" + "b" * 64
    empty = directory / "empty.env"
    empty.touch()

    def render(image):
        override.write_text(json.dumps({"services": {"server": {"image": image}}}))
        cmd = ["docker", "compose", "--project-name", u.PROJECT, "--env-file", str(empty),
               "-f", str(ROOT / "deploy" / "updater" / "compose.example.yml"),
               "-f", str(override), "config", "--format", "json"]
        return json.loads(subprocess.check_output(cmd, text=True, timeout=30))

    cfg = render(first)
    value = u.compose_contract(cfg, u.PROJECT, u.PORT, u.VOLUME, first)
    assert value == u.compose_contract(render(second), u.PROJECT, u.PORT, u.VOLUME, second)
    for name, change in (
        ("port", lambda c: c["services"]["server"]["ports"][0].update(host_ip="0.0.0.0")),
        ("volume", lambda c: c["volumes"]["preview-data"].update(name="wrong")),
        ("privilege", lambda c: c["services"]["server"].update(privileged=True)),
        ("build", lambda c: c["services"]["server"].update(build={"context": "."})),
        ("network", lambda c: c["networks"]["default"].update(name="wrong")),
        ("restart", lambda c: c["services"]["server"].update(restart="no")),
        ("mount", lambda c: c["services"]["server"]["volumes"].append({"type": "bind", "source": "/", "target": "/host"})),
        ("environment", lambda c: c["services"]["server"]["environment"].update(UNEXPECTED="value")),
    ):
        changed = copy.deepcopy(cfg)
        change(changed)
        try:
            u.compose_contract(changed, u.PROJECT, u.PORT, u.VOLUME, first)
        except RuntimeError:
            pass
        else:
            raise AssertionError("Unsafe Compose mutation accepted: " + name)
    changed = copy.deepcopy(cfg)
    changed["services"]["server"]["environment"]["ALLMY_ORIGIN"] = "https://changed.invalid"
    assert u.compose_contract(changed, u.PROJECT, u.PORT, u.VOLUME, first) != value
    print("UPDATER_COMPOSE_CONTRACT PASS: real Compose JSON, stable image-only fingerprint, eight rejected drift fixtures")
