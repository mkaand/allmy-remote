"""Read the canonical public release version from the checked-out source."""
from pathlib import Path
import re

VERSION_FILE = Path(__file__).resolve().parents[1] / "VERSION"


def read_version(path=VERSION_FILE):
    raw = path.read_bytes()
    match = re.fullmatch(rb"0[.]2[.]([1-9][0-9]{0,19})\n", raw)
    if match is None or int(match[1]) >= 2**64:
        raise RuntimeError("Invalid canonical stable release VERSION")
    return raw[:-1].decode("ascii")


if __name__ == "__main__":
    print(read_version())
