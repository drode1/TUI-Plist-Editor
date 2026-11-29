#!/usr/bin/env python3
import argparse
import gzip
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tarfile
import tempfile
from urllib.parse import urlsplit


NAME = "tui-plist-editor"
ARCHES = ("arm64", "amd64")
CHECKSUMS = "SHA256SUMS"
SOURCE = "SOURCE"
FORMULA = f"{NAME}.rb"
ROOT = Path(__file__).resolve().parents[1]


def is_stable_tag(tag):
    return re.fullmatch(r"v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)", tag) is not None


def require_tag(tag):
    if not is_stable_tag(tag):
        raise ValueError("Требуется стабильный тег vX.Y.Z.")
    return tag


def require_repo_url(url):
    url = url.rstrip("/")
    if not re.fullmatch(r"https://[A-Za-z0-9.-]+(?::[0-9]+)?(?:/[A-Za-z0-9_.-]+){2,}", url):
        raise ValueError("Требуется HTTPS URL репозитория Forgejo без учётных данных.")
    if any(part in (".", "..") for part in url.split("/")[3:]):
        raise ValueError("Требуется канонический URL репозитория Forgejo.")
    return url


def archive_name(tag, arch):
    return f"{NAME}-{tag}-darwin-{arch}.tar.gz"


def write_archive(binary, output):
    # Не переносим время, имена пользователей и расширенные атрибуты с машины сборки.
    files = ((binary, NAME, 0o755), (ROOT / "LICENSE", "LICENSE", 0o644))
    with output.open("wb") as dst:
        with gzip.GzipFile(filename="", fileobj=dst, mode="wb", mtime=0) as compressed:
            with tarfile.open(fileobj=compressed, mode="w", format=tarfile.USTAR_FORMAT) as tar:
                for path, name, mode in files:
                    entry = tarfile.TarInfo(name)
                    entry.mode = mode
                    with path.open("rb") as src:
                        entry.size = os.fstat(src.fileno()).st_size
                        tar.addfile(entry, src)


def checksums(output, tag):
    result = {}
    for arch in ARCHES:
        with (output / archive_name(tag, arch)).open("rb") as asset:
            result[arch] = hashlib.file_digest(asset, "sha256").hexdigest()
    return result


def checksum_list(tag, digests):
    return "".join(f"{digests[arch]}  {archive_name(tag, arch)}\n" for arch in ARCHES)


def brew_url(url, repo_url):
    match = re.fullmatch(
        r"ssh://git@[A-Za-z0-9.-]+(?::[0-9]+)?(?:/[A-Za-z0-9_.-]+){2,}\.git", url,
    )
    if match:
        ssh, https = urlsplit(url), urlsplit(repo_url)
        if ssh.hostname == https.hostname and ssh.path[:-4].casefold() == https.path.casefold():
            return url
    raise ValueError("Требуется SSH URL того же репозитория Forgejo для Homebrew.")


def require_sha(sha):
    if not re.fullmatch(r"[a-f0-9]{40}|[a-f0-9]{64}", sha):
        raise ValueError("Некорректный SHA коммита.")
    return sha


def formula(repo_url, brew_git_url, tag, revision, digests):
    return f'''require "digest"

class TuiPlistEditor < Formula
  desc "Create and manage launchd jobs in a terminal UI"
  homepage "{repo_url}"
  url "{brew_git_url}", using: :git, tag: "brew-{tag}", revision: "{revision}"
  version "{tag[1:]}"
  license "MIT"

  depends_on :macos

  def install
    archive, checksum = if Hardware::CPU.arm?
      ["{archive_name(tag, 'arm64')}", "{digests['arm64']}"]
    else
      ["{archive_name(tag, 'amd64')}", "{digests['amd64']}"]
    end
    raise "SHA-256 mismatch for #{{archive}}" unless Digest::SHA256.file(archive).hexdigest == checksum

    system "tar", "-xzf", archive
    bin.install "{NAME}"
    prefix.install "LICENSE"
  end

  test do
    assert_match "{tag}", shell_output("#{{bin}}/{NAME} --version")
  end
end
'''


def build(tag, output):
    tag = require_tag(tag)
    output.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory() as work:
        binary = Path(work).resolve() / NAME
        for arch in ARCHES:
            env = os.environ | {
                "CGO_ENABLED": "0", "GOOS": "darwin", "GOARCH": arch,
                "GOAMD64": "v1", "GOARM64": "v8.0",
            }
            subprocess.run(
                ["go", "build", "-mod=readonly", "-trimpath", "-buildvcs=false",
                 "-ldflags", f"-X main.version={tag}", "-o", str(binary), f"./cmd/{NAME}"],
                cwd=ROOT, env=env, check=True,
            )
            write_archive(binary, output / archive_name(tag, arch))
    digests = checksums(output, tag)
    (output / CHECKSUMS).write_text(checksum_list(tag, digests), encoding="ascii")


def git(*args, input=None, env=None):
    return subprocess.run(
        ["git", *args], cwd=ROOT, check=True, stdout=subprocess.PIPE,
        input=input, encoding="utf-8", env=env, timeout=120,
    ).stdout.strip()


def package_commit(output, tag, sha):
    timestamp = git("show", "-s", "--format=%ct", sha)
    date = f"@{timestamp} +0000"
    env = os.environ | {
        "GIT_AUTHOR_NAME": "Forgejo Actions",
        "GIT_AUTHOR_EMAIL": "forgejo-actions@localhost",
        "GIT_AUTHOR_DATE": date,
        "GIT_COMMITTER_NAME": "Forgejo Actions",
        "GIT_COMMITTER_EMAIL": "forgejo-actions@localhost",
        "GIT_COMMITTER_DATE": date,
    }
    names = [*(archive_name(tag, arch) for arch in ARCHES), CHECKSUMS]
    entries = {
        name: git("hash-object", "-w", "--no-filters", "--", str((output / name).resolve()))
        for name in names
    }
    entries[SOURCE] = git("hash-object", "-w", "--stdin", input=f"{sha}\n")
    tree = git("mktree", input="".join(
        f"100644 blob {oid}\t{name}\n" for name, oid in sorted(entries.items())
    ))
    return require_sha(git(
        "-c", "commit.gpgSign=false", "-c", "i18n.commitEncoding=UTF-8",
        "commit-tree", tree, input=f"Собрал пакет Homebrew для {tag}\n", env=env,
    ))


def git_remote(*args):
    return git(*args, env=os.environ | {
        "GIT_TERMINAL_PROMPT": "0", "GIT_HTTP_LOW_SPEED_LIMIT": "1", "GIT_HTTP_LOW_SPEED_TIME": "30",
    })


def remote_package(repo_url, ref):
    for urls in (git("remote", "get-url", "--all", "origin"),
                 git("remote", "get-url", "--push", "--all", "origin")):
        if urls not in (repo_url, f"{repo_url}.git"):
            raise ValueError("Git origin не соответствует HTTPS URL репозитория Forgejo.")
    listing = git_remote("ls-remote", "--refs", "origin", ref)
    if not listing:
        return None
    sha, _, name = listing.partition("\t")
    if name != ref:
        raise ValueError(f"Неожиданный ответ Git для {ref}.")
    return require_sha(sha)


def require_current_main(repo_url, sha):
    if remote_package(repo_url, "refs/heads/main") != sha:
        raise ValueError("Удалённый main изменился после подготовки выпуска.")


def asset_digest(token, output, server, asset):
    url = asset.get("browser_download_url")
    origin = urlsplit(server)
    parsed = urlsplit(url) if isinstance(url, str) else None
    if (not parsed or parsed.scheme != "https" or parsed.netloc != origin.netloc
            or parsed.username or parsed.password or parsed.fragment):
        raise ValueError("Некорректный URL вложения Forgejo.")
    # Перенаправления не поддерживаются: токен нельзя отправлять другому серверу.
    with tempfile.TemporaryFile() as downloaded:
        subprocess.run(
            ["curl", "--disable", "--silent", "--show-error", "--header", "@-",
             "--proto", "=https", "--connect-timeout", "10", "--max-time", "120",
             "--output", "-", "--write-out", "%{http_code}", url],
            cwd=output, check=True, stdout=downloaded, stderr=subprocess.PIPE,
            input=f"Authorization: token {token}\n".encode(),
        )
        downloaded.seek(0, os.SEEK_END)
        length = downloaded.tell()
        if length < 3:
            raise ValueError("Forgejo вернул некорректный ответ вложения.")
        downloaded.seek(-3, os.SEEK_END)
        if downloaded.read() != b"200":
            raise ValueError("Forgejo не предоставил вложение напрямую без перенаправления.")
        downloaded.truncate(length - 3)
        downloaded.seek(0)
        return hashlib.file_digest(downloaded, "sha256").hexdigest()


def api_request(token, output, method, url, expected, *, payload=None, asset=None, response_type=dict):
    # Не передаём токен в argv, не читаем .curlrc и не следуем перенаправлениям.
    args = ["curl", "--disable", "--silent", "--show-error", "--header", "@-",
            "--proto", "=https", "--connect-timeout", "10", "--max-time", "120",
            "--request", method, "--write-out", "\n%{http_code}"]
    if payload is not None:
        args += ["--header", "Content-Type: application/json", "--data-binary", json.dumps(payload)]
    if asset is not None:
        args += ["--form", f"attachment=@{asset}"]
    response = subprocess.run(
        [*args, url], cwd=output, check=True, capture_output=True,
        input=f"Authorization: token {token}\n", encoding="utf-8", errors="replace",
    ).stdout
    body, _, status = response.rpartition("\n")
    if status != str(expected):
        raise ValueError(f"Forgejo вернул HTTP {status or '?'} вместо {expected} ({method}).")
    data = json.loads(body)
    if not isinstance(data, response_type):
        raise ValueError("Forgejo вернул неожиданный ответ.")
    return data


def find_release(request, releases, tag):
    page = 1
    while True:
        result = request("GET", f"{releases}?limit=50&page={page}", 200, response_type=list)
        if not result:
            return None
        for release in result:
            if not isinstance(release, dict):
                raise ValueError("Forgejo вернул некорректный список релизов.")
            if release.get("tag_name") == tag:
                return release
        page += 1


def verify_release(release, tag, body, draft):
    release_id = release.get("id")
    if (type(release_id) is not int or release_id <= 0
            or release.get("tag_name") != tag or release.get("body") != body
            or release.get("draft") is not draft or release.get("prerelease") is not False):
        raise ValueError(f"Релиз Forgejo {tag} не соответствует пакету.")
    return release_id


def verify_assets(assets, expected, token, output, server):
    found = set()
    for asset in assets:
        if not isinstance(asset, dict):
            raise ValueError("Forgejo вернул некорректный список вложений.")
        name, size = asset.get("name"), asset.get("size")
        if (not isinstance(name, str) or name not in expected or name in found
                or type(size) is not int or size != expected[name][0]):
            raise ValueError("Вложения релиза Forgejo не соответствуют пакету.")
        if asset_digest(token, output, server, asset) != expected[name][1]:
            raise ValueError("SHA-256 вложения релиза Forgejo не соответствует пакету.")
        found.add(name)
    return found


def publish(output):
    token = os.environ.get("GITHUB_TOKEN", "")
    if not re.fullmatch(r"[!-~]+", token):
        raise ValueError("Требуется токен Forgejo Actions (GITHUB_TOKEN).")
    if (os.environ.get("GITHUB_EVENT_NAME") not in ("push", "workflow_dispatch")
            or os.environ.get("GITHUB_REF") != "refs/heads/main"):
        raise ValueError("Публикация разрешена только при push или workflow_dispatch на main.")
    tag = require_tag(os.environ["RELEASE_TAG"])
    sha = require_sha(os.environ["RELEASE_SHA"])
    if git("rev-parse", "--verify", "HEAD") != sha or git(
        "rev-parse", "--verify", f"refs/tags/{tag}^{{commit}}",
    ) != sha:
        raise ValueError("HEAD и исходный тег должны указывать на RELEASE_SHA.")
    server = os.environ["GITHUB_SERVER_URL"].rstrip("/")
    repository = os.environ["GITHUB_REPOSITORY"]
    if not re.fullmatch(r"[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+", repository):
        raise ValueError("Ожидается имя репозитория Forgejo в формате владелец/репозиторий.")
    repo_url = require_repo_url(f"{server}/{repository}")
    brew_git_url = brew_url(os.environ["BREW_GIT_URL"], repo_url)

    digests = checksums(output, tag)
    if (output / CHECKSUMS).read_text(encoding="ascii") != checksum_list(tag, digests):
        raise ValueError("Список SHA-256 не соответствует архивам.")
    revision = package_commit(output, tag, sha)
    ref = f"refs/tags/brew-{tag}"
    remote_revision = remote_package(repo_url, ref)
    if remote_revision is not None and remote_revision != revision:
        raise ValueError(f"Существующий тег {ref} указывает на другой пакет.")
    (output / FORMULA).write_text(formula(repo_url, brew_git_url, tag, revision, digests), encoding="ascii")
    assets = [*(archive_name(tag, arch) for arch in ARCHES), CHECKSUMS, FORMULA]
    sizes = {name: (output / name).stat().st_size for name in assets}
    if not all(size > 0 for size in sizes.values()):
        raise ValueError("У релиза не должно быть пустых вложений.")
    expected = {}
    for name in assets:
        with (output / name).open("rb") as asset:
            expected[name] = (sizes[name], hashlib.file_digest(asset, "sha256").hexdigest())

    releases = f"{server}/api/v1/repos/{repository}/releases"
    body = (
        "Собрал архивы для macOS arm64 и amd64. Приложил SHA-256 и формулу Homebrew.\n\n"
        f"Исходный коммит: `{sha}`\n\n"
        f"Пакет Homebrew: `{revision}`"
    )

    def request(method, url, expected, **kwargs):
        return api_request(token, output, method, url, expected, **kwargs)

    require_current_main(repo_url, sha)
    release = find_release(request, releases, tag)
    if remote_revision is not None and (release is None or release.get("draft") is not False):
        raise ValueError(f"Для существующего тега {ref} нет опубликованного релиза.")
    if release is None:
        release = request("POST", releases, 201, payload={
            "tag_name": tag,
            "target_commitish": sha,
            "name": f"Выпустил {tag}",
            "body": body,
            "draft": True,
            "prerelease": False,
        })
        draft = True
    else:
        draft = release.get("draft") is not False
    release_id = verify_release(release, tag, body, draft)
    release_url = f"{releases}/{release_id}"
    assets_url = f"{release_url}/assets"
    found = verify_assets(request("GET", assets_url, 200, response_type=list), expected, token, output, server)
    if draft:
        for name in assets:
            if name not in found:
                uploaded = request("POST", f"{assets_url}?name={name}", 201, asset=name)
                verify_assets([uploaded], {name: expected[name]}, token, output, server)
        if verify_assets(request("GET", assets_url, 200, response_type=list), expected, token, output, server) != sizes.keys():
            raise ValueError(f"Черновик {tag} не содержит всех вложений.")
        require_current_main(repo_url, sha)
        published = request("PATCH", release_url, 200, payload={"draft": False})
        if verify_release(published, tag, body, False) != release_id:
            raise ValueError(f"Forgejo не подтвердил публикацию {tag}.")
        found = verify_assets(request("GET", assets_url, 200, response_type=list), expected, token, output, server)
    if found != sizes.keys():
        raise ValueError(f"Опубликованный релиз {tag} не содержит всех вложений.")
    if remote_revision is None:
        require_current_main(repo_url, sha)
        git_remote("push", "--no-follow-tags", "origin", f"{revision}:{ref}")
    print(f"Опубликовал {tag}: {repo_url}/releases/tag/{tag}")


def main():
    parser = argparse.ArgumentParser(description="Сборка и публикация релиза для macOS.")
    commands = parser.add_subparsers(dest="command", required=True)
    package = commands.add_parser("build", help="собрать локально, без публикации")
    package.add_argument("tag")
    package.add_argument("output", type=Path)
    release = commands.add_parser("publish", help="опубликовать из Forgejo Actions")
    release.add_argument("output", type=Path)
    args = parser.parse_args()
    try:
        if args.command == "build":
            build(args.tag, args.output)
        else:
            publish(args.output)
    except (KeyError, OSError, ValueError, subprocess.SubprocessError) as error:
        parser.exit(1, f"Ошибка выпуска: {error}\n")


if __name__ == "__main__":
    main()
