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


NAME = "tui-plist-editor"
ARCHES = ("arm64", "amd64")
CHECKSUMS = "SHA256SUMS"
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


def formula(repo_url, tag, digests):
    downloads = f"{repo_url}/releases/download/{tag}"
    return f'''class TuiPlistEditor < Formula
  desc "Create and manage launchd jobs in a terminal UI"
  homepage "{repo_url}"
  version "{tag[1:]}"
  license "MIT"

  on_arm do
    url "{downloads}/{archive_name(tag, 'arm64')}"
    sha256 "{digests['arm64']}"
  end

  on_intel do
    url "{downloads}/{archive_name(tag, 'amd64')}"
    sha256 "{digests['amd64']}"
  end

  depends_on :macos

  def install
    bin.install "{NAME}"
  end

  test do
    assert_match "{tag}", shell_output("#{{bin}}/{NAME} --version")
  end
end
'''


def build(tag, repo_url, output):
    tag = require_tag(tag)
    repo_url = require_repo_url(repo_url)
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
    (output / FORMULA).write_text(formula(repo_url, tag, digests), encoding="ascii")


def api_request(token, output, method, url, expected, *, payload=None, asset=None):
    # Не передаём токен в argv, не читаем .curlrc и не следуем перенаправлениям.
    args = ["curl", "--disable", "--silent", "--show-error", "--header", "@-",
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
    if not isinstance(data, dict):
        raise ValueError("Forgejo вернул неожиданный ответ.")
    return data


def publish(output):
    prefix = "refs/tags/"
    ref = os.environ["GITHUB_REF"]
    if os.environ["GITHUB_EVENT_NAME"] != "push" or not ref.startswith(prefix):
        raise ValueError("Публикация разрешена только при отправке стабильного тега.")
    tag = require_tag(ref[len(prefix):])
    server = os.environ["GITHUB_SERVER_URL"].rstrip("/")
    repository = os.environ["GITHUB_REPOSITORY"]
    if not re.fullmatch(r"[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+", repository):
        raise ValueError("Ожидается имя репозитория Forgejo в формате владелец/репозиторий.")
    repo_url = require_repo_url(f"{server}/{repository}")
    sha = os.environ["GITHUB_SHA"]
    if not re.fullmatch(r"[a-f0-9]{40}|[a-f0-9]{64}", sha):
        raise ValueError("Некорректный SHA коммита.")
    token = os.environ["GITHUB_TOKEN"]
    if not token or any(char.isspace() for char in token):
        raise ValueError("Требуется токен Forgejo Actions.")

    digests = checksums(output, tag)
    if (output / CHECKSUMS).read_text(encoding="ascii") != checksum_list(tag, digests):
        raise ValueError("Список SHA-256 не соответствует архивам.")
    if (output / FORMULA).read_text(encoding="ascii") != formula(repo_url, tag, digests):
        raise ValueError("Формула не соответствует архивам или адресу репозитория.")

    releases = f"{server}/api/v1/repos/{repository}/releases"
    draft = api_request(token, output, "POST", releases, 201, payload={
        "tag_name": tag,
        "target_commitish": sha,
        "name": f"Выпустил {tag}",
        "body": "Собрал архивы для macOS arm64 и amd64. Приложил SHA-256 и формулу Homebrew.",
        "draft": True,
        "prerelease": False,
    })
    release_id = draft.get("id")
    if type(release_id) is not int or release_id <= 0 or draft.get("draft") is not True or draft.get("tag_name") != tag:
        raise ValueError(f"Forgejo не подтвердил создание черновика для {tag}.")
    release_url = f"{releases}/{release_id}"
    try:
        assets = [*(archive_name(tag, arch) for arch in ARCHES), CHECKSUMS, FORMULA]
        for asset in assets:
            uploaded = api_request(token, output, "POST", f"{release_url}/assets?name={asset}", 201, asset=asset)
            if uploaded.get("name") != asset:
                raise ValueError(f"Forgejo не подтвердил загрузку {asset}.")
        published = api_request(token, output, "PATCH", release_url, 200, payload={"draft": False})
        if published.get("draft") is not False or published.get("tag_name") != tag:
            raise ValueError(f"Forgejo не подтвердил публикацию {tag}.")
    except (OSError, ValueError, subprocess.CalledProcessError):
        print(f"Проверьте состояние релиза {tag} (ID {release_id}) перед повторным запуском.", file=sys.stderr)
        raise
    print(f"Опубликовал {tag}: {repo_url}/releases/tag/{tag}")


def main():
    parser = argparse.ArgumentParser(description="Сборка и публикация релиза для macOS.")
    commands = parser.add_subparsers(dest="command", required=True)
    package = commands.add_parser("build", help="собрать локально, без публикации")
    package.add_argument("tag")
    package.add_argument("repository_url")
    package.add_argument("output", type=Path)
    release = commands.add_parser("publish", help="опубликовать из Forgejo Actions")
    release.add_argument("output", type=Path)
    args = parser.parse_args()
    try:
        if args.command == "build":
            build(args.tag, args.repository_url, args.output)
        else:
            publish(args.output)
    except (KeyError, OSError, ValueError, subprocess.CalledProcessError) as error:
        parser.exit(1, f"Ошибка выпуска: {error}\n")


if __name__ == "__main__":
    main()
