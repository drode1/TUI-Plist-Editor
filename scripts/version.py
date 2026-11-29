#!/usr/bin/env python3
import argparse
import json
import os
from pathlib import Path
import subprocess
import sys

from release import is_stable_tag


MAIN = "refs/heads/main"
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


def local_tag_target(ref):
    # ^{} also peels annotated tags. An absent local tag is normal in a shallow checkout.
    result = subprocess.run(
        ["git", "rev-parse", "--verify", "--quiet", f"{ref}^{{}}"],
        text=True, stdout=subprocess.PIPE,
    )
    return result.stdout.strip()


def prepare():
    if (os.environ.get("GITHUB_EVENT_NAME") not in {"push", "workflow_dispatch"}
            or os.environ.get("GITHUB_REF") != MAIN):
        return

    head = git("rev-parse", "HEAD")
    if head != os.environ.get("GITHUB_SHA"):
        raise ValueError("HEAD не совпадает с проверенным GITHUB_SHA.")

    refs = {
        ref: oid for oid, ref in
        (line.split("\t", 1) for line in git("ls-remote", "origin", MAIN, "refs/tags/v*").splitlines())
    }
    if refs.get(MAIN) != head:
        return

    version = check()
    tag = f"v{version}"
    stable_tags = [ref.removeprefix("refs/tags/") for ref in refs if ref.startswith("refs/tags/")]
    latest = max((version_tuple(t) for t in stable_tags if is_stable_tag(t)), default=None)
    if latest is not None and version_tuple(tag) < latest:
        raise ValueError("VERSION ниже последнего стабильного тега. Понижение версии запрещено.")

    ref = f"refs/tags/{tag}"
    target = refs.get(f"{ref}^{{}}", refs.get(ref))
    bump = target is not None and target != head
    if bump:
        major, minor, patch = version_tuple(tag)
        version = f"{major}.{minor}.{patch + 1}"
        tag = f"v{version}"
        ref = f"refs/tags/{tag}"

    local_target = local_tag_target(ref)
    if local_target and (bump or local_target != head):
        raise ValueError(f"Локальный тег {tag} уже существует и не соответствует релизному коммиту.")

    if target == head:
        if not local_target:
            git("fetch", "--depth=1", "--no-tags", "origin", f"{ref}:{ref}")
    else:
        if bump:
            VERSION.write_text(f"{version}\n", encoding="utf-8")
            MANIFEST.write_text(json.dumps(manifest(version), separators=(",", ":")) + "\n", encoding="utf-8")
            git("commit", "--only", "-m", f"Поднял версию до {version} [skip ci]", "--", str(VERSION), str(MANIFEST))
        release_sha = git("rev-parse", "HEAD")
        refspecs = [f"{release_sha}:{ref}"]
        if bump:
            refspecs.append(f"{release_sha}:{MAIN}")
        current_main = git("ls-remote", "origin", MAIN)
        if current_main != f"{head}\t{MAIN}":
            raise ValueError("Удалённый main изменился во время подготовки выпуска.")
        git("push", "--atomic", "--no-follow-tags", "origin", *refspecs)
        if not local_target:
            git("update-ref", ref, release_sha, "")

    if local_tag_target(ref) != git("rev-parse", "HEAD"):
        raise ValueError(f"Тег {tag} не указывает на релизный коммит.")
    return tag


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
