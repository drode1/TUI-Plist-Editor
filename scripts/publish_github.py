#!/usr/bin/env python3
import hashlib
import json
import os
from pathlib import Path
import subprocess
import sys

from release import (
    CHECKSUMS,
    RELEASE_NOTES,
    archive_digest,
    archive_name,
    checksum_list,
    require_sha,
    require_tag,
)


def gh(*args):
    return subprocess.check_output(["gh", *args], text=True)


def api(endpoint, *args):
    return json.loads(gh("api", endpoint, *args))


def find_release(repo, tag):
    # Drafts are invisible to GET /releases/tags/{tag}. In the failed Actions runs
    # GET /releases also omitted them, so lookup goes through gh release view.
    result = subprocess.run(
        [
            "gh",
            "release",
            "view",
            tag,
            "--repo",
            repo,
            "--json",
            "databaseId,tagName,isDraft,isPrerelease,url",
        ],
        text=True,
        capture_output=True,
    )
    if result.returncode != 0:
        detail = f"{result.stderr}\n{result.stdout}".lower()
        if "release not found" in detail:
            return None
        raise subprocess.CalledProcessError(
            result.returncode, result.args, result.stdout, result.stderr
        )
    payload = json.loads(result.stdout)
    if payload.get("tagName") != tag:
        raise ValueError(f"GitHub release tag mismatch for {tag}.")
    return {
        "id": payload["databaseId"],
        "tag_name": payload["tagName"],
        "draft": payload["isDraft"],
        "prerelease": payload["isPrerelease"],
        "html_url": payload["url"],
    }


def verify_assets(repo, release_id, expected):
    endpoint = f"repos/{repo}/releases/{release_id}/assets?per_page=100"
    pages = api(endpoint, "--paginate", "--slurp")
    found = set()
    for page in pages:
        for asset in page:
            name = asset["name"]
            if (
                name in found
                or name not in expected
                or asset["state"] != "uploaded"
                or asset.get("digest") != expected[name]
            ):
                raise ValueError(f"Conflicting asset in GitHub release: {name!r}.")
            found.add(name)
    return expected.keys() - found


def upload_asset(repo, release_id, path):
    gh(
        "api",
        "--method",
        "POST",
        "-H",
        "Content-Type: application/octet-stream",
        "--input",
        str(path),
        f"https://uploads.github.com/repos/{repo}/releases/{release_id}/assets?name={path.name}",
    )


def require_current_tag(repo, tag, sha):
    target = api(f"repos/{repo}/git/ref/tags/{tag}")["object"]
    while target["type"] == "tag":
        tag_sha = require_sha(target["sha"])
        target = api(f"repos/{repo}/git/tags/{tag_sha}")["object"]
    if target["type"] != "commit" or target["sha"] != sha:
        raise ValueError(f"The remote tag {tag} no longer points to {sha}.")


def publish(repo, tag, sha, output):
    require_tag(tag)
    require_sha(sha)
    archive = output / archive_name(tag)
    if not archive.stat().st_size:
        raise ValueError(f"Empty release archive: {archive.name!r}.")
    digest = archive_digest(output, tag)
    manifest = (output / CHECKSUMS).read_bytes()
    if manifest != checksum_list(tag, digest).encode("ascii"):
        raise ValueError(f"{CHECKSUMS} does not match the release archive.")
    expected = {
        archive.name: f"sha256:{digest}",
        CHECKSUMS: "sha256:" + hashlib.sha256(manifest).hexdigest(),
    }

    require_current_tag(repo, tag, sha)
    release = find_release(repo, tag)
    if release is None:
        gh(
            "release",
            "create",
            tag,
            "--repo",
            repo,
            "--draft",
            "--verify-tag",
            "--target",
            sha,
            "--title",
            f"Выпустил {tag}",
            "--notes",
            RELEASE_NOTES,
        )
        release = find_release(repo, tag)
        if release is None:
            raise ValueError(f"Could not find the new draft for {tag}.")
    if release["prerelease"]:
        raise ValueError(f"A prerelease already exists for {tag}.")

    release_id = release["id"]
    missing = verify_assets(repo, release_id, expected)
    if not release["draft"]:
        if missing:
            raise ValueError(
                f"The published release for {tag} is missing required assets."
            )
        print(release["html_url"])
        return

    if missing:
        for name in sorted(missing):
            upload_asset(repo, release_id, output / name)
        if verify_assets(repo, release_id, expected):
            raise ValueError(
                f"The draft for {tag} is missing required assets after upload."
            )
    require_current_tag(repo, tag, sha)
    published = api(
        f"repos/{repo}/releases/{release_id}", "--method", "PATCH", "-F", "draft=false"
    )
    if (
        published.get("id") != release_id
        or published.get("draft") is not False
        or published.get("tag_name") != tag
        or published.get("prerelease") is not False
    ):
        raise ValueError(f"GitHub did not confirm publication of {tag}.")
    print(published["html_url"])


def main():
    try:
        tag = os.environ.get("RELEASE_TAG") or os.environ["GITHUB_REF_NAME"]
        sha = os.environ.get("RELEASE_SHA") or os.environ["GITHUB_SHA"]
        publish(os.environ["GITHUB_REPOSITORY"], tag, sha, Path(sys.argv[1]))
    except (OSError, ValueError, subprocess.CalledProcessError) as error:
        sys.exit(f"GitHub release failed: {error}")


if __name__ == "__main__":
    main()
