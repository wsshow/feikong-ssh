"""Pack each cross-compiled fkssh binary under its installed name."""

import hashlib
from pathlib import Path
import sys
from zipfile import ZIP_DEFLATED, ZipFile


def main(platforms):
    dist = Path("dist")
    output = dist / "release"
    output.mkdir(parents=True, exist_ok=True)
    checksums = []
    for platform in platforms:
        suffix = ".exe" if platform.startswith("windows-") else ""
        archive = output / f"fkssh-{platform}.zip"
        with ZipFile(archive, "w", compression=ZIP_DEFLATED) as package:
            package.write(dist / f"fkssh-{platform}{suffix}", f"fkssh{suffix}")
        digest = hashlib.sha256(archive.read_bytes()).hexdigest()
        checksums.append(f"{digest}  {archive.name}\n")
    (output / "SHA256SUMS").write_bytes("".join(checksums).encode("ascii"))


if __name__ == "__main__":
    main(sys.argv[1:])
