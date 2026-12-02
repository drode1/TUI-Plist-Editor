#!/usr/bin/env python3
import argparse
import json
import os
from pathlib import Path
import subprocess
import sys

from release import SOURCE, is_stable_tag, require_sha


MAIN = "refs/heads/main"
BREW_REFS = "refs/tags/brew-"
VERSION = Path("VERSION")
MANIFEST = Path(".version-bump.json")


def manifest(version):
    return {"version": version, "files": [{"path": str(VERSION), "format": "text"}]}


def check():
    version = VERSION.read_text(encoding="utf-8").removesuffix("\n")
    if not is_stable_tag(f"v{version}"):
        raise ValueError("VERSION должен содержать стабильную версию SemVer X.Y.Z.")
    if json.loads(MANIFEST.read_text(encoding="utf-8")) != manifest(version):
        raise ValueError(".version-bump.json не соответствует VERSION или описанию файлов версии.")
    return version


def git(*args):
    return subprocess.check_output(["git", *args], text=True).strip()


def version_tuple(tag):
    return tuple(map(int, tag[1:].split(".")))


def package_source(package):
    # Fetch the advertised object, not a possibly stale local tag. Peel annotated
    # tags and read SOURCE even when the package has no parent (older releases).
    git("fetch", "--depth=1", "--no-tags", "--no-write-fetch-head", "origin", package)
    return require_sha(git("cat-file", "blob", f"{package}^{{commit}}:{SOURCE}"))


def prepare():
    if (os.environ.get("GITHUB_EVENT_NAME") not in {"push", "workflow_dispatch"}
            or os.environ.get("GITHUB_REF") != MAIN):
        return

    head = git("rev-parse", "HEAD")
    if head != os.environ.get("GITHUB_SHA"):
        raise ValueError("HEAD не совпадает с проверенным GITHUB_SHA.")

    refs = {
        ref: oid for oid, ref in
        (line.split("\t", 1) for line in git("ls-remote", "--refs", "origin", MAIN, f"{BREW_REFS}v*").splitlines())
    }
    if refs.get(MAIN) != head:
        return

    version = check()
    tag = f"v{version}"
    brew_tags = (ref.removeprefix(BREW_REFS) for ref in refs if ref.startswith(BREW_REFS))
    latest = max((version_tuple(t) for t in brew_tags if is_stable_tag(t)), default=None)
    if latest is not None and version_tuple(tag) < latest:
        raise ValueError("VERSION ниже последнего стабильного тега. Понижение версии запрещено.")

    package = refs.get(f"{BREW_REFS}{tag}")
    if package is None or package_source(package) == head:
        return tag

    major, minor, patch = version_tuple(tag)
    version = f"{major}.{minor}.{patch + 1}"
    VERSION.write_text(f"{version}\n", encoding="utf-8")
    MANIFEST.write_text(json.dumps(manifest(version), separators=(",", ":")) + "\n", encoding="utf-8")
    git("commit", "--only", "-m", f"Поднял версию до {version} [skip ci]", "--", str(VERSION), str(MANIFEST))
    bump, *parents = git("rev-list", "--parents", "-1", "HEAD").split()
    if parents != [head]:
        raise ValueError("Коммит версии должен следовать сразу за проверенным коммитом.")
    # Even a concurrent rewind of main must block the bump, not just a divergent push.
    git("push", "--no-follow-tags", f"--force-with-lease={MAIN}:{head}", "origin", f"{bump}:{MAIN}")
    return f"v{version}"


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("command", choices=("check", "prepare"))
    args = parser.parse_args()
    try:
        if args.command == "check":
            check()
        else:
            tag = prepare()
            if tag:
                print(tag)
    except (ValueError, OSError, subprocess.CalledProcessError) as error:
        print(error, file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
