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
    # This file renders only the checked-in example (no host environment or
    # real credentials). Log the field names and version to diagnose CLI drift.
    print("UPDATER_COMPOSE_CLI " + subprocess.check_output(
        ["docker", "compose", "version", "--short"], text=True, timeout=30).strip(), flush=True)
    print("UPDATER_COMPOSE_FIXTURE " + json.dumps(cfg, sort_keys=True), flush=True)
    value = u.compose_contract(cfg, u.PROJECT, u.PORT, u.VOLUME, first)
    for inherited in (False, True):
        changed = copy.deepcopy(cfg)
        service = changed["services"]["server"]
        for key in ("command", "entrypoint"):
            if inherited:
                service[key] = None
            else:
                service.pop(key, None)
        assert u.compose_contract(changed, u.PROJECT, u.PORT, u.VOLUME, first) == value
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
        ("command list", lambda c: c["services"]["server"].update(command=["init-admin"])),
        ("command empty list", lambda c: c["services"]["server"].update(command=[])),
        ("command empty string", lambda c: c["services"]["server"].update(command="")),
        ("entrypoint list", lambda c: c["services"]["server"].update(entrypoint=["/bin/sh"])),
        ("entrypoint empty list", lambda c: c["services"]["server"].update(entrypoint=[])),
        ("entrypoint empty string", lambda c: c["services"]["server"].update(entrypoint="")),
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
    print("UPDATER_COMPOSE_CONTRACT PASS: real Compose JSON, stable image-only fingerprint, fourteen rejected drift fixtures, inherited null equivalence")
