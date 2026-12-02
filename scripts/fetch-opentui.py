#!/usr/bin/env python3
"""Print OPENTUI_LIB_DIR for a Rust target. Downloads stay in target/."""

import argparse
import hashlib
import os
from pathlib import Path
import subprocess
import tempfile
import zipfile

VERSION = "0.9.12"
RELEASES = "https://github.com/anomalyco/opentui/releases/download"
ASSETS = {
    "aarch64-apple-darwin": ("darwin-arm64", "edd74da3bc85d7a69fbce751458a8e87d56caf93d267a61c21c0b91971e4fb63"),
}


def fetch(target, root):
    platform, digest = ASSETS[target]
    destination = root / VERSION / platform
    if (destination / ".sha256").is_file() and (destination / ".sha256").read_text() == digest:
        return destination
    destination.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=destination.parent) as temporary:
        archive = Path(temporary) / "native.zip"
        url = f"{RELEASES}/v{VERSION}/opentui-native-v{VERSION}-{platform}.zip"
        subprocess.run(["curl", "--proto", "=https", "--proto-redir", "=https", "-fsSL", url, "-o", archive], check=True)
        sha = hashlib.sha256()
        with archive.open("rb") as stream:
            for block in iter(lambda: stream.read(1 << 20), b""):
                sha.update(block)
        if sha.hexdigest() != digest:
            raise ValueError(f"SHA-256 mismatch for {url}")
        unpacked = Path(temporary) / "unpacked"
        with zipfile.ZipFile(archive) as native:
            native.extractall(unpacked)
        (unpacked / ".sha256").write_text(digest)
        try:
            os.rename(unpacked, destination)
        except OSError:
            if not (destination / ".sha256").is_file() or (destination / ".sha256").read_text() != digest:
                raise
    return destination


if __name__ == "__main__":
    cli = argparse.ArgumentParser(description=__doc__)
    cli.add_argument("target", choices=ASSETS)
    args = cli.parse_args()
    print(fetch(args.target, Path(__file__).resolve().parents[1] / "target" / "native"))
